package fcm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// GoogleFCMBase is FCM's API origin.
const GoogleFCMBase = "https://fcm.googleapis.com"

// maxResponse caps how much of an answer is read. FCM's are a few hundred
// bytes; anything over is cut, which still leaves the error code, and a buffer
// can never be grown by a misbehaving server.
const maxResponse = 8 << 10

// bufferPool holds request and response buffers. A buffer that grew past
// maxPooled is dropped rather than kept, so the pool's footprint stays fixed.
var bufferPool = sync.Pool{New: func() any {
	b := make([]byte, 0, MaxMessageBytes+1024)
	return &b
}}

const maxPooled = 16 << 10

// GetBuffer takes a buffer from the pool, empty.
func GetBuffer() *[]byte {
	b := bufferPool.Get().(*[]byte)
	*b = (*b)[:0]
	return b
}

// PutBuffer returns a buffer. The caller must not use it, or anything sliced
// from it, afterwards.
func PutBuffer(b *[]byte) {
	if cap(*b) > maxPooled {
		return
	}
	bufferPool.Put(b)
}

// NewHTTPClient is the one client every FCM call shares, so sends to FCM
// reuse a few HTTP/2 connections instead of opening one each.
func NewHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ForceAttemptHTTP2 = true
	t.MaxIdleConns = 100
	t.MaxIdleConnsPerHost = 100
	t.IdleConnTimeout = 90 * time.Second
	return &http.Client{Timeout: 15 * time.Second, Transport: t}
}

// Client sends messages to FCM.
type Client struct {
	http *http.Client
	base string
}

// NewClient builds a client. base is GoogleFCMBase outside tests.
func NewClient(httpClient *http.Client, base string) *Client {
	return &Client{http: httpClient, base: base}
}

// Response is FCM's answer to one call.
type Response struct {
	Status     int
	RetryAfter string
	// Body is the start of the answer, in a pooled buffer. Release returns
	// it; nothing sliced from Body may be used after that.
	Body []byte
	buf  *[]byte
}

// Release returns the response's buffer to the pool.
func (r *Response) Release() {
	if r.buf != nil {
		PutBuffer(r.buf)
		r.buf = nil
		r.Body = nil
	}
}

// ErrTransport wraps a failure to get any answer from FCM.
var ErrTransport = errors.New("FCM could not be reached")

// Send posts one request body, as Template.Append builds it, to the project's
// send endpoint.
func (c *Client) Send(ctx context.Context, accessToken, projectID string, body []byte) (Response, error) {
	url := c.base + "/v1/projects/" + projectID + "/messages:send"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.http.Do(req)
	if err != nil {
		return Response{}, errors.Join(ErrTransport, err)
	}
	defer drainClose(resp.Body)

	buf := GetBuffer()
	n, err := readCapped(resp.Body, (*buf)[:cap(*buf)])
	if err != nil && !isTimeout(err) {
		PutBuffer(buf)
		return Response{}, errors.Join(ErrTransport, err)
	}
	*buf = (*buf)[:n]
	return Response{
		Status:     resp.StatusCode,
		RetryAfter: resp.Header.Get("Retry-After"),
		Body:       *buf,
		buf:        buf,
	}, nil
}

// readCapped fills dst from r, stopping at len(dst) or the end, without
// allocating.
func readCapped(r io.Reader, dst []byte) (int, error) {
	if len(dst) > maxResponse {
		dst = dst[:maxResponse]
	}
	n := 0
	for n < len(dst) {
		m, err := r.Read(dst[n:])
		n += m
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// drainClose reads what is left of a body, up to a bound, and closes it, so
// the connection goes back to the pool for the next send. Every response
// body in this package is closed here and nowhere else.
func drainClose(body io.ReadCloser) {
	_, _ = io.CopyN(io.Discard, body, maxResponse)
	_ = body.Close()
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
