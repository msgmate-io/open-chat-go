-- ci#1284 EXPLAIN fixture: :chats chats x :per_chat messages (~50k rows).
-- Disposable database only; the script drops and recreates both tables.
\set ON_ERROR_STOP on
DROP TABLE IF EXISTS streaming_messages;
DROP TABLE IF EXISTS messages;
CREATE TABLE messages (
  id bigserial PRIMARY KEY, uuid text NOT NULL DEFAULT md5(random()::text),
  chat_id bigint NOT NULL, sender_id bigint, receiver_id bigint,
  data_type text NOT NULL DEFAULT 'text', text text, tool_calls jsonb, meta_data jsonb,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  read_at timestamptz, deleted_at timestamptz);
CREATE TABLE streaming_messages (
  id bigserial PRIMARY KEY, uuid text NOT NULL DEFAULT md5(random()::text),
  chat_id bigint, session_id text NOT NULL, seq bigint NOT NULL DEFAULT 0, text text,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz);
INSERT INTO messages (chat_id, sender_id, data_type, text, tool_calls, meta_data, created_at)
SELECT g % :chats, 1, 'text', 'fixture message ' || g, '[]'::jsonb,
       jsonb_build_object('idx', g), now() - (g || ' seconds')::interval
FROM generate_series(1, (:chats * :per_chat)) g;
INSERT INTO streaming_messages (chat_id, session_id, seq, text)
SELECT g % :chats, 'fixture-session-' || g, g, 'partial'
FROM generate_series(1, :chats) g;
CREATE INDEX idx_messages_chat_created_at ON messages (chat_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_messages_chat_uuid ON messages (chat_id, uuid);
CREATE UNIQUE INDEX idx_streaming_messages_session_id ON streaming_messages (session_id);
CREATE INDEX idx_streaming_messages_updated_at ON streaming_messages (updated_at) WHERE deleted_at IS NULL;
ANALYZE messages;
ANALYZE streaming_messages;
