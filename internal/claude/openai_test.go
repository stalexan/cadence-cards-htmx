package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cadence-cards/internal/config"
)

// fakeOpenAI is a scripted /chat/completions server. Each request pops the
// next reply; the decoded request bodies are kept for assertions.
type fakeOpenAI struct {
	t       *testing.T
	mu      sync.Mutex
	replies []fakeReply
	bodies  []map[string]any
	auth    []string
}

type fakeReply struct {
	status     int
	body       string
	retryAfter string
}

func (f *fakeOpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		f.t.Errorf("request body is not JSON: %v", err)
	}
	f.bodies = append(f.bodies, body)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	if len(f.replies) == 0 {
		f.t.Error("more requests than scripted replies")
		w.WriteHeader(500)
		return
	}
	rep := f.replies[0]
	f.replies = f.replies[1:]
	if rep.retryAfter != "" {
		w.Header().Set("Retry-After", rep.retryAfter)
	}
	if rep.status == 0 {
		rep.status = 200
	}
	w.WriteHeader(rep.status)
	io.WriteString(w, rep.body)
}

func okReply(content string) fakeReply {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 3},
	})
	return fakeReply{body: string(b)}
}

// newFakeClient builds a Client for provider against a fake server, with
// retry waits recorded instead of slept.
func newFakeClient(t *testing.T, provider string, replies ...fakeReply) (*Client, *fakeOpenAI, *[]time.Duration) {
	t.Helper()
	fake := &fakeOpenAI{t: t, replies: replies}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c := New(config.Config{
		AIProvider: provider, AIBaseURL: srv.URL + "/v1/", AIAPIKey: "sk-test",
		AIModel: "chat-model", AIQuestionModel: "q-model", AIMaxTokens: 500,
	})
	var waits []time.Duration
	c.backend.(*openAIBackend).wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	return c, fake, &waits
}

func TestOpenAIRequestShape(t *testing.T) {
	c, fake, _ := newFakeClient(t, config.ProviderMistral, okReply("Bonjour !"))
	cfg := NewTopicConfig("French", nil, nil, nil, nil, nil, nil)
	got, err := c.ChatAboutQuestion(context.Background(), cfg, CardContent{Front: "hello", Back: "bonjour"}, "bonjour?", nil)
	if err != nil || got != "Bonjour !" {
		t.Fatalf("reply = %q, %v", got, err)
	}

	body := fake.bodies[0]
	if body["model"] != "chat-model" || body["max_tokens"] != float64(500) {
		t.Errorf("model/max_tokens = %v/%v", body["model"], body["max_tokens"])
	}
	if _, ok := body["max_completion_tokens"]; ok {
		t.Error("mistral must not get max_completion_tokens")
	}
	if fake.auth[0] != "Bearer sk-test" {
		t.Errorf("auth header = %q", fake.auth[0])
	}
	msgs := body["messages"].([]any)
	roles := []string{}
	for _, m := range msgs {
		roles = append(roles, m.(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "system,user,assistant,user" {
		t.Errorf("roles = %v", roles)
	}
	// The first user turn has two parts (instructions, then the card): they
	// arrive as one message, joined by a blank line.
	first := msgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(first, "\n\nHere's the card to practice:") {
		t.Errorf("parts not joined with a blank line: %q", first[max(0, len(first)-200):])
	}
	if reqs, in, out, _, _ := c.Tracker.Totals(); reqs != 1 || in != 12 || out != 3 {
		t.Errorf("tracker = %d req, %d in, %d out", reqs, in, out)
	}
}

func TestOpenAIPresetUsesMaxCompletionTokens(t *testing.T) {
	c, fake, _ := newFakeClient(t, config.ProviderOpenAI, okReply("<question>Q?</question>"))
	q, err := c.GenerateQuestion(context.Background(), TopicConfig{Topic: "x"}, CardContent{Front: "a", Back: "b"})
	if err != nil || q != "Q?" {
		t.Fatalf("question = %q, %v", q, err)
	}
	body := fake.bodies[0]
	if body["max_completion_tokens"] != float64(500) || body["model"] != "q-model" {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["max_tokens"]; ok {
		t.Error("openai preset must not send max_tokens")
	}
}

func TestOpenAIContentShapes(t *testing.T) {
	cases := []struct {
		name, content, want string
	}{
		{"string", `"plain reply"`, "plain reply"},
		{"mistral chunks", `[{"type":"thinking","thinking":[{"type":"text","text":"hmm"}]},{"type":"text","text":"the answer"}]`, "the answer"},
		{"think tag", `"<think>\nreasoning\n</think>\n\nthe answer"`, "the answer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := `{"choices":[{"message":{"content":` + c.content + `},"finish_reason":"stop"}]}`
			cl, _, _ := newFakeClient(t, config.ProviderOpenAICompatible, fakeReply{body: body})
			got, err := cl.ChatAboutTopic(context.Background(), TopicConfig{Topic: "x"}, "hi", nil, true)
			if err != nil || got != c.want {
				t.Errorf("reply = %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestOpenAIRefusalsAndEmptyReplies(t *testing.T) {
	cases := []struct {
		name, body string
		refused    bool
	}{
		{"refusal field", `{"choices":[{"message":{"content":null,"refusal":"I can't help with that."},"finish_reason":"stop"}]}`, true},
		{"content filter", `{"choices":[{"message":{"content":""},"finish_reason":"content_filter"}]}`, true},
		{"empty", `{"choices":[{"message":{"content":"  "},"finish_reason":"length"}]}`, false},
		{"no choices", `{"choices":[]}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cl, _, _ := newFakeClient(t, config.ProviderMistral, fakeReply{body: c.body})
			got, err := cl.ChatAboutTopic(context.Background(), TopicConfig{Topic: "x"}, "hi", nil, true)
			if err == nil || got != "" {
				t.Fatalf("reply = %q, err = %v; want an error", got, err)
			}
			if errors.Is(err, ErrRefused) != c.refused {
				t.Errorf("err = %v, refused want %v", err, c.refused)
			}
		})
	}
}

func TestOpenAIStatusErrorsAndRetries(t *testing.T) {
	t.Run("429 retried honoring Retry-After, then classified", func(t *testing.T) {
		c, fake, waits := newFakeClient(t, config.ProviderMistral,
			fakeReply{status: 429, retryAfter: "2"},
			fakeReply{status: 429},
			fakeReply{status: 429, body: `{"message":"slow down"}`},
		)
		_, err := c.ChatAboutTopic(context.Background(), TopicConfig{Topic: "x"}, "hi", nil, true)
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("err = %v, want ErrRateLimited", err)
		}
		if len(fake.bodies) != 3 {
			t.Errorf("requests = %d, want 1 + 2 retries", len(fake.bodies))
		}
		if len(*waits) != 2 || (*waits)[0] != 2*time.Second {
			t.Errorf("waits = %v, want Retry-After's 2s first", *waits)
		}
		if !strings.Contains(err.Error(), "slow down") {
			t.Errorf("error should carry the final response's body: %v", err)
		}
	})

	t.Run("503 then success", func(t *testing.T) {
		c, _, _ := newFakeClient(t, config.ProviderMistral, fakeReply{status: 503}, okReply("ok"))
		got, err := c.ChatAboutTopic(context.Background(), TopicConfig{Topic: "x"}, "hi", nil, true)
		if err != nil || got != "ok" {
			t.Fatalf("reply = %q, %v", got, err)
		}
	})

	for _, c := range []struct {
		status int
		want   error
	}{{401, ErrBadAuth}, {403, ErrBadAuth}} {
		cl, fake, _ := newFakeClient(t, config.ProviderMistral, fakeReply{status: c.status})
		_, err := cl.ChatAboutTopic(context.Background(), TopicConfig{Topic: "x"}, "hi", nil, true)
		if !errors.Is(err, c.want) || len(fake.bodies) != 1 {
			t.Errorf("status %d: err = %v after %d requests; want %v, no retry", c.status, err, len(fake.bodies), c.want)
		}
	}

	t.Run("400 is neither retried nor classified", func(t *testing.T) {
		c, fake, _ := newFakeClient(t, config.ProviderMistral, fakeReply{status: 400, body: `{"message":"bad model"}`})
		_, err := c.ChatAboutTopic(context.Background(), TopicConfig{Topic: "x"}, "hi", nil, true)
		if err == nil || errors.Is(err, ErrRateLimited) || errors.Is(err, ErrOverloaded) || errors.Is(err, ErrBadAuth) {
			t.Errorf("err = %v", err)
		}
		if len(fake.bodies) != 1 {
			t.Errorf("requests = %d", len(fake.bodies))
		}
	})
}

func TestBackendSelection(t *testing.T) {
	cases := []struct {
		cfg        config.Config
		backend    string
		configured bool
		pregen     string
	}{
		{config.Config{}, "anthropic", false, "native batch"},
		{config.Config{AIProvider: "anthropic", AIAPIKey: "k"}, "anthropic", true, "native batch"},
		{config.Config{AIProvider: "mistral", AIBaseURL: "https://api.mistral.ai/v1"}, "mistral", false, "sequential"},
		{config.Config{AIProvider: "mistral", AIBaseURL: "https://api.mistral.ai/v1", AIAPIKey: "k"}, "mistral", true, "sequential"},
		// A local server usually needs no key.
		{config.Config{AIProvider: "openai-compatible", AIBaseURL: "http://localhost:11434/v1"}, "openai-compatible", true, "sequential"},
	}
	for _, c := range cases {
		cl := New(c.cfg)
		if cl.Provider() != c.backend || cl.Configured() != c.configured || cl.PregenMode() != c.pregen {
			t.Errorf("%+v: got %s/%v/%s, want %s/%v/%s", c.cfg, cl.Provider(), cl.Configured(), cl.PregenMode(),
				c.backend, c.configured, c.pregen)
		}
	}
	// The endpoint tolerates a trailing slash on the base URL.
	b := New(config.Config{AIProvider: "mistral", AIBaseURL: "https://api.mistral.ai/v1/"}).backend.(*openAIBackend)
	if b.endpoint != "https://api.mistral.ai/v1/chat/completions" {
		t.Errorf("endpoint = %q", b.endpoint)
	}
}

func batchReqs(ids ...int64) []BatchQuestionRequest {
	out := make([]BatchQuestionRequest, len(ids))
	for i, id := range ids {
		out[i] = BatchQuestionRequest{ScheduleID: id, Cfg: TopicConfig{Topic: "x"}, Card: CardContent{Front: "a", Back: "b"}}
	}
	return out
}

func TestSequentialBatch(t *testing.T) {
	t.Run("skips a failed card and extracts the rest", func(t *testing.T) {
		c, fake, _ := newFakeClient(t, config.ProviderMistral,
			okReply("<question>one?</question>"),
			fakeReply{status: 400},
			okReply("<question>three?</question>"),
		)
		got, err := c.GenerateQuestionBatch(context.Background(), batchReqs(1, 2, 3))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[1] != "one?" || got[3] != "three?" {
			t.Errorf("questions = %v", got)
		}
		if fake.bodies[0]["model"] != "q-model" {
			t.Errorf("batch must use the question model, got %v", fake.bodies[0]["model"])
		}
	})

	t.Run("a rate limit ends the run but keeps what was done", func(t *testing.T) {
		c, fake, _ := newFakeClient(t, config.ProviderMistral,
			okReply("<question>one?</question>"),
			fakeReply{status: 429}, fakeReply{status: 429}, fakeReply{status: 429},
		)
		got, err := c.GenerateQuestionBatch(context.Background(), batchReqs(1, 2, 3))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[1] != "one?" {
			t.Errorf("questions = %v", got)
		}
		if len(fake.bodies) != 4 {
			t.Errorf("requests = %d; card 3 must not be attempted", len(fake.bodies))
		}
	})

	t.Run("paced and cancellable", func(t *testing.T) {
		c, fake, _ := newFakeClient(t, config.ProviderMistral, okReply("<question>one?</question>"))
		c.pregenInterval = time.Hour
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := c.GenerateQuestionBatch(ctx, batchReqs(1, 2))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want the context's", err)
		}
		if len(fake.bodies) != 1 {
			t.Errorf("requests = %d; the second must wait out the interval", len(fake.bodies))
		}
	})

	t.Run("unconfigured sends nothing", func(t *testing.T) {
		c := New(config.Config{AIProvider: "mistral", AIBaseURL: "http://127.0.0.1:1/v1"})
		if _, err := c.GenerateQuestionBatch(context.Background(), batchReqs(1)); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestRetryAfter(t *testing.T) {
	cases := map[string]time.Duration{
		"":      0,
		"3":     3 * time.Second,
		"0.5":   500 * time.Millisecond,
		"9999":  maxRetryAfter,
		"bogus": 0,
	}
	for h, want := range cases {
		if got := retryAfter(h); got != want {
			t.Errorf("retryAfter(%q) = %v, want %v", h, got, want)
		}
	}
}
