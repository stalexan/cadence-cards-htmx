package server

import (
	"net/http"
	"time"

	"cadence-cards/internal/claude"
	"cadence-cards/internal/store"
)

// topicConfig loads a topic (ownership-checked) and builds its prompt config.
func (s *Server) topicConfig(r *http.Request, topicID int64) (store.Topic, claude.TopicConfig, error) {
	topic, err := s.store.GetTopic(r.Context(), userFrom(r).ID, topicID)
	if err != nil {
		return store.Topic{}, claude.TopicConfig{}, err
	}
	cfg := claude.NewTopicConfig(topic.Name, topic.TopicDescription, topic.Expertise, topic.Focus,
		topic.ContextType, topic.Example, topic.Question)
	return topic, cfg, nil
}

// expiredChatMessage is the error bubble for a conversation ID the server no
// longer knows — evicted after chat.IdleTTL, lost to a restart, or simply not
// this user's. Rendered at 200 (htmx would discard a 404 body, leaving the send
// button silently dead), and identical for every cause so nothing leaks.
const expiredChatMessage = "This chat has expired — refresh the page to start a new one."

// conversationFor loads the in-memory transcript referenced by the
// conversationId form value ("" = no conversation yet). It must belong to the
// user, the URL topic, and — for study chat — the given schedule (0 = topic
// chat). On a miss it renders the expired-chat bubble (echoing message) and
// reports !ok.
func (s *Server) conversationFor(w http.ResponseWriter, r *http.Request, topicID, scheduleID int64, message string) (convID string, history []claude.Message, ok bool) {
	convID = formStr(r, "conversationId")
	if convID == "" {
		return "", nil, true
	}
	history, ok = s.chats.Get(convID, userFrom(r).ID, topicID, scheduleID)
	if !ok {
		s.fragment(w, http.StatusOK, "chat_exchange", chatExchangeData{
			UserMessage: message, Assistant: expiredChatMessage, IsError: true,
		})
		return "", nil, false
	}
	return convID, history, true
}

// saveExchange records a successful user/assistant exchange, opening the
// conversation if this is its first. It returns the (possibly new) ID; a
// conversation evicted mid-request is reopened with just this exchange.
func (s *Server) saveExchange(r *http.Request, convID string, topicID, scheduleID int64, user, reply string) string {
	userID := userFrom(r).ID
	exchange := []claude.Message{{Role: "user", Content: user}, {Role: "assistant", Content: reply}}
	now := time.Now()
	if convID != "" && s.chats.Append(convID, userID, topicID, scheduleID, exchange, now) {
		return convID
	}
	return s.chats.Create(userID, topicID, scheduleID, exchange, now)
}

func (s *Server) handleChatIndex(w http.ResponseWriter, r *http.Request) {
	topics, err := s.store.ListTopics(r.Context(), userFrom(r).ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "chat_index", topics)
}

// chatComposerData feeds the shared chat_composer partial. ScheduleID 0 =
// topic chat (no hidden schedule input).
type chatComposerData struct {
	PostURL        string
	Placeholder    string
	ConversationID string
	ScheduleID     int64
}

// chatShowData feeds chat_show.html.
type chatShowData struct {
	Topic    store.Topic
	Composer chatComposerData
}

func (s *Server) handleChatShow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "topicId")
	if !ok {
		http.NotFound(w, r)
		return
	}
	topic, _, err := s.topicConfig(r, id)
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "chat_show", chatShowData{
		Topic: topic,
		Composer: chatComposerData{
			PostURL:     "/chat/" + itoa(id) + "/message",
			Placeholder: "Ask about " + topic.Name + "…",
		},
	})
}

// chatExchangeData feeds the chat_messages.html fragment: the user's bubble,
// Claude's reply, and an OOB update of the hidden conversation-ID input.
type chatExchangeData struct {
	UserMessage    string
	Assistant      string
	IsError        bool
	ConversationID string
}

func (s *Server) handleChatMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "topicId")
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, cfg, err := s.topicConfig(r, id)
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	message := formStr(r, "message")
	if message == "" {
		http.Error(w, "Message is required", http.StatusBadRequest)
		return
	}
	convID, history, ok := s.conversationFor(w, r, id, 0, message)
	if !ok {
		return
	}
	isFirst := len(history) == 0

	reply, err := s.ai.ChatAboutTopic(r.Context(), cfg, message, history, isFirst)
	data := chatExchangeData{UserMessage: message, ConversationID: convID}
	if err != nil {
		// Keep the conversation alive with an error bubble (matches the
		// Svelte chat's failure handling), with distinct copy per failure
		// class. A failed exchange leaves the transcript untouched.
		data.Assistant = s.aiErrorMessage(err)
		data.IsError = true
		s.fragment(w, http.StatusOK, "chat_exchange", data)
		return
	}

	data.Assistant = reply
	data.ConversationID = s.saveExchange(r, convID, id, 0, message, reply)
	s.fragment(w, http.StatusOK, "chat_exchange", data)
}
