package update

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Mode is the administrator's choice of who decides when to update.
type Mode string

const (
	// ModeManual checks for releases and shows them; an administrator clicks
	// to install. The default: an update restarts the gateway, and when that
	// happens should be somebody's decision unless they have said otherwise.
	ModeManual Mode = "manual"
	// ModeAutomatic installs a new release as soon as a check finds one, where
	// the installation can update itself.
	ModeAutomatic Mode = "automatic"
)

// ParseMode reads the stored column. Anything unrecognised, including empty,
// is manual: automatic is the one that has to be chosen.
func ParseMode(s string) Mode {
	if Mode(strings.ToLower(strings.TrimSpace(s))) == ModeAutomatic {
		return ModeAutomatic
	}
	return ModeManual
}

// DefaultInterval is how often a gateway asks GitHub about releases.
const DefaultInterval = 6 * time.Hour

// minForcedInterval throttles "Check now". Each click is a request against an
// unauthenticated limit of 60 an hour, shared by everything behind the same
// address.
const minForcedInterval = 10 * time.Second

// stuckAfter is when an update still reporting progress is presumed dead (the
// helper was killed, or the machine rebooted mid-install).
const stuckAfter = 20 * time.Minute

// Result is the outcome of the last check.
type Result struct {
	Current   string
	Latest    *Release
	Available bool
	CheckedAt time.Time
	Err       string
}

// Checker is the gateway's half: it finds releases and asks the helper to
// install one.
type Checker struct {
	GitHub      *GitHub
	Current     string
	Method      Method
	Enabled     bool
	Interval    time.Duration
	RequestPath string
	StatusPath  string

	// Mode returns the administrator's current choice. Read at each check, so
	// a change on the settings page applies from the next one.
	Mode func(context.Context) Mode

	// UnitActive reports whether panmail-update.path is active. Swapped in
	// tests.
	UnitActive func(ctx context.Context) bool

	now func() time.Time

	mu   sync.Mutex
	last Result
	sf   singleflight.Group
}

// Last returns the most recent check without making one.
func (c *Checker) Last() Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.last
	if r.Current == "" {
		r.Current = c.Current
	}
	return r
}

// ErrChecksDisabled is returned when the operator turned checking off.
var ErrChecksDisabled = errors.New("update checks are turned off on this gateway (--update-check=false)")

// Check asks GitHub for the latest release. Without force, a result younger
// than the interval is returned as is. Concurrent callers share one request.
func (c *Checker) Check(ctx context.Context, force bool) (Result, error) {
	if !c.Enabled {
		return c.Last(), ErrChecksDisabled
	}
	last := c.Last()
	age := c.clock().Sub(last.CheckedAt)
	if !last.CheckedAt.IsZero() && (age < minForcedInterval || (!force && age < c.interval())) {
		return last, nil
	}
	v, err, _ := c.sf.Do("check", func() (any, error) {
		return c.check(context.WithoutCancel(ctx)), nil
	})
	if err != nil {
		return Result{}, err
	}
	return v.(Result), nil
}

func (c *Checker) check(ctx context.Context) Result {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	r := Result{Current: c.Current, CheckedAt: c.clock()}
	rel, err := c.GitHub.Latest(ctx)
	if err != nil {
		r.Err = err.Error()
		// Keep showing the last release found rather than forgetting it
		// because GitHub was unreachable for one check.
		prev := c.Last()
		r.Latest, r.Available = prev.Latest, prev.Available
		slog.Warn("update check failed", "error", err)
	} else {
		r.Latest = rel
		if cur, err := ParseVersion(c.Current); err == nil {
			r.Available = Newer(cur, rel.Version)
		}
		if r.Available {
			slog.Info("a newer Panmail release is available", "current", c.Current, "latest", rel.Version.String(), "url", rel.URL)
		}
	}
	c.mu.Lock()
	c.last = r
	c.mu.Unlock()
	return r
}

// Applicability says whether this gateway can install an update itself, and
// why not when it cannot.
func (c *Checker) Applicability(ctx context.Context) (bool, string) {
	switch c.Method {
	case MethodDeb, MethodRPM:
	case MethodContainer:
		return false, "Panmail is running in a container. Containers are updated by running a newer image."
	case MethodKubernetes:
		return false, "Panmail is running on Kubernetes. Update the image of the Deployment."
	default:
		return false, "The console installs updates only for servers set up from the .deb or .rpm package. Run the command below on the server instead."
	}
	if _, err := ParseVersion(c.Current); err != nil {
		return false, fmt.Sprintf("This build (%s) is not a release, so there is nothing to compare an update to.", c.Current)
	}
	if st, err := os.Stat(filepath.Dir(c.RequestPath)); err != nil || !st.IsDir() {
		return false, "The update directory " + filepath.Dir(c.RequestPath) + " is missing. Reinstall the package once by hand to set it up."
	}
	if !c.unitActive(ctx) {
		return false, "One-click updates are turned off on this server (" + PathUnit + " is not active). Turn them on with: sudo systemctl enable --now " + PathUnit
	}
	return true, ""
}

// Status returns what the helper last reported, with a stale "in progress"
// turned into a failure so the page does not spin forever.
func (c *Checker) Status() Status {
	s, err := ReadStatus(c.StatusPath)
	if err != nil {
		return Status{State: StateFailed, Message: "could not read the update status: " + err.Error()}
	}
	if RequestPending(c.RequestPath) && !s.InProgress() {
		return Status{State: StateRequested, Message: "Waiting for the update service to start"}
	}
	if s.InProgress() && c.clock().Sub(s.UpdatedAt) > stuckAfter {
		s.State = StateFailed
		s.Message = "The update stopped reporting progress. Check `journalctl -u panmail-update` on the server."
	}
	return s
}

// InProgress reports whether the helper is part way through.
func (s Status) InProgress() bool {
	switch s.State {
	case StateRequested, StateDownloading, StateInstalling, StateRestarting:
		return true
	}
	return false
}

// ErrUpdateRunning means another update is already under way.
var ErrUpdateRunning = errors.New("an update is already in progress")

// Request asks the helper to install version, which must be the latest
// release this gateway has seen.
func (c *Checker) Request(ctx context.Context, version, by string, automatic bool) error {
	if ok, why := c.Applicability(ctx); !ok {
		return errors.New(why)
	}
	last := c.Last()
	if last.Latest == nil || !last.Available {
		return errors.New("no newer release is known; check for updates first")
	}
	if version != "" && version != last.Latest.Version.String() {
		return fmt.Errorf("%s is not the latest release (%s)", version, last.Latest.Version)
	}
	if c.Status().InProgress() {
		return ErrUpdateRunning
	}
	slog.Info("update requested", "from", c.Current, "to", last.Latest.Version.String(), "by", by, "automatic", automatic)
	return WriteRequest(c.RequestPath, Request{
		Version:     last.Latest.Version.String(),
		RequestedBy: by,
		RequestedAt: c.clock().UTC(),
		Automatic:   automatic,
	})
}

// Start checks once shortly after boot and then every interval, and in
// automatic mode requests the update a check finds. It returns when ctx ends.
func (c *Checker) Start(ctx context.Context) {
	if !c.Enabled {
		slog.Info("update checks are off")
		return
	}
	// A little after boot rather than at it: a fleet restarted together should
	// not ask GitHub at the same second, and boot has better things to do.
	first := time.Minute + time.Duration(rand.Int64N(int64(time.Minute)))
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		r, _ := c.Check(ctx, true)
		c.maybeAutoApply(ctx, r)
		t.Reset(c.interval())
	}
}

func (c *Checker) maybeAutoApply(ctx context.Context, r Result) {
	if c.Mode == nil || c.Mode(ctx) != ModeAutomatic || !r.Available || r.Latest == nil {
		return
	}
	if ok, why := c.Applicability(ctx); !ok {
		slog.Info("automatic updates are on but this gateway cannot install updates itself", "reason", why)
		return
	}
	target := r.Latest.Version.String()
	// A version that already failed or was rolled back here is not retried
	// on its own: it would restart the gateway every interval for nothing.
	// An administrator can still click to try it again.
	if s := c.Status(); s.ToVersion == target && (s.State == StateFailed || s.State == StateRolledBack) {
		return
	}
	if err := c.Request(ctx, target, "automatic update", true); err != nil && !errors.Is(err, ErrUpdateRunning) {
		slog.Warn("could not request an automatic update", "error", err)
	}
}

func (c *Checker) unitActive(ctx context.Context) bool {
	if c.UnitActive != nil {
		return c.UnitActive(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "systemctl", "is-active", PathUnit).Output()
	return strings.TrimSpace(string(out)) == "active"
}

func (c *Checker) interval() time.Duration {
	if c.Interval <= 0 {
		return DefaultInterval
	}
	return c.Interval
}

func (c *Checker) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}
