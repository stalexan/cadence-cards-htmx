package chat

import (
	"testing"
	"time"

	"cadence-cards/internal/claude"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func TestCreateGetAppend(t *testing.T) {
	s := New()
	id := s.Create(1, 2, 3, []claude.Message{{Role: "assistant", Content: "Q?"}}, t0)
	if id == "" {
		t.Fatal("empty id")
	}
	if !s.Append(id, 1, 2, 3, []claude.Message{{Role: "user", Content: "A"}, {Role: "assistant", Content: "R"}}, t0) {
		t.Fatal("append failed")
	}
	msgs, ok := s.Get(id, 1, 2, 3)
	if !ok || len(msgs) != 3 || msgs[0].Content != "Q?" || msgs[2].Content != "R" {
		t.Fatalf("Get = %+v, %v", msgs, ok)
	}
}

func TestScopeMismatchIsNotFound(t *testing.T) {
	s := New()
	study := s.Create(1, 2, 3, nil, t0)
	topic := s.Create(1, 2, 0, nil, t0)
	for _, c := range []struct {
		name                  string
		id                    string
		user, topic, schedule int64
	}{
		{"other user", study, 9, 2, 3},
		{"other topic", study, 1, 9, 3},
		{"other card", study, 1, 2, 9},
		{"study id used as topic chat", study, 1, 2, 0},
		{"topic id used as study chat", topic, 1, 2, 3},
		{"unknown id", "bogus", 1, 2, 3},
	} {
		if _, ok := s.Get(c.id, c.user, c.topic, c.schedule); ok {
			t.Errorf("%s: Get ok", c.name)
		}
		if s.Append(c.id, c.user, c.topic, c.schedule, []claude.Message{{Role: "user", Content: "x"}}, t0) {
			t.Errorf("%s: Append ok", c.name)
		}
	}
	if msgs, _ := s.Get(study, 1, 2, 3); len(msgs) != 0 {
		t.Errorf("mismatched append leaked into transcript: %+v", msgs)
	}
}

func TestGetReturnsCopy(t *testing.T) {
	s := New()
	id := s.Create(1, 2, 0, []claude.Message{{Role: "user", Content: "orig"}}, t0)
	msgs, _ := s.Get(id, 1, 2, 0)
	msgs[0].Content = "mutated"
	if again, _ := s.Get(id, 1, 2, 0); again[0].Content != "orig" {
		t.Errorf("Get aliases stored transcript: %+v", again)
	}
}

func TestCleanupEvictsOnlyIdle(t *testing.T) {
	s := New()
	stale := s.Create(1, 2, 0, nil, t0)
	fresh := s.Create(1, 2, 0, nil, t0)
	// Touching fresh later keeps it alive past the stale one's TTL.
	s.Append(fresh, 1, 2, 0, nil, t0.Add(2*time.Hour))

	if n := s.Cleanup(t0.Add(IdleTTL + time.Hour)); n != 1 {
		t.Fatalf("Cleanup removed %d, want 1", n)
	}
	if _, ok := s.Get(stale, 1, 2, 0); ok {
		t.Error("stale conversation survived")
	}
	if _, ok := s.Get(fresh, 1, 2, 0); !ok {
		t.Error("recently touched conversation evicted")
	}
}

func TestIDsAreDistinct(t *testing.T) {
	s := New()
	seen := map[string]bool{}
	for range 1000 {
		id := s.Create(1, 1, 0, nil, t0)
		if id == "" || seen[id] {
			t.Fatalf("duplicate or empty id %q", id)
		}
		seen[id] = true
	}
}
