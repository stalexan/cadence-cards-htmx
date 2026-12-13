package claude

// The OpenAI-compatible backend: POST {base}/chat/completions, the wire format
// Mistral, OpenAI, OpenRouter, Groq, Ollama and vLLM all speak. Standard
// library only — one small JSON request needs no SDK, and every module added
// here would be one more thing to vendor through the container's firewall.
//
// What these APIs lack compared with the Anthropic backend: explicit
// prompt-cache breakpoints (the part.cache flags are dropped; providers that
// cache do it automatically on the prefix), reasoning effort (not sent), and
// a native batch API here (pre-generation runs sequentially, batch.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cadence-cards/internal/config"
)

type openAIBackend struct {
	provider string
	endpoint string // {base}/chat/completions
	apiKey   string
	// maxTokensField is the request key for the output cap: OpenAI's own
	// reasoning models reject max_tokens and want max_completion_tokens,
	// which other compatible servers do not all accept.
	maxTokensField string
	http           *http.Client
	maxRetries     int
	// wait sleeps between retries; tests replace it to record the delays.
	wait func(ctx context.Context, d time.Duration) error
}

func newOpenAIBackend(cfg config.Config) *openAIBackend {
	field := "max_tokens"
	if cfg.AIProvider == config.ProviderOpenAI {
		field = "max_completion_tokens"
	}
	return &openAIBackend{
		provider:       cfg.AIProvider,
		endpoint:       strings.TrimRight(cfg.AIBaseURL, "/") + "/chat/completions",
		apiKey:         cfg.AIAPIKey,
		maxTokensField: field,
		// No client timeout: the caller's context is the cap (generateText).
		http:       &http.Client{},
		maxRetries: 2, // matches the Anthropic SDK's
		wait:       sleepCtx,
	}
}

func (b *openAIBackend) name() string { return b.provider }

type oaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// oaMessages flattens the turns: a system message first, then one message
// per turn with its parts joined by a blank line (the same separation the
// prompts already use between blocks).
func oaMessages(system string, turns []turn) []oaMessage {
	msgs := make([]oaMessage, 0, len(turns)+1)
	if system != "" {
		msgs = append(msgs, oaMessage{Role: "system", Content: system})
	}
	for _, t := range turns {
		texts := make([]string, len(t.parts))
		for i, p := range t.parts {
			texts[i] = p.text
		}
		msgs = append(msgs, oaMessage{Role: t.role, Content: strings.Join(texts, "\n\n")})
	}
	return msgs
}

type oaResponse struct {
	Choices []struct {
		Message struct {
			Content json.RawMessage `json:"content"`
			Refusal string          `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func (b *openAIBackend) complete(ctx context.Context, opts reqOptions, system string, turns []turn) (string, usage, error) {
	body, err := json.Marshal(map[string]any{
		"model":          opts.model,
		"messages":       oaMessages(system, turns),
		b.maxTokensField: opts.maxTokens,
	})
	if err != nil {
		return "", usage{}, err
	}

	raw, err := b.post(ctx, body)
	if err != nil {
		return "", usage{}, err
	}
	var resp oaResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", usage{}, fmt.Errorf("%s: decoding response: %w", b.provider, err)
	}
	if len(resp.Choices) == 0 {
		return "", usage{}, fmt.Errorf("%s: response has no choices", b.provider)
	}
	choice := resp.Choices[0]
	u := usage{
		sent:         true,
		stopReason:   choice.FinishReason,
		inputTokens:  resp.Usage.PromptTokens,
		outputTokens: resp.Usage.CompletionTokens,
	}
	// A refusal is a successful response, so it has to be caught here or it
	// renders as an empty (or apologetic, unmarked) chat bubble.
	if choice.Message.Refusal != "" || choice.FinishReason == "content_filter" {
		return "", u, ErrRefused
	}
	text := strings.TrimSpace(stripThinking(contentText(choice.Message.Content)))
	if text == "" {
		return "", u, fmt.Errorf("%s returned no text (finish reason %q)", b.provider, choice.FinishReason)
	}
	return text, u, nil
}

// contentText reads a message's content, which is a plain string on most
// servers but an array of typed chunks on others — Mistral's reasoning models
// return a "thinking" chunk ahead of the "text" one. Only text is the reply.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var chunks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &chunks) != nil {
		return ""
	}
	var b strings.Builder
	for _, c := range chunks {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// thinkRe matches a leading <think>...</think> block, which some open
// reasoning models served through Ollama or vLLM put in content itself.
var thinkRe = regexp.MustCompile(`(?s)^\s*<think>.*?</think>`)

func stripThinking(s string) string { return thinkRe.ReplaceAllString(s, "") }

// post sends the request, retrying 429, 5xx and transport failures with
// jittered exponential backoff (or the server's Retry-After), and returns the
// 2xx body. Final failures carry the shared sentinels.
func (b *openAIBackend) post(ctx context.Context, body []byte) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		raw, retryAfter, err := b.postOnce(ctx, body)
		if err == nil {
			return raw, nil
		}
		if ctx.Err() != nil || attempt >= b.maxRetries || !retryable(err) {
			return nil, err
		}
		delay := retryAfter
		if delay <= 0 {
			delay = backoff(attempt)
		}
		if werr := b.wait(ctx, delay); werr != nil {
			return nil, err
		}
	}
}

// httpStatusError is a non-2xx response.
type httpStatusError struct {
	provider string
	status   int
	body     string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("%s API returned HTTP %d: %s", e.provider, e.status, e.body)
}

func (e *httpStatusError) Unwrap() error { return statusSentinel(e.status) }

func retryable(err error) bool {
	var se *httpStatusError
	if errors.As(err, &se) {
		return se.status == 429 || se.status >= 500
	}
	return true // transport failure: connection reset, refused, EOF
}

func (b *openAIBackend) postOnce(ctx context.Context, body []byte) ([]byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if b.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.apiKey)
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	// A reply is a few kilobytes; the cap only bounds a misbehaving server.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, retryAfter(resp.Header.Get("Retry-After")), &httpStatusError{
			provider: b.provider, status: resp.StatusCode, body: errorSnippet(raw),
		}
	}
	return raw, 0, nil
}

// errorSnippet keeps an error body short enough for one log line.
func errorSnippet(raw []byte) string {
	s := strings.Join(strings.Fields(string(raw)), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

// maxRetryAfter caps a server's requested wait, so one header cannot hold a
// user's request for longer than its own timeout would allow anyway.
const maxRetryAfter = 60 * time.Second

// retryAfter parses Retry-After (seconds or an HTTP date); 0 means absent.
func retryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.ParseFloat(h, 64); err == nil {
		d = time.Duration(secs * float64(time.Second))
	} else if t, err := http.ParseTime(h); err == nil {
		d = time.Until(t)
	}
	return min(max(d, 0), maxRetryAfter)
}

// backoff is 0.5s, 1s, 2s, ... with up to 25% jitter.
func backoff(attempt int) time.Duration {
	d := 500 * time.Millisecond << attempt
	return d + rand.N(d/4+1)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
