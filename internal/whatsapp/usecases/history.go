package usecases

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// placeholder is a template body's {{n}}.
var placeholder = regexp.MustCompile(`\{\{\s*(\d+)\s*\}\}`)

// historyLimit bounds each source of a number's history: conversations,
// chat messages per conversation, and template deliveries.
const historyLimit = 200

// HistoryItem is one message to or from a number: a chat message (the
// customer's, or a reply) or a template delivery.
type HistoryItem struct {
	ID             string
	ProviderID     string
	ConversationID string
	// MessageID is the template send a delivery belongs to.
	MessageID    string
	Direction    entities.Direction
	Type         string
	Text         string
	MediaURL     string
	TemplateName string
	Outcome      entities.Outcome
	Status       entities.Status
	ErrorText    string
	CreatedAt    time.Time
}

// History is everything exchanged with one number, newest first.
type History struct {
	Number        string
	CustomerName  string
	Conversations []*entities.Conversation
	Items         []HistoryItem
}

// History gathers what was exchanged with number through providerID, or
// through every number of the tenant when providerID is empty: the
// conversation's messages, which stay readable after WhatsApp's 24-hour
// window closes, and every template sent, whether or not the customer wrote
// back.
func (u *Inbox) History(ctx context.Context, tenantID, providerID, number, query string) (*History, error) {
	n, err := normaliseNumber(number)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if len(query) > maxSearch {
		return nil, invalid("query must be at most %d bytes", maxSearch)
	}
	h := &History{Number: n}

	convs, err := u.repo.ListConversations(ctx, tenantID, providerID, n, historyLimit, time.Time{})
	if err != nil {
		return nil, err
	}
	for _, c := range convs {
		if c.CustomerNumber != n {
			continue
		}
		h.Conversations = append(h.Conversations, c)
		h.CustomerName = cmp.Or(h.CustomerName, c.CustomerName)
		ms, err := u.repo.ListChatMessages(ctx, tenantID, c.ID, historyLimit, time.Time{})
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			h.Items = append(h.Items, HistoryItem{
				ID: m.ID, ProviderID: c.ProviderID, ConversationID: c.ID, Direction: m.Direction,
				Type: m.Type, Text: m.Text, MediaURL: m.MediaURL, Status: m.Status,
				ErrorText: m.ErrorText, CreatedAt: m.CreatedAt,
			})
		}
	}

	ds, err := u.repo.ListDeliveries(ctx, tenantID, entities.Filter{ProviderID: providerID, Number: n, Limit: historyLimit})
	if err != nil {
		return nil, err
	}
	sends := map[string]*entities.Message{}
	bodies := map[string]string{}
	for _, d := range ds {
		if d.ToNumber != n {
			continue
		}
		m, ok := sends[d.MessageID]
		if !ok {
			if m, err = u.repo.GetMessage(ctx, tenantID, d.MessageID); err != nil {
				return nil, err
			}
			sends[d.MessageID] = m
		}
		item := HistoryItem{
			ID: d.ID, ProviderID: d.ProviderID, MessageID: d.MessageID, Direction: entities.DirectionOutbound,
			Type: "template", Outcome: d.Outcome, Status: d.Status, ErrorText: d.ErrorText, CreatedAt: d.CreatedAt,
		}
		if m != nil {
			item.TemplateName = m.TemplateName
			key := m.ProviderID + "/" + m.TemplateID
			body, ok := bodies[key]
			if !ok {
				t, err := u.repo.GetTemplate(ctx, tenantID, m.ProviderID, m.TemplateID)
				if err != nil {
					return nil, err
				}
				if t != nil {
					body = t.Body
				}
				bodies[key] = body
			}
			item.Text = fillBody(body, d.Params)
		}
		h.CustomerName = cmp.Or(h.CustomerName, d.ToName)
		h.Items = append(h.Items, item)
	}

	if query != "" {
		h.Items = slices.DeleteFunc(h.Items, func(it HistoryItem) bool {
			return !holdsWords(it.Text+" "+it.TemplateName, query)
		})
	}
	slices.SortStableFunc(h.Items, func(a, b HistoryItem) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return h, nil
}

// holdsWords reports whether text holds every word of query, ignoring case.
func holdsWords(text, query string) bool {
	text = strings.ToLower(text)
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// maxSearch bounds a search's words.
const maxSearch = 100

// SearchHit is a chat message a search found, with its conversation.
type SearchHit struct {
	Message      *entities.ChatMessage
	Conversation *entities.Conversation
}

// Search finds chat messages by words in their text, or by part of the
// customer's name or number, newest first.
func (u *Inbox) Search(ctx context.Context, tenantID, providerID, query string, size int) ([]SearchHit, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if len(query) < 2 || len(query) > maxSearch {
		return nil, invalid("query must be 2 to %d bytes", maxSearch)
	}
	ms, err := u.repo.SearchChatMessages(ctx, tenantID, providerID, query, n)
	if err != nil {
		return nil, err
	}
	convs := map[string]*entities.Conversation{}
	out := make([]SearchHit, 0, len(ms))
	for _, m := range ms {
		c, ok := convs[m.ConversationID]
		if !ok {
			if c, err = u.repo.GetConversation(ctx, tenantID, m.ConversationID); err != nil {
				return nil, err
			}
			convs[m.ConversationID] = c
		}
		if c != nil {
			out = append(out, SearchHit{Message: m, Conversation: c})
		}
	}
	return out, nil
}

// fillBody puts a delivery's values into a template body. Values are kept
// only until a delivery is final, so a settled one shows the placeholders.
func fillBody(body string, params map[string]string) string {
	if len(params) == 0 {
		return body
	}
	return placeholder.ReplaceAllStringFunc(body, func(m string) string {
		if v, ok := params[placeholder.FindStringSubmatch(m)[1]]; ok {
			return v
		}
		return m
	})
}
