// Package ids converts between the string ids panmail's entities carry and the
// 16-byte uuids storm's generated packages take.
//
// Every id column is a uuid. PostgreSQL has always enforced that; SQLite's
// VARCHAR(36) did not, which is why the conversion is explicit here rather
// than left to whichever engine happens to be running.
package ids

import (
	"database/sql"
	"fmt"

	"github.com/google/uuid"
)

// Parse reads a uuid in its canonical text form.
func Parse(s string) ([16]byte, error) {
	u, err := uuid.Parse(s)
	if err != nil {
		return [16]byte{}, fmt.Errorf("invalid id %q: %w", s, err)
	}
	return u, nil
}

// Lookup reads an id that names a row to fetch. One that is not a uuid cannot
// name any row, so it reads as sql.ErrNoRows — the not-found every caller
// already handles — rather than as a malformed query.
func Lookup(s string) ([16]byte, error) {
	u, err := uuid.Parse(s)
	if err != nil {
		return [16]byte{}, sql.ErrNoRows
	}
	return u, nil
}

// ParseAll reads every id in ss, skipping any that is not a uuid: it cannot
// match a row, so dropping it from an IN list changes nothing.
func ParseAll(ss []string) [][16]byte {
	out := make([][16]byte, 0, len(ss))
	for _, s := range ss {
		if u, err := uuid.Parse(s); err == nil {
			out = append(out, u)
		}
	}
	return out
}

// String formats a uuid in canonical text form.
func String(b [16]byte) string {
	return uuid.UUID(b).String()
}
