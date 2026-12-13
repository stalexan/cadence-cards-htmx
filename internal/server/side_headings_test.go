package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"cadence-cards/internal/sm2"
	"cadence-cards/internal/store"
)

// seedLabelled creates a bidirectional deck labelled English/Spanish with one
// card, alongside the unlabelled deck seed() makes, for t@example.com.
func (a *testApp) seedLabelled() store.Card {
	a.t.Helper()
	ctx := context.Background()
	plain := a.seed(false)
	u, _, err := a.store.GetUserByEmail(ctx, "t@example.com")
	if err != nil {
		a.t.Fatal(err)
	}
	en, es := "English", "Spanish"
	deck, err := a.store.CreateDeck(ctx, u.ID, store.DeckParams{
		Name: "Phrases", TopicID: plain.TopicID, IsBidirectional: true,
		Field1Label: &en, Field2Label: &es,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	card, err := a.store.CreateCard(ctx, u.ID, store.CardParams{
		DeckID: deck.ID, Front: "good morning", Back: "buenos días", Priority: sm2.PriorityA,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return card
}

func assertContains(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("%s missing %q", what, want)
		}
	}
}

func TestSideHeadingsOnCardPages(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seedLabelled()

	w := app.do("GET", fmt.Sprintf("/cards/%d", card.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("card page = %d", w.Code)
	}
	assertContains(t, "card page", w.Body.String(),
		"<h3>Front (English)</h3>", "<h3>Back (Spanish)</h3>",
		"Forward: front (English) → back (Spanish)",
		"Reversed: back (Spanish) → front (English)")

	w = app.do("GET", fmt.Sprintf("/cards/%d?edit=1", card.ID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("edit page = %d", w.Code)
	}
	assertContains(t, "edit form", w.Body.String(),
		`data-side-heading="front">Front (English)</label>`,
		`data-side-heading="back">Back (Spanish)</label>`,
		`data-front-heading="Front (English)" data-back-heading="Back (Spanish)"`,
		// The unlabelled deck's option falls back, so switching to it relabels.
		`data-front-heading="Front" data-back-heading="Back"`)

	w = app.do("GET", fmt.Sprintf("/cards/new?deckId=%d", card.DeckID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("new card page = %d", w.Code)
	}
	assertContains(t, "create form", w.Body.String(),
		`data-side-heading="front">Front (English)</label>`,
		`data-side-heading="back">Back (Spanish)</label>`)

	w = app.do("GET", fmt.Sprintf("/cards/deck-options?topicId=%d", card.TopicID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("deck options = %d", w.Code)
	}
	assertContains(t, "deck options", w.Body.String(),
		`data-front-heading="Front (English)" data-back-heading="Back (Spanish)"`)
}

func TestSideHeadingsOnDeckPageAndTable(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seedLabelled()

	w := app.do("GET", fmt.Sprintf("/decks/%d", card.DeckID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("deck page = %d", w.Code)
	}
	assertContains(t, "deck page", w.Body.String(),
		"Front (English)<", "<th>Back (Spanish)</th>",
		"also studied back (Spanish) → front (English)")

	// /cards mixes the labelled and unlabelled decks: one header cannot name
	// both, so it falls back.
	w = app.do("GET", "/cards", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("cards page = %d", w.Code)
	}
	body := w.Body.String()
	assertContains(t, "mixed cards table", body, "<th>Back</th>")
	if strings.Contains(body, "Back (Spanish)") {
		t.Error("mixed-deck table header claimed one deck's labels")
	}

	// Filtered to the labelled deck, the header names its sides.
	w = app.do("GET", fmt.Sprintf("/cards/table?deckId=%d", card.DeckID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("filtered table = %d", w.Code)
	}
	assertContains(t, "filtered table", w.Body.String(), "<th>Back (Spanish)</th>")
}

func TestSideHeadingsInPreviewAndAssist(t *testing.T) {
	app := newTestApp(t, stubAI{revision: revisionFixture})
	app.login("t@example.com")
	card := app.seedLabelled()
	deckID := fmt.Sprint(card.DeckID)

	w := app.do("POST", "/cards/preview", url.Values{
		"deckId": {deckID}, "front": {"f"}, "back": {"b"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("preview = %d", w.Code)
	}
	assertContains(t, "preview", w.Body.String(), ">Front (English)<", ">Back (Spanish)<")

	// An unresolvable deck still previews, with plain headings.
	w = app.do("POST", "/cards/preview", url.Values{
		"deckId": {"99999"}, "front": {"f"}, "back": {"b"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("preview (bad deck) = %d", w.Code)
	}
	assertContains(t, "preview (bad deck)", w.Body.String(), ">Front<", ">Back<")

	for _, instruction := range []string{"a greeting", ""} {
		w = app.do("POST", "/cards/assist", url.Values{
			"deckId": {deckID}, "instruction": {instruction},
			"front": {""}, "back": {""}, "note": {""},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("assist(%q) = %d", instruction, w.Code)
		}
		assertContains(t, fmt.Sprintf("assist(%q)", instruction), w.Body.String(),
			`data-side-heading="front">Front (English)</label>`,
			`data-side-heading="back">Back (Spanish)</label>`)
	}
}

func TestSideHeadingsOnStudyCard(t *testing.T) {
	app := newTestApp(t, nil)
	app.login("t@example.com")
	card := app.seedLabelled()

	w := app.do("GET", fmt.Sprintf("/study/%d/next?deckIds=%d&total=2&completed=0", card.TopicID, card.DeckID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("next = %d", w.Code)
	}
	// Whichever direction is served, both sides are headed with their labels.
	assertContains(t, "study card", w.Body.String(), "<h3>Front (English)</h3>", "<h3>Back (Spanish)</h3>")
}
