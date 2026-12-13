package server

import (
	"errors"

	"cadence-cards/internal/claude"
)

// aiErrorMessage maps an AI failure to user-facing bubble copy, naming the
// assistant as the UI does (AI_ASSISTANT_NAME). The states are deliberately
// distinct so the user knows whether to retry now, wait, or tell the operator
// the key is broken. Studying itself never depends on these — the card and
// grading always render regardless of AI availability.
func (s *Server) aiErrorMessage(err error) string {
	name := s.cfg.AIAssistantName
	Name := capitalize(name)
	switch {
	case errors.Is(err, claude.ErrRateLimited):
		return Name + " is rate-limited right now. Wait a minute and try again."
	case errors.Is(err, claude.ErrOverloaded):
		return Name + "'s API is overloaded at the moment. Try again shortly."
	case errors.Is(err, claude.ErrNotConfigured):
		return "This server has no AI API key, so AI features are switched off. Set AI_API_KEY and restart to turn them on."
	case errors.Is(err, claude.ErrBadAuth):
		return "The server's AI API key was rejected — check the key and account credit."
	case errors.Is(err, claude.ErrRefused):
		return Name + " declined this request. Try rephrasing your message."
	default:
		return "Sorry, something went wrong while contacting " + name + ". Please try again."
	}
}
