package responses

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
)

// maxCapture bounds how much of a body is copied out of a call. It is over
// maxBody so that a body a little too long is still whole when its
// credentials are masked.
const maxCapture = 64 << 10

// Captured is the last HTTP answer of a call made under WithCapture.
type Captured struct {
	// Limit is how much of the body to copy; 0 means maxCapture.
	Limit  int64
	Status int
	Body   string
}

// Any reports whether an answer came at all.
func (c *Captured) Any() bool { return c.Status != 0 }

type captureKey struct{}

// WithCapture returns a context under which a client built by CaptureClient
// copies the last HTTP answer into c. c belongs to one call at a time.
func WithCapture(ctx context.Context, c *Captured) context.Context {
	return context.WithValue(ctx, captureKey{}, c)
}

// CaptureClient is h with the answers of calls made under WithCapture copied
// out. Other calls are untouched.
func CaptureClient(h *http.Client) *http.Client {
	out := *h
	next := h.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	out.Transport = captureTransport{next: next}
	return &out
}

type captureTransport struct{ next http.RoundTripper }

func (t captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	c, _ := req.Context().Value(captureKey{}).(*Captured)
	if c == nil || err != nil {
		return resp, err
	}
	head, _ := io.ReadAll(io.LimitReader(resp.Body, cmp.Or(c.Limit, maxCapture)))
	c.Status, c.Body = resp.StatusCode, string(head)
	// The caller reads the same bytes, then the rest, and meets a read error
	// where it would have.
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	return resp, nil
}

func (t captureTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
