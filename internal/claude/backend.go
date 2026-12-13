package claude

import "context"

// backend is one AI provider's wire protocol. The operations (study.go,
// suggest.go, assist.go) build provider-neutral turns; a backend turns them
// into its API's request shape, sends it, and maps the reply and its failures
// back onto the shared sentinels (ErrRateLimited, ErrBadAuth, ...), so
// handlers never learn which provider answered.
type backend interface {
	// name identifies the provider in logs.
	name() string
	// complete sends one request and returns the reply text. usage.sent is
	// true whenever a response arrived — including a successful response with
	// no usable text, which is still an error — so the caller can count it.
	complete(ctx context.Context, opts reqOptions, system string, turns []turn) (string, usage, error)
}

// batcher is the optional native-batch capability of a backend. Backends
// without it get the sequential fallback in batch.go, so the nightly
// pre-generation job works on every provider, at batch prices where the
// provider offers them.
type batcher interface {
	// batch submits every request, waits for the batch to end (cancel via
	// ctx), and returns the raw reply text keyed by schedule ID. A request that
	// failed is logged and left out. record is called once per result that
	// arrived, for the token tracker.
	batch(ctx context.Context, opts reqOptions, reqs []builtRequest, record func(usage)) (map[int64]string, error)
}

// builtRequest is one pre-generation request with its prompt already built.
type builtRequest struct {
	scheduleID int64
	system     string
	turns      []turn
}

// usage is one response's accounting. Backends without prompt-cache
// reporting leave the cache counters at zero.
type usage struct {
	sent             bool
	stopReason       string
	inputTokens      int64
	outputTokens     int64
	cacheWriteTokens int64
	cacheReadTokens  int64
}
