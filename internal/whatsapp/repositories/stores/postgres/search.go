package postgres

import (
	"fmt"
	"strings"
)

// chatColumns are whatsapp_chat_messages' columns in the order storm's
// scanner reads them.
const chatColumns = `m.id, m.tenant_id, m.conversation_id, m.qontak_id, m.direction, m.sender_name,
	m.type, m.text, m.media_url, m.status, m.error_text, m.created_at, m.updated_at`

// likePattern makes q a substring pattern, with LIKE's own characters taken
// literally.
func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// searchChatSQL finds chat messages whose text, or whose conversation's
// customer name or number, holds q, newest first. fullText adds
// PostgreSQL's word search, which the GIN index on to_tsvector('simple',
// text) serves; the ILIKE tests are served by the pg_trgm indexes there and
// are a scan on SQLite.
func searchChatSQL(tid [16]byte, pid *[16]byte, q string, limit int, fullText bool) (string, []any) {
	args := []any{tid, likePattern(q)}
	like := "LIKE"
	if fullText {
		like = "ILIKE"
	}
	match := fmt.Sprintf(`m.text %[1]s $2 ESCAPE '\' OR c.customer_name %[1]s $2 ESCAPE '\' OR c.customer_number LIKE $2 ESCAPE '\'`, like)
	if fullText {
		args = append(args, q)
		match = fmt.Sprintf(`to_tsvector('simple', m.text) @@ websearch_to_tsquery('simple', $%d) OR %s`, len(args), match)
	}
	where := "m.tenant_id = $1"
	if pid != nil {
		args = append(args, *pid)
		where += fmt.Sprintf(" AND c.provider_id = $%d", len(args))
	}
	args = append(args, int64(limit))
	return fmt.Sprintf(`SELECT %s
FROM whatsapp_chat_messages m
JOIN whatsapp_conversations c ON c.id = m.conversation_id
WHERE %s AND (%s)
ORDER BY m.created_at DESC, m.id DESC
LIMIT $%d`, chatColumns, where, match, len(args)), args
}
