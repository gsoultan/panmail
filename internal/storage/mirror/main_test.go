package main

import (
	"path/filepath"
	"testing"
)

// TestMirrorsAreFresh fails when a *_lite.gen.go twin no longer matches what
// its *_pg.go source would produce, so a store edited on the PostgreSQL side
// cannot leave SQLite running the old code.
func TestMirrorsAreFresh(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := run(root, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stale {
		t.Errorf("stale SQLite twin %s: run `make storm`", s)
	}
}

func TestRename(t *testing.T) {
	for in, want := range map[string]string{
		"pgStore": "liteStore", "pgx": "pgx", "pg": "pg", "pgclaim": "pgclaim", "page": "page", "store": "store",
	} {
		if got := rename(in); got != want {
			t.Errorf("rename(%q) = %q, want %q", in, got, want)
		}
	}
}
