package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"cadence-cards/internal/claude"
	"cadence-cards/internal/sm2"
	"cadence-cards/internal/store"
)

// oobConversationID extracts the conversation ID a chat fragment hands the
// browser via the OOB #chat-conversation input ("" when absent).
func oobConversationID(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`id="chat-conversation" name="conversationId" value="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// The question fragment opens an in-memory conversation seeded with the
// generated question and hands its ID to the browser via the OOB input.
func TestStudyQuestionCreatesConversation(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seed(false)
	sched := card.ForwardSchedule()
	u, _, _ := app.store.GetUserByEmail(context.Background(), "t@example.com")

	w := app.do("POST", "/study/1/question", url.Values{"scheduleId": {itoa(sched.ID)}})
	convID := oobConversationID(t, w.Body.String())
	if w.Code != http.StatusOK || convID == "" {
		t.Fatalf("question = %d, body %q", w.Code, w.Body.String())
	}

	msgs, ok := app.srv.chats.Get(convID, u.ID, 1, sched.ID)
	if !ok {
		t.Fatalf("conversation %q not held in memory", convID)
	}
	if len(msgs) != 1 || msgs[0].Role != "assistant" || msgs[0].Content != "What does 'hola' mean?" {
		t.Errorf("transcript = %+v", msgs)
	}

	// Chat with the conversation ID appends both turns server-side.
	w = app.do("POST", "/study/1/chat", url.Values{
		"scheduleId": {itoa(sched.ID)}, "conversationId": {convID}, "message": {"hello"},
	})
	if w.Code != http.StatusOK || oobConversationID(t, w.Body.String()) != convID {
		t.Fatalf("chat = %d, body %q", w.Code, w.Body.String())
	}
	if msgs, _ = app.srv.chats.Get(convID, u.ID, 1, sched.ID); len(msgs) != 3 {
		t.Errorf("transcript after chat = %d messages, want 3", len(msgs))
	}
}

// A conversationId belonging to a different card, another user, or nobody (an
// evicted chat, or one lost to a restart) gets the same "expired" error bubble
// at 200 — htmx would drop a 404 body — and its transcript is never replayed
// to Claude or touched.
func TestStudyChatRejectsForeignConversation(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seed(false)
	sched := card.ForwardSchedule()
	ctx := context.Background()
	u, _, _ := app.store.GetUserByEmail(ctx, "t@example.com")

	// A conversation for a *different* schedule of the same user.
	other, err := app.store.CreateCard(ctx, u.ID, store.CardParams{
		DeckID: card.DeckID, Front: "adios", Back: "goodbye", Priority: sm2.PriorityA,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSched := other.ForwardSchedule().ID
	foreignConv := app.srv.chats.Create(u.ID, 1, otherSched,
		[]claude.Message{{Role: "assistant", Content: "secret question"}}, time.Now())

	expectExpired := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "This chat has expired") || !strings.Contains(body, "chat-error") {
			t.Errorf("%s = %d, body %q; want the expired bubble", name, w.Code, body)
		}
		if strings.Contains(body, "Correct!") || strings.Contains(body, "secret question") {
			t.Errorf("%s: AI consulted or foreign transcript leaked: %q", name, body)
		}
	}

	expectExpired("mismatched conversation", app.do("POST", "/study/1/chat", url.Values{
		"scheduleId": {itoa(sched.ID)}, "conversationId": {foreignConv}, "message": {"hi"},
	}))
	expectExpired("unknown conversation", app.do("POST", "/study/1/chat", url.Values{
		"scheduleId": {itoa(sched.ID)}, "conversationId": {"no-such-chat"}, "message": {"hi"},
	}))

	// Another user's conversationId is equally invisible.
	app.login("u2@example.com")
	topic2, err := app.store.CreateTopic(ctx, 2, store.TopicParams{Name: "Spanish"})
	if err != nil {
		t.Fatal(err)
	}
	expectExpired("cross-user conversation", app.do("POST", fmt.Sprintf("/chat/%d/message", topic2.ID), url.Values{
		"conversationId": {foreignConv}, "message": {"hi"},
	}))

	if msgs, _ := app.srv.chats.Get(foreignConv, u.ID, 1, otherSched); len(msgs) != 1 {
		t.Errorf("foreign transcript modified: %+v", msgs)
	}
}

// A scheduleId in the session URL re-serves the same card — but chats are
// ephemeral, so it comes back with an empty chat and a pending question rather
// than the earlier transcript — and /next pushes the session URL (including
// the served card and every repeated deckIds value) via the HX-Push-Url header.
func TestStudyNextResumesCurrentCard(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seed(false)
	sched := card.ForwardSchedule()

	// Build a transcript for the card.
	w := app.do("POST", "/study/1/question", url.Values{"scheduleId": {itoa(sched.ID)}})
	convID := oobConversationID(t, w.Body.String())
	if w.Code != http.StatusOK || convID == "" {
		t.Fatal("question failed")
	}
	if w := app.do("POST", "/study/1/chat", url.Values{
		"scheduleId": {itoa(sched.ID)}, "conversationId": {convID}, "message": {"my answer was hello"},
	}); w.Code != http.StatusOK {
		t.Fatal("chat failed")
	}

	resumeURL := fmt.Sprintf("/study/1/next?deckIds=1&deckIds=9&total=1&completed=0&scheduleId=%d", sched.ID)
	w = app.do("GET", resumeURL, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("resume = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "hola") {
		t.Errorf("resumed card missing card content: %q", body)
	}
	if strings.Contains(body, "my answer was hello") || strings.Contains(body, convID) {
		t.Error("resumed card restored the earlier chat; chats should be ephemeral")
	}
	if !strings.Contains(body, "chat-pending") {
		t.Error("resumed card should request a fresh question")
	}
	push := w.Header().Get("HX-Push-Url")
	for _, want := range []string{fmt.Sprintf("scheduleId=%d", sched.ID), "deckIds=1", "deckIds=9"} {
		if !strings.Contains(push, want) {
			t.Errorf("HX-Push-Url %q missing %q", push, want)
		}
	}
}

// A stale scheduleId (card graded, so no longer due) falls through to a fresh
// pick — here, with nothing else due, session completion.
func TestStudyNextStaleScheduleFallsBack(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seed(false)
	sched := card.ForwardSchedule()

	w := app.do("POST", fmt.Sprintf("/study/schedules/%d/grade", sched.ID), url.Values{
		"topicId": {"1"}, "grade": {"CORRECT_PERFECT_RECALL"}, "version": {"0"},
		"deckIds": {"1"}, "total": {"1"}, "completed": {"0"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("grade = %d", w.Code)
	}

	w = app.do("GET", fmt.Sprintf("/study/1/next?deckIds=1&total=1&completed=1&scheduleId=%d", sched.ID), nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Study Session Complete") {
		t.Errorf("stale resume = %d, want session complete, body %q", w.Code, w.Body.String())
	}
	if push := w.Header().Get("HX-Push-Url"); strings.Contains(push, "scheduleId") {
		t.Errorf("completion push %q should not carry a scheduleId", push)
	}
}
