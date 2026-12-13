-- Chat transcripts are ephemeral: they live in server memory (internal/chat)
-- and are never written to the database. Drop the tables 0003 created, and
-- with them every stored transcript. Their indexes go with them.
DROP TABLE chat_messages;
DROP TABLE conversations;
