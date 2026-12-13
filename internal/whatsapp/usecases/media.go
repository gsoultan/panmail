package usecases

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/gsoultan/panmail/internal/webhook/egress"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// Media a provider must host itself (Qontak) is fetched from the link the
// caller gave and uploaded to the provider's storage before the send. WhatsApp
// takes documents up to 100 MB; nothing larger is read.
const (
	maxMediaBytes = 100 << 20
	mediaTimeout  = 2 * time.Minute
	maxFileName   = 200
)

// ErrNotMediaHost is an upload to a provider that fetches links itself.
var ErrNotMediaHost = errors.New("only a Qontak provider stores files; give Meta and Twilio a public https link")

// newMediaClient fetches a caller's media link. The link is the caller's to
// choose, so every connection, a redirect's included, is checked on the
// address actually dialled: a link to the operator's private network would
// otherwise have its answer uploaded where the caller can read it.
func newMediaClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: egress.Control}
	transport.Proxy = nil
	transport.DialContext = dialer.DialContext
	return &http.Client{
		Timeout:   mediaTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			if req.URL.Scheme != "https" {
				return errors.New("a redirect left https")
			}
			return nil
		},
	}
}

// capped reads at most n bytes and fails, rather than ending, past them, so
// an oversized file is refused instead of uploaded cut short.
type capped struct {
	r io.Reader
	n int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.n <= 0 {
		var one [1]byte
		if k, _ := c.r.Read(one[:]); k > 0 {
			return 0, invalid("the file is larger than WhatsApp's %d MB", maxMediaBytes>>20)
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.n {
		p = p[:c.n]
	}
	k, err := c.r.Read(p)
	c.n -= int64(k)
	return k, err
}

// mediaFileName names a fetched file: the name the caller gave, else the
// server's Content-Disposition, else the link's last path segment.
func mediaFileName(given string, resp *http.Response, link *url.URL) string {
	name := strings.TrimSpace(given)
	if name == "" {
		if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
			name = params["filename"]
		}
	}
	if name == "" {
		name = path.Base(link.Path)
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == '/' || r == '\\' || r == '"' {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" {
		name = "file"
	}
	if len(name) > maxFileName {
		name = name[len(name)-maxFileName:]
	}
	return name
}

// rehost returns the link to send media by. For a provider that sends only
// from its own storage it fetches link and uploads the file there; for any
// other it returns link unchanged.
func (g *Gateway) rehost(ctx context.Context, kind entities.Kind, d channels.Driver, link, fileName string) (string, error) {
	h, ok := d.(channels.MediaHost)
	if !ok || link == "" {
		return link, nil
	}
	u, err := url.Parse(link)
	plainOK := g.anyBaseURL && u != nil && u.Scheme == "http" // a fake server in tests
	if err != nil || (u.Scheme != "https" && !plainOK) || u.Host == "" || u.User != nil {
		return "", invalid("the media link must be a public https URL")
	}
	ctx, cancel := context.WithTimeout(ctx, mediaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", invalid("the media link must be a public https URL")
	}
	resp, err := g.media.Do(req)
	if err != nil {
		if errors.Is(err, egress.ErrDisallowed) {
			return "", invalid("the media link points at a private address; give a public https URL")
		}
		return "", invalid("could not fetch the media link for %s: %v", kind.Label(), errors.Unwrap(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", invalid("could not fetch the media link for %s: it answered %d", kind.Label(), resp.StatusCode)
	}
	if resp.ContentLength > maxMediaBytes {
		return "", invalid("the file is larger than WhatsApp's %d MB", maxMediaBytes>>20)
	}
	hosted, err := h.HostMedia(ctx, mediaFileName(fileName, resp, u), &capped{r: resp.Body, n: maxMediaBytes})
	if err != nil {
		var inv *InvalidError
		if errors.As(err, &inv) {
			return "", inv
		}
		return "", providerError(kind, fmt.Errorf("storing the file: %w", err))
	}
	return hosted, nil
}

// Upload stores a file on a provider that sends only from its own storage
// and returns the URL to send it by, for a send or a reply to name.
func (g *Gateway) Upload(ctx context.Context, p *entities.Provider, fileName string, r io.Reader) (string, error) {
	fileName = strings.TrimSpace(fileName)
	switch {
	case fileName == "" || len(fileName) > maxFileName || strings.ContainsAny(fileName, "/\\\"\r\n"):
		return "", invalid("file_name is required: a plain name of at most %d bytes, such as invoice.pdf", maxFileName)
	}
	d, err := g.Driver(p)
	if err != nil {
		return "", err
	}
	h, ok := d.(channels.MediaHost)
	if !ok {
		return "", ErrNotMediaHost
	}
	ctx, cancel := context.WithTimeout(ctx, mediaTimeout)
	defer cancel()
	url, err := h.HostMedia(ctx, fileName, r)
	if err != nil {
		return "", providerError(p.Kind, err)
	}
	return url, nil
}
