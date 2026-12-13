package server

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"cadence-cards/internal/claude"
	"cadence-cards/internal/config"
	"cadence-cards/internal/store"
)

// Each AI failure class renders its own bubble copy, always at HTTP 200 — the
// question and chat fragments are not on the htmx 409/422 error-swap
// whitelist, so an error status would be silently discarded by the client.
func TestAIErrorBubblesPerFailureClass(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"rate-limited", claude.ErrRateLimited, "rate-limited"},
		{"overloaded", claude.ErrOverloaded, "overloaded"},
		{"bad-auth", claude.ErrBadAuth, "API key was rejected"},
		{"refused", claude.ErrRefused, "declined this request"},
		{"generic", fmt.Errorf("boom"), "something went wrong"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			app := newTestApp(t, stubAI{err: c.err})
			app.login("t@example.com")
			card := app.seed(false)
			sched := card.ForwardSchedule()

			w := app.do("POST", "/study/1/question", url.Values{"scheduleId": {itoa(sched.ID)}})
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.want) {
				t.Errorf("question = %d, want copy %q in body %q", w.Code, c.want, w.Body.String())
			}
			w = app.do("POST", "/study/1/chat", url.Values{
				"scheduleId": {itoa(sched.ID)}, "message": {"hi"}, "history": {"[]"},
			})
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.want) {
				t.Errorf("study chat = %d, want copy %q", w.Code, c.want)
			}
			w = app.do("POST", "/chat/1/message", url.Values{"message": {"hi"}})
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.want) {
				t.Errorf("topic chat = %d, want copy %q", w.Code, c.want)
			}
		})
	}
}

// Studying must never be blocked by AI unavailability: the card renders, the
// failed question is an error bubble with the card's own prompt, and grading
// still works.
func TestGradingWorksWhenAIUnavailable(t *testing.T) {
	app := newTestApp(t, stubAI{err: claude.ErrOverloaded})
	app.login("t@example.com")
	card := app.seed(false)
	sched := card.ForwardSchedule()

	w := app.do("GET", "/study/1/next?deckIds=1&total=1&completed=0", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hola") ||
		!strings.Contains(w.Body.String(), "grade-area") {
		t.Fatalf("next = %d, card and grade area must render before any AI call", w.Code)
	}

	w = app.do("POST", "/study/1/question", url.Values{"scheduleId": {itoa(sched.ID)}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "You can practice with the following prompt: hola") {
		t.Errorf("failed question should fall back to the card prompt, body %q", w.Body.String())
	}

	w = app.do("POST", fmt.Sprintf("/study/schedules/%d/grade", sched.ID), url.Values{
		"topicId": {"1"}, "grade": {"CORRECT_PERFECT_RECALL"}, "version": {"0"},
		"deckIds": {"1"}, "total": {"1"}, "completed": {"0"},
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "grade-on-green") {
		t.Errorf("grade with AI down = %d, body %q", w.Code, w.Body.String())
	}
}

// The bubbles name the assistant the way the rest of the UI does, capitalized
// at the start of a sentence whatever AI_ASSISTANT_NAME's own case.
func TestAIErrorCopyNamesTheAssistant(t *testing.T) {
	s := &Server{cfg: config.Config{AIAssistantName: "the assistant"}}
	cases := map[error]string{
		claude.ErrRateLimited: "The assistant is rate-limited",
		claude.ErrOverloaded:  "The assistant's API is overloaded",
		claude.ErrRefused:     "The assistant declined",
		fmt.Errorf("boom"):    "while contacting the assistant.",
	}
	for err, want := range cases {
		if got := s.aiErrorMessage(err); !strings.Contains(got, want) {
			t.Errorf("%v: copy %q, want %q", err, got, want)
		}
	}
}

// With another provider configured, no page the AI features live on may still
// say "Claude".
func TestPagesNameTheConfiguredAssistant(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Config{EnablePublicRegistration: true, AIProvider: "mistral", AIModel: "m", AIMaxTokens: 100,
		AIAssistantName: "Mistral"}
	srv, handler, err := New(cfg, st, stubAI{question: "Q?"})
	if err != nil {
		t.Fatal(err)
	}
	app := &testApp{t: t, store: st, srv: srv, handler: handler}
	app.login("t@example.com")
	card := app.seed(false)

	pages := map[string]string{
		"/study":      "Study with Mistral",
		"/chat":       "Chat with Mistral",
		"/topics/new": "Mistral fills in the empty fields",
		"/cards/new":  "Draft with Mistral",
	}
	for path, want := range pages {
		w := app.do("GET", path, nil)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("GET %s = %d, want %q in the page", path, w.Code, want)
		}
		if strings.Contains(body, "Claude") {
			t.Errorf("GET %s still says Claude", path)
		}
	}

	w := app.do("GET", "/study/1/next?deckIds=1&total=1&completed=0", nil)
	if !strings.Contains(w.Body.String(), "Mistral is preparing a question") {
		t.Errorf("study card should name the assistant (schedule %d)", card.ForwardSchedule().ID)
	}
}
