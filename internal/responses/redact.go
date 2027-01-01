package responses

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// maxBody bounds a stored body.
	maxBody = 16 << 10
	hidden  = "[hidden]"
	cutNote = "… (cut)"
)

// secretWords are what a JSON key holds when its value is a credential.
var secretWords = []string{
	"token", "secret", "password", "passwd", "authorization", "apikey", "privatekey",
	"accesskey", "credential", "signature",
}

var keyNoise = strings.NewReplacer("_", "", "-", "", " ", "", ".", "")

func secretKey(k string) bool {
	k = keyNoise.Replace(strings.ToLower(k))
	for _, w := range secretWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// secretPair finds name=value and "name": "value" in text that is not valid
// JSON, such as a body that was cut off.
var secretPair = regexp.MustCompile(`(?i)([\w-]*(?:token|secret|passw(?:or)?d|authorization|api[_-]?key|private[_-]?key|access[_-]?key|credential|signature)[\w-]*"?\s*[:=]\s*)("(?:[^"\\]|\\.)*"?|(?:bearer\s+|basic\s+)?[^\s,&}"]+)`)

// Clean is body as it may be stored and shown: credentials masked, valid
// UTF-8, and at most maxBody bytes. JSON keeps its order of keys.
func Clean(body string) string {
	body = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(body, "\uFFFD"), "\x00", ""))
	if out, ok := maskJSON(body); ok {
		body = out
	} else {
		body = secretPair.ReplaceAllString(body, "${1}"+hidden)
	}
	if len(body) <= maxBody {
		return body
	}
	body = body[:maxBody-len(cutNote)]
	for len(body) > 0 && !utf8.ValidString(body) {
		body = body[:len(body)-1]
	}
	return body + cutNote
}

// maskJSON rewrites a JSON object or array with its credentials masked.
func maskJSON(body string) (string, bool) {
	if body == "" || (body[0] != '{' && body[0] != '[') || !json.Valid([]byte(body)) {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var w bytes.Buffer
	w.Grow(len(body))
	if err := maskValue(dec, &w, false); err != nil {
		return "", false
	}
	return w.String(), true
}

func maskValue(dec *json.Decoder, w *bytes.Buffer, mask bool) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := t.(json.Delim)
	if !ok {
		if mask && t != nil && t != "" {
			t = hidden
		}
		return writeJSON(w, t)
	}
	w.WriteByte(byte(d))
	for i := 0; dec.More(); i++ {
		if i > 0 {
			w.WriteByte(',')
		}
		m := mask
		if d == '{' {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := k.(string)
			if !ok {
				return io.ErrUnexpectedEOF
			}
			if err := writeJSON(w, name); err != nil {
				return err
			}
			w.WriteByte(':')
			m = mask || secretKey(name)
		}
		if err := maskValue(dec, w, m); err != nil {
			return err
		}
	}
	end, err := dec.Token()
	if err != nil {
		return err
	}
	c, ok := end.(json.Delim)
	if !ok {
		return io.ErrUnexpectedEOF
	}
	w.WriteByte(byte(c))
	return nil
}

func writeJSON(w *bytes.Buffer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	w.Truncate(w.Len() - 1) // Encode ends with a newline
	return nil
}
