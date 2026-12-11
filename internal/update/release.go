package update

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultRepository is where releases are published. goreleaser uploads every
// tag there with a checksums.txt beside the packages.
const DefaultRepository = "gsoultan/panmail"

// maxReleaseJSON bounds a release document. The largest real one is a few
// kilobytes of notes; this is room for a long changelog without letting a
// misbehaving proxy stream something unbounded into memory.
const maxReleaseJSON = 2 << 20

// maxChecksums bounds checksums.txt, which holds one short line per asset.
const maxChecksums = 64 << 10

// Release is the part of a GitHub release this package uses.
type Release struct {
	Tag         string
	Version     Version
	Name        string
	Notes       string
	URL         string
	PublishedAt time.Time
	Assets      map[string]string // name -> browser download URL
}

// ErrNoRelease means the repository has no published release (or none with
// that tag).
var ErrNoRelease = errors.New("no such release")

// GitHub reads releases from the GitHub REST API.
//
// No token: the repository is public and the unauthenticated limit is 60
// requests an hour per address, which a check every few hours does not come
// near. Requests go through http.DefaultTransport's proxy settings, so a
// gateway behind HTTPS_PROXY checks through it like everything else does.
type GitHub struct {
	Client     *http.Client
	APIBase    string // https://api.github.com
	Repository string // owner/name
	UserAgent  string

	// AssetHosts are the hosts downloads may start from. Nil means
	// https://github.com only, which is where every release asset link points;
	// tests set their own server here.
	AssetHosts []string
}

func (g *GitHub) assetHostAllowed(u *url.URL) bool {
	if g.AssetHosts == nil {
		return u.Scheme == "https" && u.Host == "github.com"
	}
	for _, h := range g.AssetHosts {
		if u.Host == h {
			return true
		}
	}
	return false
}

// NewGitHub returns a client for the default repository.
func NewGitHub(userAgent string) *GitHub {
	return &GitHub{
		Client:     &http.Client{Timeout: 30 * time.Second},
		APIBase:    "https://api.github.com",
		Repository: DefaultRepository,
		UserAgent:  userAgent,
	}
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// Latest returns the newest published, non-prerelease release.
func (g *GitHub) Latest(ctx context.Context) (*Release, error) {
	return g.get(ctx, "/repos/"+g.Repository+"/releases/latest")
}

// ByVersion returns the release tagged v<version>. Drafts and prereleases are
// refused: the install helper uses this to decide whether a requested version
// is something it may install.
func (g *GitHub) ByVersion(ctx context.Context, v Version) (*Release, error) {
	return g.get(ctx, "/repos/"+g.Repository+"/releases/tags/"+url.PathEscape("v"+v.String()))
}

func (g *GitHub) get(ctx context.Context, path string) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(g.APIBase, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if g.UserAgent != "" {
		req.Header.Set("User-Agent", g.UserAgent)
	}
	resp, err := g.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNoRelease
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub refused the request (HTTP %d); it rate-limits unauthenticated callers to 60 requests an hour per address", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered HTTP %d", resp.StatusCode)
	}

	var raw ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleaseJSON)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("read the release: %w", err)
	}
	if raw.Draft || raw.Prerelease {
		return nil, ErrNoRelease
	}
	v, err := ParseVersion(raw.TagName)
	if err != nil {
		return nil, fmt.Errorf("release tag %q: %w", raw.TagName, err)
	}
	rel := &Release{
		Tag:         raw.TagName,
		Version:     v,
		Name:        raw.Name,
		Notes:       raw.Body,
		URL:         raw.HTMLURL,
		PublishedAt: raw.PublishedAt,
		Assets:      make(map[string]string, len(raw.Assets)),
	}
	for _, a := range raw.Assets {
		rel.Assets[a.Name] = a.URL
	}
	return rel, nil
}

func (g *GitHub) client() *http.Client {
	if g.Client != nil {
		return g.Client
	}
	return http.DefaultClient
}

// PackageAsset names the file goreleaser publishes for a package format and
// architecture, matching .goreleaser.yaml's nfpm defaults.
func PackageAsset(v Version, format PackageFormat, arch string) string {
	return fmt.Sprintf("panmail_%s_linux_%s.%s", v.String(), arch, format)
}

// ArchiveAsset names the tarball for an architecture, matching
// .goreleaser.yaml's archives.name_template.
func ArchiveAsset(arch string) string {
	return fmt.Sprintf("panmail_linux_%s.tar.gz", arch)
}

// ParseChecksums reads goreleaser's checksums.txt: one "<sha256>  <name>" per
// line.
func ParseChecksums(r io.Reader) (map[string][32]byte, error) {
	out := map[string][32]byte{}
	sc := bufio.NewScanner(io.LimitReader(r, maxChecksums))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("checksums.txt: unexpected line %q", line)
		}
		sum, err := hex.DecodeString(fields[0])
		if err != nil || len(sum) != 32 {
			return nil, fmt.Errorf("checksums.txt: bad sha256 for %s", fields[1])
		}
		out[strings.TrimPrefix(fields[1], "*")] = [32]byte(sum)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
