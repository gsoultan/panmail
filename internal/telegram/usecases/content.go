package usecases

import (
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gsoultan/panmail/internal/telegram/botapi"
	"github.com/gsoultan/panmail/internal/telegram/entities"
)

// Telegram's bounds on a message.
const (
	maxText          = 4096
	maxCaption       = 1024
	maxButtonRows    = 10
	maxButtonsPerRow = 8
	maxButtonText    = 64
	maxCallbackData  = 64
	maxMediaURL      = 2048
)

// ParseModes are the parse modes a send takes, as Telegram spells them.
var parseModes = []string{"", "HTML", "MarkdownV2"}

// checkContent validates and normalises what a send or a reply says. A
// file type carries its file as MediaURL or MediaID.
func checkContent(c *entities.Content) error {
	c.Type = strings.ToLower(strings.TrimSpace(c.Type))
	if c.Type == "" {
		c.Type = "text"
	}
	if !slices.Contains(botapi.Types, c.Type) {
		return invalid("type must be one of %s", strings.Join(botapi.Types, ", "))
	}
	if !slices.Contains(parseModes, c.ParseMode) {
		return invalid("parse_mode must be HTML or MARKDOWN_V2, or none for plain text")
	}
	if !utf8.ValidString(c.Text) {
		return invalid("text must be valid UTF-8")
	}
	c.MediaURL = strings.TrimSpace(c.MediaURL)
	c.MediaID = strings.TrimSpace(c.MediaID)
	n := utf8.RuneCountInString(c.Text)
	if c.Type == "text" {
		switch {
		case strings.TrimSpace(c.Text) == "":
			return invalid("a text message needs text")
		case n > maxText:
			return invalid("a text message is at most %d characters", maxText)
		case c.MediaURL != "" || c.MediaID != "":
			return invalid("a text message carries no file; choose a file type such as photo or document")
		}
	} else {
		switch {
		case n > maxCaption:
			return invalid("a caption is at most %d characters", maxCaption)
		case c.MediaURL == "" && c.MediaID == "":
			return invalid("a %s needs a file: a media_url, or a media_id from UploadTelegramMedia", c.Type)
		case c.MediaURL != "" && c.MediaID != "":
			return invalid("give media_url or media_id, not both")
		case c.DisableLinkPreview:
			return invalid("disable_link_preview is for text messages")
		}
		if c.MediaURL != "" {
			u, err := url.Parse(c.MediaURL)
			if err != nil || u.Scheme != "https" || u.Host == "" || len(c.MediaURL) > maxMediaURL {
				return invalid("media_url must be an https URL of at most %d bytes", maxMediaURL)
			}
		}
	}
	return checkButtons(c.Buttons)
}

func checkButtons(rows [][]entities.Button) error {
	if len(rows) > maxButtonRows {
		return invalid("at most %d rows of buttons", maxButtonRows)
	}
	for _, row := range rows {
		if len(row) == 0 || len(row) > maxButtonsPerRow {
			return invalid("a row holds 1 to %d buttons", maxButtonsPerRow)
		}
		for i := range row {
			b := &row[i]
			b.Text = strings.TrimSpace(b.Text)
			switch {
			case b.Text == "" || utf8.RuneCountInString(b.Text) > maxButtonText:
				return invalid("a button's text is 1 to %d characters", maxButtonText)
			case (b.URL == "") == (b.CallbackData == ""):
				return invalid("button %q needs a url or callback_data, not both", b.Text)
			case len(b.CallbackData) > maxCallbackData:
				return invalid("callback_data is at most %d bytes", maxCallbackData)
			}
			if b.URL != "" {
				u, err := url.Parse(b.URL)
				if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "tg") || len(b.URL) > maxMediaURL {
					return invalid("button %q needs an http, https or tg URL", b.Text)
				}
			}
		}
	}
	return nil
}

// outgoing is a send's content as the client takes it, without the file.
func outgoing(chatID string, c entities.Content) botapi.Outgoing {
	var rows [][]botapi.Button
	for _, row := range c.Buttons {
		r := make([]botapi.Button, len(row))
		for i, b := range row {
			r[i] = botapi.Button(b)
		}
		rows = append(rows, r)
	}
	return botapi.Outgoing{
		ChatID: chatID, Type: c.Type, Text: c.Text, ParseMode: c.ParseMode,
		FileURL: c.MediaURL, Buttons: rows, Silent: c.Silent, Protect: c.ProtectContent,
		NoPreview: c.DisableLinkPreview,
	}
}

// checkChatID accepts a numeric chat id or a public @username.
func checkChatID(s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return "", invalid("a recipient needs a chat_id")
	case strings.HasPrefix(s, "@"):
		name := s[1:]
		if len(name) < 4 || len(name) > 32 || strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") != "" {
			return "", invalid("%q is not a Telegram @username", s)
		}
		return s, nil
	}
	digits := strings.TrimPrefix(s, "-")
	if digits == "" || len(digits) > 20 || strings.Trim(digits, "0123456789") != "" {
		return "", invalid("chat_id %q must be a number such as 123456789 or -1001234567890, or a channel's @username", s)
	}
	return s, nil
}
