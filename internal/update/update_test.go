package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseVersionAndNewer(t *testing.T) {
	for _, tc := range []struct {
		cur, latest string
		newer       bool
	}{
		{"2.2.5", "2.2.6", true},
		{"2.2.6", "2.2.6", false},
		{"2.2.7", "2.2.6", false},
		{"2.2.6", "2.3.0", true},
		{"2.9.9", "3.0.0", true},
		{"v2.2.6", "v2.2.10", true},
		// A build past a tag is at least that tag.
		{"2.2.6-3-gabc1234", "2.2.6", false},
		{"2.2.6-3-gabc1234", "2.2.7", true},
		// A pre-release is older than its release.
		{"2.3.0-rc.1", "2.3.0", true},
	} {
		c, err := ParseVersion(tc.cur)
		if err != nil {
			t.Fatalf("%s: %v", tc.cur, err)
		}
		l, err := ParseVersion(tc.latest)
		if err != nil {
			t.Fatalf("%s: %v", tc.latest, err)
		}
		if got := Newer(c, l); got != tc.newer {
			t.Errorf("Newer(%s, %s) = %v, want %v", tc.cur, tc.latest, got, tc.newer)
		}
	}
	for _, bad := range []string{"", "development", "ci", "2.2", "2.2.x", "02.1.0", "1.2.3.4"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) accepted", bad)
		}
	}
}

func TestParseMode(t *testing.T) {
	if ParseMode("automatic") != ModeAutomatic || ParseMode(" Automatic ") != ModeAutomatic {
		t.Error("automatic not recognised")
	}
	for _, s := range []string{"", "manual", "auto", "yes"} {
		if ParseMode(s) != ModeManual {
			t.Errorf("ParseMode(%q) is not manual", s)
		}
	}
}

func TestParseChecksums(t *testing.T) {
	sum := sha256.Sum256([]byte("x"))
	in := fmt.Sprintf("%x  panmail_linux_amd64.tar.gz\n\n%x *checksums-star\n", sum, sum)
	got, err := ParseChecksums(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got["panmail_linux_amd64.tar.gz"] != sum || got["checksums-star"] != sum {
		t.Fatalf("got %v", got)
	}
	if _, err := ParseChecksums(strings.NewReader("nothex  file\n")); err == nil {
		t.Error("accepted a bad sum")
	}
}

func TestDetect(t *testing.T) {
	env := func(vars map[string]string, files []string, exe string, rpm bool) Environment {
		return Environment{
			Getenv: func(k string) string { return vars[k] },
			Exists: func(p string) bool {
				for _, f := range files {
					if f == p {
						return true
					}
				}
				return false
			},
			Executable: func() (string, error) { return exe, nil },
			LookPath: func(string) (string, error) {
				if rpm {
					return "/usr/bin/rpm", nil
				}
				return "", errors.New("no")
			},
		}
	}
	for name, tc := range map[string]struct {
		env  Environment
		want Method
	}{
		"kubernetes": {env(map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}, nil, PackagedBinary, true), MethodKubernetes},
		"docker":     {env(nil, []string{"/.dockerenv"}, "/usr/local/bin/panmail", false), MethodContainer},
		"podman":     {env(nil, []string{"/run/.containerenv", "/var/lib/dpkg/info/panmail.list"}, PackagedBinary, false), MethodContainer},
		"deb":        {env(nil, []string{"/var/lib/dpkg/info/panmail.list"}, PackagedBinary, true), MethodDeb},
		"rpm":        {env(nil, nil, PackagedBinary, true), MethodRPM},
		"tarball":    {env(nil, nil, "/opt/panmail/panmail", true), MethodBinary},
	} {
		if got := Detect(tc.env); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}

func TestReadRequestRefusesSymlinkAndRemoves(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte(`{"version":"9.9.9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "request")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRequest(link); err == nil {
		t.Fatal("followed a symlink")
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatal("the symlink target was touched")
	}

	os.Remove(link)
	if err := WriteRequest(link, Request{Version: "2.2.7", RequestedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	if !RequestPending(link) {
		t.Fatal("request not pending")
	}
	r, err := ReadRequest(link)
	if err != nil || r.Version != "2.2.7" || r.RequestedBy != "u1" {
		t.Fatalf("got %+v, %v", r, err)
	}
	if RequestPending(link) {
		t.Fatal("request was not removed after reading")
	}
}

// fakeGitHub serves releases 2.2.6 and 2.2.7 with packages and checksums.
type fakeGitHub struct {
	srv      *httptest.Server
	packages map[string][]byte
	badSum   bool
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{packages: map[string][]byte{}}
	for _, v := range []string{"2.2.6", "2.2.7"} {
		f.packages[fmt.Sprintf("panmail_%s_linux_amd64.deb", v)] = []byte("deb " + v)
		f.packages[fmt.Sprintf("panmail_%s_linux_amd64.rpm", v)] = []byte("rpm " + v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/gsoultan/panmail/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		f.release(w, "2.2.7")
	})
	mux.HandleFunc("/repos/gsoultan/panmail/releases/tags/", func(w http.ResponseWriter, r *http.Request) {
		v := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/repos/gsoultan/panmail/releases/tags/"), "v")
		if v != "2.2.6" && v != "2.2.7" {
			http.NotFound(w, r)
			return
		}
		f.release(w, v)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "checksums.txt") {
			v := filepath.Base(filepath.Dir(r.URL.Path))
			for n, b := range f.packages {
				if strings.Contains(n, "_"+v+"_") {
					sum := sha256.Sum256(b)
					if f.badSum {
						sum[0] ^= 0xff
					}
					fmt.Fprintf(w, "%x  %s\n", sum, n)
				}
			}
			return
		}
		b, ok := f.packages[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) release(w http.ResponseWriter, v string) {
	type asset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}
	var assets []asset
	assets = append(assets, asset{"checksums.txt", f.srv.URL + "/download/" + v + "/checksums.txt"})
	for n := range f.packages {
		if strings.Contains(n, "_"+v+"_") {
			assets = append(assets, asset{n, f.srv.URL + "/download/" + v + "/" + n})
		}
	}
	json.NewEncoder(w).Encode(map[string]any{
		"tag_name":     "v" + v,
		"name":         "v" + v,
		"body":         "notes for " + v,
		"html_url":     "https://github.com/gsoultan/panmail/releases/tag/v" + v,
		"published_at": "2026-12-05T04:11:45Z",
		"assets":       assets,
	})
}

func (f *fakeGitHub) client() *GitHub {
	u, _ := url.Parse(f.srv.URL)
	return &GitHub{Client: f.srv.Client(), APIBase: f.srv.URL, Repository: DefaultRepository, AssetHosts: []string{u.Host}}
}

// fakeSystem records commands and plays systemd.
type fakeSystem struct {
	calls     []string
	installed string
	// badVersion never stays active.
	badVersion string
}

func (s *fakeSystem) run(_ context.Context, name string, args ...string) ([]byte, error) {
	s.calls = append(s.calls, name+" "+strings.Join(args, " "))
	switch name {
	case "dpkg", "rpm":
		b, err := os.ReadFile(args[len(args)-1])
		if err != nil {
			return nil, err
		}
		s.installed = strings.Fields(string(b))[1]
	case "systemctl":
		if args[0] == "is-active" {
			if s.installed == s.badVersion {
				return []byte("activating\n"), nil
			}
			return []byte("active\n"), nil
		}
	}
	return nil, nil
}

func newInstaller(f *fakeGitHub, sys *fakeSystem, method Method, current string, status string) *Installer {
	return &Installer{
		GitHub:       f.client(),
		Method:       method,
		Arch:         "amd64",
		Current:      current,
		StatusPath:   status,
		Run:          sys.run,
		Sleep:        func(context.Context, time.Duration) error { return nil },
		SettleFor:    4 * time.Second,
		StartTimeout: 10 * time.Second,
	}
}

func TestInstallerUpgradesPackage(t *testing.T) {
	f := newFakeGitHub(t)
	sys := &fakeSystem{installed: "2.2.6"}
	status := filepath.Join(t.TempDir(), "status.json")
	if err := newInstaller(f, sys, MethodDeb, "2.2.6", status).Apply(context.Background(), "2.2.7", "admin"); err != nil {
		t.Fatal(err)
	}
	if sys.installed != "2.2.7" {
		t.Fatalf("installed %s", sys.installed)
	}
	st, _ := ReadStatus(status)
	if st.State != StateSucceeded || st.ToVersion != "2.2.7" || st.RequestedBy != "admin" {
		t.Fatalf("status %+v", st)
	}
}

func TestInstallerRollsBackWhenNewVersionDoesNotStayUp(t *testing.T) {
	f := newFakeGitHub(t)
	sys := &fakeSystem{installed: "2.2.6", badVersion: "2.2.7"}
	status := filepath.Join(t.TempDir(), "status.json")
	err := newInstaller(f, sys, MethodRPM, "2.2.6", status).Apply(context.Background(), "2.2.7", "admin")
	if err == nil {
		t.Fatal("expected a failure")
	}
	if sys.installed != "2.2.6" {
		t.Fatalf("not rolled back: %s installed", sys.installed)
	}
	var sawOldPackage bool
	for _, c := range sys.calls {
		if strings.HasPrefix(c, "rpm -U --replacepkgs --oldpackage") {
			sawOldPackage = true
		}
	}
	if !sawOldPackage {
		t.Fatalf("rollback did not use --oldpackage: %v", sys.calls)
	}
	if st, _ := ReadStatus(status); st.State != StateRolledBack {
		t.Fatalf("status %+v", st)
	}
}

func TestInstallerRefuses(t *testing.T) {
	f := newFakeGitHub(t)
	for name, tc := range map[string]struct {
		current, target string
		badSum          bool
		method          Method
	}{
		"downgrade":       {"2.2.7", "2.2.6", false, MethodDeb},
		"same version":    {"2.2.7", "2.2.7", false, MethodDeb},
		"unreleased":      {"2.2.6", "2.2.8", false, MethodDeb},
		"bad checksum":    {"2.2.6", "2.2.7", true, MethodDeb},
		"not a version":   {"2.2.6", "../../etc", false, MethodDeb},
		"dev build":       {"development", "2.2.7", false, MethodDeb},
		"container":       {"2.2.6", "2.2.7", false, MethodContainer},
		"pre-release ask": {"2.2.6", "2.2.7-rc.1", false, MethodDeb},
	} {
		f.badSum = tc.badSum
		sys := &fakeSystem{installed: tc.current}
		err := newInstaller(f, sys, tc.method, tc.current, "").Apply(context.Background(), tc.target, "x")
		if err == nil {
			t.Errorf("%s: installed", name)
		}
		for _, c := range sys.calls {
			if strings.HasPrefix(c, "dpkg") || strings.HasPrefix(c, "rpm") {
				t.Errorf("%s: ran %s", name, c)
			}
		}
	}
	f.badSum = false
}

func TestCheckerRequestAndAutomaticMode(t *testing.T) {
	f := newFakeGitHub(t)
	dir := t.TempDir()
	mode := ModeManual
	c := &Checker{
		GitHub:      f.client(),
		Current:     "2.2.6",
		Method:      MethodDeb,
		Enabled:     true,
		RequestPath: filepath.Join(dir, "request"),
		StatusPath:  filepath.Join(dir, "status.json"),
		Mode:        func(context.Context) Mode { return mode },
		UnitActive:  func(context.Context) bool { return true },
	}

	r, err := c.Check(context.Background(), true)
	if err != nil || !r.Available || r.Latest.Version.String() != "2.2.7" {
		t.Fatalf("check: %+v %v", r, err)
	}

	// Manual: a check requests nothing.
	c.maybeAutoApply(context.Background(), r)
	if RequestPending(c.RequestPath) {
		t.Fatal("manual mode requested an update")
	}

	// Only the latest release may be requested.
	if err := c.Request(context.Background(), "2.2.6", "u", false); err == nil {
		t.Fatal("requested a version that is not the latest")
	}

	// Automatic: a check requests the update.
	mode = ModeAutomatic
	c.maybeAutoApply(context.Background(), r)
	req, err := ReadRequest(c.RequestPath)
	if err != nil || req.Version != "2.2.7" || !req.Automatic {
		t.Fatalf("request %+v %v", req, err)
	}

	// A version that was rolled back is not retried automatically.
	if err := WriteStatus(c.StatusPath, Status{State: StateRolledBack, ToVersion: "2.2.7"}); err != nil {
		t.Fatal(err)
	}
	c.maybeAutoApply(context.Background(), r)
	if RequestPending(c.RequestPath) {
		t.Fatal("retried a rolled-back version automatically")
	}

	// A click still may.
	if err := c.Request(context.Background(), "2.2.7", "u", false); err != nil {
		t.Fatal(err)
	}
	if err := c.Request(context.Background(), "2.2.7", "u", false); err == nil {
		t.Fatal("a second request while one is pending was accepted")
	}
}

func TestCheckerApplicability(t *testing.T) {
	dir := t.TempDir()
	c := &Checker{Current: "2.2.6", RequestPath: filepath.Join(dir, "request"), UnitActive: func(context.Context) bool { return false }}
	for _, m := range []Method{MethodContainer, MethodKubernetes, MethodBinary} {
		c.Method = m
		if ok, why := c.Applicability(context.Background()); ok || why == "" {
			t.Errorf("%s: applicable", m)
		}
	}
	c.Method = MethodDeb
	if ok, why := c.Applicability(context.Background()); ok || !strings.Contains(why, PathUnit) {
		t.Errorf("inactive unit: %v %q", ok, why)
	}
	c.UnitActive = func(context.Context) bool { return true }
	if ok, why := c.Applicability(context.Background()); !ok {
		t.Errorf("should apply: %q", why)
	}
	c.Current = "development"
	if ok, _ := c.Applicability(context.Background()); ok {
		t.Error("a development build is applicable")
	}
}

func TestCheckerDisabled(t *testing.T) {
	c := &Checker{Current: "2.2.6"}
	if _, err := c.Check(context.Background(), true); !errors.Is(err, ErrChecksDisabled) {
		t.Fatalf("got %v", err)
	}
}

func TestStaleProgressIsReportedAsFailed(t *testing.T) {
	dir := t.TempDir()
	c := &Checker{RequestPath: filepath.Join(dir, "request"), StatusPath: filepath.Join(dir, "status.json")}
	if err := WriteStatus(c.StatusPath, Status{State: StateInstalling, UpdatedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if s := c.Status(); s.State != StateFailed {
		t.Fatalf("got %+v", s)
	}
}
