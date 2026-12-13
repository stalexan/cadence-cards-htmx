// Package chat holds chat transcripts in server memory. They are ephemeral by
// design: never written to the database, evicted after IdleTTL without use,
// and gone on restart. The browser carries only the opaque conversation ID, so
// the history replayed to Claude is always the server's own — never a
// transcript the browser could forge.
package chat

import (
	"crypto/rand"
	"encoding/base64"
	"slices"
	"sync"
	"time"

	"cadence-cards/internal/claude"
)

// IdleTTL is how long an untouched conversation survives before Cleanup
// evicts it.
const IdleTTL = 24 * time.Hour

// Store is a concurrency-safe in-memory map of conversations.
type Store struct {
	mu    sync.Mutex
	convs map[string]*conv
}

type conv struct {
	userID, topicID int64
	scheduleID      int64 // 0 = free-form topic chat
	msgs            []claude.Message
	touched         time.Time
}

// New returns an empty Store.
func New() *Store {
	return &Store{convs: make(map[string]*conv)}
}

// newID returns 128 random bits, URL-safe. Random rather than sequential so a
// stale tab's ID from before a restart can never alias a newer conversation.
func newID() string {
	b := make([]byte, 16)
	rand.Read(b) // never returns an error (crypto/rand panics instead)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Create opens a conversation owned by userID for topicID (scheduleID 0 =
// topic chat, otherwise a study card), seeded with initial, and returns its ID.
// Callers must already have authorized topicID/scheduleID for userID.
func (s *Store) Create(userID, topicID, scheduleID int64, initial []claude.Message, now time.Time) string {
	id := newID()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.convs[id] = &conv{
		userID: userID, topicID: topicID, scheduleID: scheduleID,
		msgs: slices.Clone(initial), touched: now,
	}
	return id
}

// lookup returns the conversation only if it exists and matches every scope
// field. Missing and not-owned are deliberately indistinguishable. s.mu held.
func (s *Store) lookup(id string, userID, topicID, scheduleID int64) *conv {
	c := s.convs[id]
	if c == nil || c.userID != userID || c.topicID != topicID || c.scheduleID != scheduleID {
		return nil
	}
	return c
}

// Get returns a copy of the transcript, or false when the conversation is
// missing, expired, or belongs to another user, topic, or card.
func (s *Store) Get(id string, userID, topicID, scheduleID int64) ([]claude.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.lookup(id, userID, topicID, scheduleID)
	if c == nil {
		return nil, false
	}
	return slices.Clone(c.msgs), true
}

// Append adds turns to a matching conversation and refreshes its idle clock.
// It reports false when the conversation is gone (e.g. evicted mid-request).
func (s *Store) Append(id string, userID, topicID, scheduleID int64, msgs []claude.Message, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.lookup(id, userID, topicID, scheduleID)
	if c == nil {
		return false
	}
	c.msgs = append(c.msgs, msgs...)
	c.touched = now
	return true
}

// Cleanup evicts conversations idle for longer than IdleTTL and returns how
// many it removed. Called from the hourly maintenance ticker.
func (s *Store) Cleanup(now time.Time) int {
	cutoff := now.Add(-IdleTTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, c := range s.convs {
		if c.touched.Before(cutoff) {
			delete(s.convs, id)
			n++
		}
	}
	return n
}
