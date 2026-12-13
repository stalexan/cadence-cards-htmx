// Package claude holds the study-assistance features (port of
// web/src/lib/server/claude/): the prompts, the operations built on them, and
// the provider backends that send them. The package keeps its name because the
// prompts are Claude's, ported verbatim; the request itself goes to whichever
// provider AI_PROVIDER selects (backend.go).
package claude

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"cadence-cards/internal/config"
)

// Sentinel errors for AI failures, shared by every provider backend. Handlers
// match these with errors.Is to show distinct user-facing copy (rate-limited
// vs overloaded vs a broken API key).
var (
	// ErrRefused reports that the model's safety layer declined the request.
	// It arrives as a successful response with no usable text, so handlers must
	// treat it like any other AI failure rather than rendering an empty reply.
	ErrRefused = errors.New("model declined the request")

	// ErrRateLimited is a 429 that survived the backend's automatic retries
	// (which honor the retry-after header before each attempt).
	ErrRateLimited = errors.New("AI API rate limit exceeded")

	// ErrOverloaded is a provider-side 529/5xx that survived retries.
	ErrOverloaded = errors.New("AI API overloaded")

	// ErrBadAuth is a 401/403: invalid key, revoked key, or out of credit.
	// Retrying won't help until the operator fixes the key.
	ErrBadAuth = errors.New("AI API key rejected")

	// ErrNotConfigured means the server was started without AI_API_KEY.
	// Distinct from ErrBadAuth because the fix is different (set a key, rather
	// than repair the one that is set) and because nothing was ever sent: it is
	// returned before the request, so the user is not left waiting out a
	// round-trip and retries for an answer that cannot arrive.
	ErrNotConfigured = errors.New("AI API key not configured")
)

// Message is one visible chat turn.
type Message struct {
	Role    string `json:"role"` // "user" | "assistant"
	Content string `json:"content"`
}

// part is one text block inside a turn. cache marks a prompt-caching
// breakpoint: everything up to and including this block is the stable prefix
// the next request re-reads.
type part struct {
	text  string
	cache bool
}

// turn is one message built from explicit blocks, so prompt builders can put
// cache breakpoints at stable-prefix boundaries.
type turn struct {
	role  string // "user" | "assistant"
	parts []part
}

// historyTurns converts visible chat history into turns. The final message
// carries a cache breakpoint so each request re-reads the conversation prefix
// the previous request wrote (the standard incremental-caching pattern; a
// breakpoint below the model's minimum cacheable prefix is a harmless no-op).
func historyTurns(msgs []Message) []turn {
	out := make([]turn, 0, len(msgs))
	for i, m := range msgs {
		out = append(out, turn{role: m.Role, parts: []part{{text: m.Content, cache: i == len(msgs)-1}}})
	}
	return out
}

// TokenTracker accumulates usage across the process lifetime (port of the
// tokenTracker in client.ts).
type TokenTracker struct {
	mu                  sync.Mutex
	inputTokens         int64
	outputTokens        int64
	cacheCreationTokens int64
	cacheReadTokens     int64
	requests            int64
}

func (t *TokenTracker) record(in, out, cacheWrite, cacheRead int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inputTokens += in
	t.outputTokens += out
	t.cacheCreationTokens += cacheWrite
	t.cacheReadTokens += cacheRead
	t.requests++
}

// Totals returns cumulative usage.
func (t *TokenTracker) Totals() (requests, inputTokens, outputTokens, cacheCreationTokens, cacheReadTokens int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.requests, t.inputTokens, t.outputTokens, t.cacheCreationTokens, t.cacheReadTokens
}

// reqOptions is the per-operation request shape. Question generation is a
// small extraction task and can run on a cheaper model / lower effort than the
// tutoring conversation (AI_QUESTION_MODEL / CLAUDE_QUESTION_EFFORT). effort is
// the config string; only the Anthropic backend sends it.
type reqOptions struct {
	model     string
	effort    string
	maxTokens int64
}

// Client is the app-wide AI client: provider-neutral operations over one
// backend.
type Client struct {
	backend      backend
	chatOpts     reqOptions
	questionOpts reqOptions
	// configured records whether the backend has what it needs to send a
	// request — for the hosted providers, a key. Without one the Anthropic SDK
	// would fall through to its own credential discovery and fail with a local
	// error that carries no HTTP status, and the hosted OpenAI-style APIs would
	// spend a round-trip on a 401; either way every caller would report a
	// generic "try again" or a misleading "key rejected".
	configured bool
	// pregenInterval paces the sequential pre-generation fallback.
	pregenInterval time.Duration
	Tracker        TokenTracker
}

// New builds a Client from configuration, selecting the backend by
// AI_PROVIDER (an empty provider means Anthropic, as before it existed).
func New(cfg config.Config) *Client {
	chat := reqOptions{
		model:     cfg.AIModel,
		effort:    cfg.ClaudeEffort,
		maxTokens: int64(cfg.AIMaxTokens),
	}
	question := chat
	if cfg.AIQuestionModel != "" {
		question.model = cfg.AIQuestionModel
	}
	if cfg.ClaudeQuestionEffort != "" {
		question.effort = cfg.ClaudeQuestionEffort
	}
	c := &Client{
		chatOpts:       chat,
		questionOpts:   question,
		pregenInterval: cfg.AIPregenInterval,
	}
	switch cfg.AIProvider {
	case "", config.ProviderAnthropic:
		c.backend = newAnthropicBackend(cfg.AIAPIKey)
		c.configured = cfg.AIAPIKey != ""
	default:
		c.backend = newOpenAIBackend(cfg)
		// A self-hosted OpenAI-compatible server (Ollama, vLLM) commonly needs
		// no key at all; the hosted presets always do.
		c.configured = cfg.AIAPIKey != "" || cfg.AIProvider == config.ProviderOpenAICompatible
	}
	return c
}

// Configured reports whether AI requests can be sent at all.
func (c *Client) Configured() bool { return c.configured }

// Provider names the backend in use, for logs.
func (c *Client) Provider() string { return c.backend.name() }

// generateText sends one request and returns the reply text, mirroring
// generateText in client.ts.
func (c *Client) generateText(ctx context.Context, opts reqOptions, system string, turns []turn) (string, error) {
	// Refused before the request, not after: with no key the request can only
	// fail, and not in a way the error classifier can recognise.
	if !c.configured {
		return "", ErrNotConfigured
	}

	// Budget: one slow generation plus up to two backend retries (a 429 retry
	// waits out retry-after before re-sending). The context is the hard
	// user-facing cap — the backend gives up as soon as it expires.
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	start := time.Now()
	text, u, err := c.backend.complete(ctx, opts, system, turns)
	if u.sent {
		c.Tracker.record(u.inputTokens, u.outputTokens, u.cacheWriteTokens, u.cacheReadTokens)
		slog.Info("ai request",
			"provider", c.backend.name(),
			"model", opts.model,
			"durationMs", time.Since(start).Milliseconds(),
			"stopReason", u.stopReason,
			"inputTokens", u.inputTokens,
			"outputTokens", u.outputTokens,
			"cacheCreationInputTokens", u.cacheWriteTokens,
			"cacheReadInputTokens", u.cacheReadTokens,
		)
	}
	if err != nil {
		if u.sent {
			slog.Warn("ai returned no usable text",
				"provider", c.backend.name(), "model", opts.model, "stopReason", u.stopReason, "error", err)
		} else {
			slog.Error("ai request failed", "provider", c.backend.name(), "model", opts.model, "error", err)
		}
		return "", err
	}
	return text, nil
}
