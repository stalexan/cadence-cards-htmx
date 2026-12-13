package claude

// Nightly question pre-generation. How the questions are generated is up to
// the provider: a backend with a native batch API (Anthropic's Message
// Batches) implements batcher and gets batch prices; any other backend falls
// back to paced, sequential live requests — full price, but the questions are
// still ready before the day's study starts.

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// BatchQuestionRequest is one card whose question should be pre-generated.
type BatchQuestionRequest struct {
	ScheduleID int64
	Cfg        TopicConfig
	Card       CardContent
}

// QuestionModel reports the model question generation runs on (stored next to
// each pre-generated question).
func (c *Client) QuestionModel() string { return c.questionOpts.model }

// PregenMode describes how GenerateQuestionBatch runs on this provider, for
// the startup log.
func (c *Client) PregenMode() string {
	if _, ok := c.backend.(batcher); ok {
		return "native batch"
	}
	return "sequential"
}

// GenerateQuestionBatch generates questions for every request, waiting until
// all are done (cancel via ctx), and returns the extracted questions keyed by
// schedule ID. Individual failures are logged and skipped — a missing key just
// means that card falls back to live generation. Prompts are built by the same
// buildQuestionTurns as the live path, so both send byte-identical prompts and
// share cache entries.
func (c *Client) GenerateQuestionBatch(ctx context.Context, reqs []BatchQuestionRequest) (map[int64]string, error) {
	if !c.configured {
		return nil, ErrNotConfigured
	}
	built := make([]builtRequest, 0, len(reqs))
	for _, r := range reqs {
		system, turns := buildQuestionTurns(r.Cfg, r.Card)
		built = append(built, builtRequest{scheduleID: r.ScheduleID, system: system, turns: turns})
	}

	var raw map[int64]string
	var err error
	if b, ok := c.backend.(batcher); ok {
		raw, err = b.batch(ctx, c.questionOpts, built, func(u usage) {
			c.Tracker.record(u.inputTokens, u.outputTokens, u.cacheWriteTokens, u.cacheReadTokens)
		})
	} else {
		raw, err = c.sequentialBatch(ctx, built)
	}
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(raw))
	for id, text := range raw {
		out[id] = ExtractQuestion(text)
	}
	return out, nil
}

// sequentialBatch is the fallback for providers without a batch API: one live
// request at a time, pacingInterval apart, so a night's batch stays inside a
// modest rate limit (Mistral's free tier allows about one request a second).
//
// A failure on one card is skipped, as in a native batch. A failure that will
// repeat for every remaining card — rate limited, key rejected — ends the run
// early, and what was generated so far is still returned so a partial night
// stores its questions. Cancellation (shutdown) returns the context's error.
func (c *Client) sequentialBatch(ctx context.Context, reqs []builtRequest) (map[int64]string, error) {
	out := make(map[int64]string, len(reqs))
	for i, r := range reqs {
		if i > 0 && c.pregenInterval > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(c.pregenInterval):
			}
		}
		text, err := c.generateText(ctx, c.questionOpts, r.system, r.turns)
		switch {
		case err == nil:
			out[r.scheduleID] = text
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, ErrRateLimited), errors.Is(err, ErrBadAuth), errors.Is(err, ErrNotConfigured):
			slog.Warn("sequential question pre-generation stopped early",
				"done", len(out), "remaining", len(reqs)-i, "error", err)
			return out, nil
		default:
			// generateText has already logged the failure.
			slog.Warn("pre-generated question skipped", "scheduleId", r.scheduleID)
		}
	}
	return out, nil
}
