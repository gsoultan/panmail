package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Paths the packages set up. The gateway writes the request (its directory is
// owned by the panmail user); the root helper writes the status into a
// directory systemd creates for it, which the gateway can read and not write.
const (
	DefaultRequestPath = "/var/lib/panmail/update/request"
	DefaultStatusPath  = "/run/panmail-update/status.json"
	// PathUnit is the systemd unit that watches DefaultRequestPath.
	PathUnit = "panmail-update.path"
)

// maxRequestBytes bounds the request the helper reads. It is a version and a
// name; anything longer is not one of ours.
const maxRequestBytes = 4 << 10

// Request is what the gateway hands to the helper. Only Version is acted on;
// the rest is for the log.
type Request struct {
	Version     string    `json:"version"`
	RequestedBy string    `json:"requested_by,omitempty"`
	RequestedAt time.Time `json:"requested_at"`
	Automatic   bool      `json:"automatic,omitempty"`
}

// WriteRequest places a request atomically: written to a temporary file in the
// same directory and renamed, so the path unit never fires on half a file.
func WriteRequest(path string, r Request) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeAtomic(path, b, 0o640)
}

// ReadRequest reads and removes a request.
//
// It runs as root on a file in a directory the panmail user owns, so it opens
// with O_NOFOLLOW: a symlink planted there must not make root read (and then
// delete) something else. Removing a path removes the link itself, never its
// target, so the remove needs no such care.
func ReadRequest(path string) (Request, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Request{}, err
	}
	defer f.Close()
	defer os.Remove(path)

	st, err := f.Stat()
	if err != nil {
		return Request{}, err
	}
	if !st.Mode().IsRegular() {
		return Request{}, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRequestBytes+1))
	if err != nil {
		return Request{}, err
	}
	if len(b) > maxRequestBytes {
		return Request{}, fmt.Errorf("%s is larger than any update request", path)
	}
	var r Request
	if err := json.Unmarshal(b, &r); err != nil {
		return Request{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// RequestPending reports whether a request is waiting for the helper.
func RequestPending(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// State is where an update stands.
type State string

const (
	StateIdle        State = ""
	StateRequested   State = "requested"
	StateDownloading State = "downloading"
	StateInstalling  State = "installing"
	StateRestarting  State = "restarting"
	StateSucceeded   State = "succeeded"
	StateFailed      State = "failed"
	StateRolledBack  State = "rolled_back"
)

// Status is what the helper reports as it goes, and what the console shows.
type Status struct {
	State       State     `json:"state"`
	FromVersion string    `json:"from_version,omitempty"`
	ToVersion   string    `json:"to_version,omitempty"`
	Message     string    `json:"message,omitempty"`
	RequestedBy string    `json:"requested_by,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// WriteStatus replaces the status file atomically.
func WriteStatus(path string, s Status) error {
	if path == "" {
		return nil
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = time.Now().UTC()
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeAtomic(path, b, 0o644)
}

// ReadStatus returns the last status, or an idle one if there is none.
func ReadStatus(path string) (Status, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Status{}, nil
	}
	if err != nil {
		return Status{}, err
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		return Status{}, err
	}
	return s, nil
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
