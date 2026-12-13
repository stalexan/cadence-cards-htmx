package store

import "testing"

func TestSideHeading(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		side  string
		label *string
		want  string
	}{
		{"Front", str("English"), "Front (English)"},
		{"back", str("Spanish"), "back (Spanish)"},
		{"Front", str("  English  "), "Front (English)"},
		{"Front", nil, "Front"},
		{"Front", str(""), "Front"},
		{"Front", str("   "), "Front"},
		{"Front", str("front"), "Front"}, // never "Front (front)"
	}
	for _, c := range cases {
		if got := SideHeading(c.side, c.label); got != c.want {
			t.Errorf("SideHeading(%q, %v) = %q, want %q", c.side, c.label, got, c.want)
		}
	}
}

// Cards carry their deck's labels, and a reversed study item heads its
// prompt with the back side, so direction stays visible on the study screen.
func TestSideHeadingsReachCardsAndStudyItems(t *testing.T) {
	s := newTestStore(t)
	userID, topicID, _ := seed(t, s, true)
	en, es := "English", "Spanish"
	deck, err := s.CreateDeck(ctx, userID, DeckParams{
		Name: "Labelled", TopicID: topicID, IsBidirectional: true,
		Field1Label: &en, Field2Label: &es,
	})
	if err != nil {
		t.Fatalf("CreateDeck: %v", err)
	}
	created := mkCard(t, s, userID, deck.ID, "hello", "A")

	card, err := s.GetCard(ctx, userID, created.ID)
	if err != nil {
		t.Fatalf("GetCard: %v", err)
	}
	if f, b := card.SideHeadings(); f != "Front (English)" || b != "Back (Spanish)" {
		t.Errorf("card headings = %q/%q", f, b)
	}

	rev := card.ReverseSchedule()
	if rev == nil {
		t.Fatal("bidirectional card has no reverse schedule")
	}
	item, _, err := s.GetStudyItem(ctx, userID, rev.ID)
	if err != nil {
		t.Fatalf("GetStudyItem: %v", err)
	}
	if item.PromptLabel != "Back (Spanish)" || item.AnswerLabel != "Front (English)" {
		t.Errorf("reversed item headings = %q/%q", item.PromptLabel, item.AnswerLabel)
	}
}
