package claude

// The Anthropic backend: anthropic-sdk-go, with prompt-cache breakpoints,
// adaptive thinking and per-operation effort, plus nightly pre-generation via
// the Message Batches API (~50% cheaper than live requests, with its own
// request pool, and most batches finish within the hour).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

type anthropicBackend struct {
	api anthropic.Client
}

func newAnthropicBackend(apiKey string) *anthropicBackend {
	// 2 is the SDK default, made explicit: it retries 429 (waiting out
	// retry-after first) and 5xx/connection errors with jittered backoff.
	return &anthropicBackend{api: anthropic.NewClient(option.WithAPIKey(apiKey), option.WithMaxRetries(2))}
}

func (b *anthropicBackend) name() string { return "anthropic" }

func (b *anthropicBackend) complete(ctx context.Context, opts reqOptions, system string, turns []turn) (string, usage, error) {
	resp, err := b.api.Messages.New(ctx, buildParams(opts, system, turns))
	if err != nil {
		return "", usage{}, classifyAPIError(err)
	}
	text, err := messageText(resp)
	return text, anthropicUsage(resp), err
}

func anthropicUsage(msg *anthropic.Message) usage {
	return usage{
		sent:             true,
		stopReason:       string(msg.StopReason),
		inputTokens:      msg.Usage.InputTokens,
		outputTokens:     msg.Usage.OutputTokens,
		cacheWriteTokens: msg.Usage.CacheCreationInputTokens,
		cacheReadTokens:  msg.Usage.CacheReadInputTokens,
	}
}

// effortValue maps a config effort string to the SDK constant. config.Load
// validates the set, so the fallback is defensive only.
func effortValue(s string) anthropic.OutputConfigEffort {
	switch s {
	case "low":
		return anthropic.OutputConfigEffortLow
	case "medium":
		return anthropic.OutputConfigEffortMedium
	case "xhigh":
		return anthropic.OutputConfigEffortXhigh
	case "max":
		return anthropic.OutputConfigEffortMax
	default:
		return anthropic.OutputConfigEffortHigh
	}
}

// buildParams assembles the request (adaptive thinking, per-op effort, no
// temperature). Blocks marked cache get an ephemeral (5-minute) cache_control
// breakpoint; the system block is always marked — it usually sits under the
// model's minimum cacheable prefix on its own (a no-op), but message-block
// breakpoints cache the system prompt with them, and marking costs nothing.
func buildParams(opts reqOptions, system string, turns []turn) anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(opts.model),
		MaxTokens: opts.maxTokens,
		System: []anthropic.TextBlockParam{{
			Text:         system,
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		}},
		Thinking: anthropic.ThinkingConfigParamUnion{
			OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{},
		},
		OutputConfig: anthropic.OutputConfigParam{
			Effort: effortValue(opts.effort),
		},
	}
	for _, t := range turns {
		blocks := make([]anthropic.ContentBlockParamUnion, 0, len(t.parts))
		for _, p := range t.parts {
			tb := anthropic.TextBlockParam{Text: p.text}
			if p.cache {
				tb.CacheControl = anthropic.NewCacheControlEphemeralParam()
			}
			blocks = append(blocks, anthropic.ContentBlockParamUnion{OfText: &tb})
		}
		if t.role == "assistant" {
			params.Messages = append(params.Messages, anthropic.NewAssistantMessage(blocks...))
		} else {
			params.Messages = append(params.Messages, anthropic.NewUserMessage(blocks...))
		}
	}
	return params
}

// classifyAPIError wraps API failures with the matching sentinel so handlers
// can show distinct copy. Non-API errors (context deadline, transport) pass
// through unchanged.
func classifyAPIError(err error) error {
	var apierr *anthropic.Error
	if !errors.As(err, &apierr) {
		return err
	}
	if s := statusSentinel(apierr.StatusCode); s != nil {
		return fmt.Errorf("%w: %v", s, err)
	}
	return err
}

// statusSentinel maps an HTTP status to the shared sentinel, or nil when the
// status has no dedicated user-facing copy. Shared by every backend.
func statusSentinel(status int) error {
	switch {
	case status == 429:
		return ErrRateLimited
	case status == 401, status == 403:
		return ErrBadAuth
	case status >= 500: // includes Anthropic's 529 overloaded_error
		return ErrOverloaded
	}
	return nil
}

// messageText returns a response's first non-empty text block. A refusal is a
// successful HTTP response with no text block, so it has to be caught here or
// it renders as an empty chat bubble; any other textless response (e.g.
// thinking consumed the whole max_tokens budget) must be an error too, or the
// handlers store an empty assistant turn.
func messageText(msg *anthropic.Message) (string, error) {
	if msg.StopReason == anthropic.StopReasonRefusal {
		return "", ErrRefused
	}
	for _, block := range msg.Content {
		if block.Type == "text" && block.Text != "" {
			return block.Text, nil
		}
	}
	return "", fmt.Errorf("claude returned no text (stop reason %q)", msg.StopReason)
}

const batchPollInterval = time.Minute

// batch implements batcher with the Message Batches API: submit, poll until
// the batch ends, then stream the results.
func (b *anthropicBackend) batch(ctx context.Context, opts reqOptions, reqs []builtRequest, record func(usage)) (map[int64]string, error) {
	params := anthropic.MessageBatchNewParams{}
	for _, r := range reqs {
		p := buildParams(opts, r.system, r.turns)
		params.Requests = append(params.Requests, anthropic.MessageBatchNewParamsRequest{
			CustomID: "sched-" + strconv.FormatInt(r.scheduleID, 10),
			Params: anthropic.MessageBatchNewParamsRequestParams{
				Model:        p.Model,
				MaxTokens:    p.MaxTokens,
				System:       p.System,
				Messages:     p.Messages,
				Thinking:     p.Thinking,
				OutputConfig: p.OutputConfig,
			},
		})
	}

	batch, err := b.api.Messages.Batches.New(ctx, params)
	if err != nil {
		return nil, classifyAPIError(err)
	}
	slog.Info("question batch submitted", "batchId", batch.ID, "requests", len(reqs))

	for batch.ProcessingStatus != anthropic.MessageBatchProcessingStatusEnded {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(batchPollInterval):
		}
		// The params struct carries only an optional workspace-id header;
		// this app has no workspace to name, so it stays zero.
		if batch, err = b.api.Messages.Batches.Get(ctx, batch.ID, anthropic.MessageBatchGetParams{}); err != nil {
			return nil, classifyAPIError(err)
		}
	}

	out := make(map[int64]string, len(reqs))
	stream := b.api.Messages.Batches.ResultsStreaming(ctx, batch.ID, anthropic.MessageBatchResultsParams{})
	for stream.Next() {
		res := stream.Current()
		// Results arrive in arbitrary order — always key by custom_id.
		idStr, found := strings.CutPrefix(res.CustomID, "sched-")
		schedID, perr := strconv.ParseInt(idStr, 10, 64)
		if !found || perr != nil {
			slog.Warn("batch result with unexpected custom_id", "customId", res.CustomID)
			continue
		}
		succeeded, ok := res.Result.AsAny().(anthropic.MessageBatchSucceededResult)
		if !ok {
			slog.Warn("batch question request did not succeed",
				"scheduleId", schedID, "resultType", fmt.Sprintf("%T", res.Result.AsAny()))
			continue
		}
		msg := succeeded.Message
		record(anthropicUsage(&msg))
		text, terr := messageText(&msg)
		if terr != nil {
			slog.Warn("batch question unusable", "scheduleId", schedID, "error", terr)
			continue
		}
		out[schedID] = text
	}
	if err := stream.Err(); err != nil {
		return nil, classifyAPIError(err)
	}
	return out, nil
}
