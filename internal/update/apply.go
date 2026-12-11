package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// maxAssetBytes bounds a download. A release package is around 30 MB.
const maxAssetBytes = 512 << 20

// ServiceUnit is the systemd unit the packages install.
const ServiceUnit = "panmail"

// Installer downloads, verifies and installs a release. It is what
// `panmail self-update` runs, as root.
type Installer struct {
	GitHub *GitHub
	Method Method
	Arch   string

	// Current is the version installed now: main.Version of the binary running
	// the helper, which for a package is the packaged binary itself.
	Current string

	// StatusPath is where progress is reported; empty to report nowhere.
	StatusPath string

	// BinaryPath is the executable replaced for MethodBinary.
	BinaryPath string

	// Run runs a command and returns its combined output. Swapped in tests.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)

	// SettleFor is how long the restarted service must stay up to count as
	// healthy, and StartTimeout how long it has to come up at all.
	SettleFor    time.Duration
	StartTimeout time.Duration

	// Sleep waits; swapped in tests so they do not take a minute.
	Sleep func(context.Context, time.Duration) error

	requestedBy string
}

// ErrNotNewer means the requested version is not an upgrade.
var ErrNotNewer = errors.New("requested version is not newer than the installed one")

// Apply installs target. A failure after the new package is installed rolls
// back to the current version when that version's package can be found.
func (in *Installer) Apply(ctx context.Context, target string, requestedBy string) (err error) {
	in.defaults()
	in.requestedBy = requestedBy

	to, err := ParseVersion(target)
	if err != nil {
		in.report(StateFailed, "", target, err.Error())
		return err
	}
	if to.Pre != "" {
		err := fmt.Errorf("%s is a pre-release; only releases are installed", to)
		in.report(StateFailed, "", to.String(), err.Error())
		return err
	}
	from, ferr := ParseVersion(in.Current)
	if ferr != nil {
		err := fmt.Errorf("the installed version %q is not a release, so there is nothing to compare an update to; install a release first", in.Current)
		in.report(StateFailed, in.Current, to.String(), err.Error())
		return err
	}
	if !Newer(from, to) {
		err := fmt.Errorf("%w: installed %s, requested %s", ErrNotNewer, from, to)
		in.report(StateFailed, from.String(), to.String(), err.Error())
		return err
	}

	fail := func(e error) error {
		in.report(StateFailed, from.String(), to.String(), e.Error())
		return e
	}

	in.report(StateDownloading, from.String(), to.String(), "Downloading "+to.String()+" from GitHub")
	rel, err := in.GitHub.ByVersion(ctx, to)
	if err != nil {
		return fail(fmt.Errorf("find release v%s: %w", to, err))
	}

	work, err := os.MkdirTemp("", "panmail-update-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(work)

	switch in.Method {
	case MethodDeb, MethodRPM:
		return in.applyPackage(ctx, rel, from, to, work, fail)
	case MethodBinary:
		return in.applyBinary(ctx, rel, from, to, work, fail)
	}
	return fail(fmt.Errorf("a %s installation cannot update itself; run a newer image instead", in.Method))
}

func (in *Installer) applyPackage(ctx context.Context, rel *Release, from, to Version, work string, fail func(error) error) error {
	format, _ := in.Method.Format()
	newPkg, err := in.fetchVerified(ctx, rel, PackageAsset(to, format, in.Arch), work)
	if err != nil {
		return fail(err)
	}

	// The package to go back to, fetched before anything changes so a rollback
	// does not depend on GitHub being reachable at the worst moment. Its
	// absence does not stop the update — an install from a build that was
	// never released has nothing to return to — but it is said out loud.
	var oldPkg string
	if oldRel, err := in.GitHub.ByVersion(ctx, from); err == nil {
		oldDir := filepath.Join(work, "previous")
		if err := os.Mkdir(oldDir, 0o700); err == nil {
			oldPkg, err = in.fetchVerified(ctx, oldRel, PackageAsset(from, format, in.Arch), oldDir)
			if err != nil {
				slog.Warn("could not fetch the current version's package; this update cannot be rolled back automatically", "error", err)
				oldPkg = ""
			}
		}
	} else {
		slog.Warn("the current version has no release to roll back to", "version", from.String(), "error", err)
	}

	in.report(StateInstalling, from.String(), to.String(), "Installing "+filepath.Base(newPkg))
	if out, err := in.installPackage(ctx, format, newPkg, false); err != nil {
		return fail(fmt.Errorf("install %s: %w: %s", filepath.Base(newPkg), err, trimOutput(out)))
	}

	in.report(StateRestarting, from.String(), to.String(), "Restarting Panmail")
	herr := in.restartAndWatch(ctx)
	if herr == nil {
		in.report(StateSucceeded, from.String(), to.String(), "Panmail "+to.String()+" is running")
		return nil
	}

	if oldPkg == "" {
		return fail(fmt.Errorf("Panmail %s did not stay up (%v) and there is no package to roll back to; check `journalctl -u panmail`", to, herr))
	}
	slog.Error("the updated gateway did not stay up; rolling back", "to", to.String(), "back_to", from.String(), "error", herr)
	if out, err := in.installPackage(ctx, format, oldPkg, true); err != nil {
		return fail(fmt.Errorf("%s did not stay up (%v), and rolling back to %s failed: %w: %s", to, herr, from, err, trimOutput(out)))
	}
	if err := in.restartAndWatch(ctx); err != nil {
		return fail(fmt.Errorf("%s did not stay up (%v), and %s did not either after the rollback: %w", to, herr, from, err))
	}
	msg := fmt.Sprintf("%s did not stay up (%v); rolled back to %s", to, herr, from)
	in.report(StateRolledBack, from.String(), to.String(), msg)
	return errors.New(msg)
}

func (in *Installer) installPackage(ctx context.Context, format PackageFormat, path string, downgrade bool) ([]byte, error) {
	if format == FormatDeb {
		// dpkg allows a downgrade with only a warning.
		return in.Run(ctx, "dpkg", "-i", path)
	}
	args := []string{"-U", "--replacepkgs"}
	if downgrade {
		args = append(args, "--oldpackage")
	}
	return in.Run(ctx, "rpm", append(args, path)...)
}

// restartAndWatch restarts the service and waits for it to come up and stay
// up. The unit restarts on failure, so a binary that crashes at boot shows as
// a service that keeps leaving the active state rather than as a failed one.
func (in *Installer) restartAndWatch(ctx context.Context) error {
	// Re-enable as well as restart: packages built before prerm.sh learned to
	// tell an upgrade from a removal disable the unit on every upgrade.
	if out, err := in.Run(ctx, "systemctl", "enable", ServiceUnit); err != nil {
		slog.Warn("could not enable the panmail unit", "error", err, "output", trimOutput(out))
	}
	if out, err := in.Run(ctx, "systemctl", "restart", ServiceUnit); err != nil {
		return fmt.Errorf("systemctl restart: %w: %s", err, trimOutput(out))
	}

	const step = 2 * time.Second
	deadline := in.StartTimeout
	var upFor time.Duration
	for waited := time.Duration(0); ; waited += step {
		if err := in.Sleep(ctx, step); err != nil {
			return err
		}
		out, _ := in.Run(ctx, "systemctl", "is-active", ServiceUnit)
		if strings.TrimSpace(string(out)) == "active" {
			upFor += step
			if upFor >= in.SettleFor {
				return nil
			}
			continue
		}
		upFor = 0
		if waited >= deadline {
			return fmt.Errorf("the service is %q after %s", strings.TrimSpace(string(out)), deadline)
		}
	}
}

func (in *Installer) applyBinary(ctx context.Context, rel *Release, from, to Version, work string, fail func(error) error) error {
	archive, err := in.fetchVerified(ctx, rel, ArchiveAsset(in.Arch), work)
	if err != nil {
		return fail(err)
	}
	in.report(StateInstalling, from.String(), to.String(), "Replacing "+in.BinaryPath)

	dir := filepath.Dir(in.BinaryPath)
	tmp, err := os.CreateTemp(dir, ".panmail-update-*")
	if err != nil {
		return fail(fmt.Errorf("cannot write next to %s (run as the user that owns it, or with sudo): %w", in.BinaryPath, err))
	}
	defer os.Remove(tmp.Name())
	if err := extractBinary(archive, tmp); err != nil {
		tmp.Close()
		return fail(err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}

	// Keep the old binary beside the new one, so going back is one mv.
	previous := in.BinaryPath + ".previous"
	if err := copyFile(in.BinaryPath, previous); err != nil {
		return fail(fmt.Errorf("keep a copy of the current binary: %w", err))
	}
	if err := os.Rename(tmp.Name(), in.BinaryPath); err != nil {
		return fail(err)
	}
	in.report(StateSucceeded, from.String(), to.String(),
		fmt.Sprintf("Installed %s at %s (the previous binary is at %s). Restart Panmail to run it.", to, in.BinaryPath, previous))
	return nil
}

// fetchVerified downloads one release asset into dir and checks it against the
// release's checksums.txt. A file that does not match is deleted.
func (in *Installer) fetchVerified(ctx context.Context, rel *Release, name, dir string) (string, error) {
	sumsURL, ok := rel.Assets["checksums.txt"]
	if !ok {
		return "", fmt.Errorf("release %s has no checksums.txt; refusing to install anything unverified", rel.Tag)
	}
	assetURL, ok := rel.Assets[name]
	if !ok {
		return "", fmt.Errorf("release %s has no %s", rel.Tag, name)
	}

	var sumsBuf strings.Builder
	if err := in.download(ctx, sumsURL, &sumsBuf, maxChecksums); err != nil {
		return "", fmt.Errorf("download checksums.txt: %w", err)
	}
	sums, err := ParseChecksums(strings.NewReader(sumsBuf.String()))
	if err != nil {
		return "", err
	}
	want, ok := sums[name]
	if !ok {
		return "", fmt.Errorf("checksums.txt in %s does not list %s", rel.Tag, name)
	}

	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	err = in.download(ctx, assetURL, io.MultiWriter(f, h), maxAssetBytes)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", fmt.Errorf("download %s: %w", name, err)
	}
	if got := [32]byte(h.Sum(nil)); got != want {
		os.Remove(path)
		return "", fmt.Errorf("%s does not match its checksum in checksums.txt (got %x, want %x)", name, got, want)
	}
	return path, nil
}

func (in *Installer) download(ctx context.Context, raw string, w io.Writer, limit int64) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	// Release assets are served from github.com (and redirected to its asset
	// host). A release document pointing anywhere else is not one GitHub wrote.
	if !in.GitHub.assetHostAllowed(u) {
		return fmt.Errorf("refusing to download from %s", u.Redacted())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	if in.GitHub.UserAgent != "" {
		req.Header.Set("User-Agent", in.GitHub.UserAgent)
	}
	resp, err := in.GitHub.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("larger than %d bytes", limit)
	}
	return nil
}

func (in *Installer) report(state State, from, to, msg string) {
	if in.StatusPath == "" {
		return
	}
	if err := WriteStatus(in.StatusPath, Status{
		State:       state,
		FromVersion: from,
		ToVersion:   to,
		Message:     msg,
		RequestedBy: in.requestedBy,
	}); err != nil {
		slog.Warn("could not write update status", "path", in.StatusPath, "error", err)
	}
}

func (in *Installer) defaults() {
	if in.Run == nil {
		in.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	if in.Sleep == nil {
		in.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	if in.SettleFor <= 0 {
		in.SettleFor = 20 * time.Second
	}
	if in.StartTimeout <= 0 {
		in.StartTimeout = 90 * time.Second
	}
	if in.Arch == "" {
		in.Arch = Arch()
	}
}

// extractBinary copies the panmail executable out of a release tarball.
func extractBinary(archive string, w io.Writer) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s has no panmail binary", filepath.Base(archive))
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == "panmail" {
			_, err := io.Copy(w, io.LimitReader(tr, maxAssetBytes))
			return err
		}
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func trimOutput(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 2000 {
		s = "…" + s[len(s)-2000:]
	}
	return s
}
