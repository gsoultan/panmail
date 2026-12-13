package postgres

import (
	"fmt"
	"strings"
)

// chatColumns are telegram_chat_messages' columns in the order storm's
// scanner reads them.
const chatColumns = `m.id, m.tenant_id, m.conversation_id, m.bot_id, m.external_id, m.telegram_message_id,
	m.direction, m.sender_name, m.sender_username, m.type, m.text, m.file_id, m.file_name, m.mime_type,
	m.file_size, m.reply_to_message_id, m.edited, m.delivery_id, m.outcome, m.error_text, m.created_at, m.updated_at`

// likePattern makes q a substring pattern, with LIKE's own characters taken
// literally.
func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// searchScope narrows a search: to one bot, or to one conversation, whose
// title need not be matched since every message shares it.
type searchScope struct {
	bot          *[16]byte
	conversation *[16]byte
	before       int64
}

// searchChatSQL finds chat messages whose text, or whose chat's title or
// username, holds q, newest first. fullText adds PostgreSQL's word search,
// which the GIN index on to_tsvector('simple', text) serves; the ILIKE tests
// are served by the pg_trgm indexes there and are a scan on SQLite.
func searchChatSQL(tid [16]byte, scope searchScope, q string, limit int, fullText bool) (string, []any) {
	args := []any{tid, likePattern(q)}
	like := "LIKE"
	if fullText {
		like = "ILIKE"
	}
	match := fmt.Sprintf(`m.text %s $2 ESCAPE '\'`, like)
	if scope.conversation == nil {
		match += fmt.Sprintf(` OR c.title %[1]s $2 ESCAPE '\' OR c.username %[1]s $2 ESCAPE '\'`, like)
	}
	if fullText {
		args = append(args, q)
		match = fmt.Sprintf(`to_tsvector('simple', m.text) @@ websearch_to_tsquery('simple', $%d) OR %s`, len(args), match)
	}
	where := "m.tenant_id = $1"
	if scope.bot != nil {
		args = append(args, *scope.bot)
		where += fmt.Sprintf(" AND m.bot_id = $%d", len(args))
	}
	if scope.conversation != nil {
		args = append(args, *scope.conversation)
		where += fmt.Sprintf(" AND m.conversation_id = $%d", len(args))
	}
	if scope.before > 0 {
		args = append(args, scope.before)
		where += fmt.Sprintf(" AND m.created_at < $%d", len(args))
	}
	args = append(args, int64(limit))
	return fmt.Sprintf(`SELECT %s
FROM telegram_chat_messages m
JOIN telegram_conversations c ON c.id = m.conversation_id
WHERE %s AND (%s)
ORDER BY m.created_at DESC, m.id DESC
LIMIT $%d`, chatColumns, where, match, len(args)), args
}

// likeContains is a case-blind LIKE pattern matching query anywhere. The
// wildcard % is dropped from the query; an _ stays one, which only widens
// a match.
func likeContains(query string) string {
	return "%" + strings.NewReplacer("%", "", "\\", "").Replace(query) + "%"
}
