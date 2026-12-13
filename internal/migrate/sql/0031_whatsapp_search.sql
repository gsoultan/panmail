-- Searching WhatsApp messages: by words in a message, and by part of a
-- customer's name or number.
--
-- On PostgreSQL a GIN index on to_tsvector('simple', text) serves word
-- search (websearch_to_tsquery), and pg_trgm's GIN indexes serve the ILIKE
-- substring matches on text, names and numbers, so both stay fast with
-- millions of messages. pg_trgm ships with PostgreSQL and is a trusted
-- extension from version 13: a database owner can create it.
--
-- SQLite has neither; its search is a LIKE scan, which is fine at the size a
-- SQLite gateway runs at. Each statement is one line so that {{PG_ONLY}}
-- comments the whole of it out there.
{{PG_ONLY}} CREATE EXTENSION IF NOT EXISTS pg_trgm;
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_whatsapp_chat_messages_text_fts ON whatsapp_chat_messages USING GIN (to_tsvector('simple', text));
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_whatsapp_chat_messages_text_trgm ON whatsapp_chat_messages USING GIN (text gin_trgm_ops);
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_whatsapp_conversations_name_trgm ON whatsapp_conversations USING GIN (customer_name gin_trgm_ops);
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_whatsapp_conversations_number_trgm ON whatsapp_conversations USING GIN (customer_number gin_trgm_ops);
