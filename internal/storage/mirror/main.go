// Command mirror writes the SQLite twin of every PostgreSQL store file.
//
// storm generates one package per table per engine: internal/storage/pg for
// PostgreSQL and internal/storage/lite for SQLite. The two have the same API,
// but they are different packages with different types, so a store written
// against one cannot run against the other. panmail runs on either engine,
// chosen by configuration at run time, so every store needs both.
//
// Rather than write each store twice, a store is written once, against the
// PostgreSQL packages, in a file named *_pg.go. This command copies each such
// file to *_lite.gen.go and changes exactly two things:
//
//   - imports of internal/storage/pg/... become internal/storage/lite/...
//   - identifiers spelled pgXxx become liteXxx, so the copy declares its own
//     names beside the original in the same package.
//
// A store that needs SQL of its own per engine declares it in hand-written
// files kept out of the mirror (anything not named *_pg.go), under the pgXxx
// and liteXxx names, and the mirrored code picks up the right one by name.
//
// Run it with `make storm`, which regenerates storm's packages first.
// TestMirrorsAreFresh fails when a committed twin is out of date.
//
//	go run ./internal/storage/mirror          rewrite every twin
//	go run ./internal/storage/mirror -check   fail if any twin is stale
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	pgImport   = "github.com/gsoultan/panmail/internal/storage/pg"
	liteImport = "github.com/gsoultan/panmail/internal/storage/lite"
	srcSuffix  = "_pg.go"
	dstSuffix  = "_lite.gen.go"
)

func main() {
	check := flag.Bool("check", false, "report stale twins instead of writing them")
	root := flag.String("root", ".", "module root")
	flag.Parse()

	stale, err := run(*root, !*check)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mirror:", err)
		os.Exit(1)
	}
	if *check && len(stale) > 0 {
		fmt.Fprintln(os.Stderr, "mirror: these SQLite twins are stale; run `make storm`:")
		for _, s := range stale {
			fmt.Fprintln(os.Stderr, "  "+s)
		}
		os.Exit(1)
	}
}

// run mirrors every *_pg.go under root. With write false it changes nothing
// and returns the twins that are missing, stale, or orphaned.
func run(root string, write bool) ([]string, error) {
	var stale []string
	sources := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "web", "storage":
				if path != root {
					return filepath.SkipDir
				}
			}
			return nil
		}
		name := d.Name()
		switch {
		case strings.HasSuffix(name, srcSuffix) && !strings.HasSuffix(name, "_test.go"):
			dst := strings.TrimSuffix(path, srcSuffix) + dstSuffix
			sources[dst] = true
			want, err := Mirror(path)
			if err != nil {
				return err
			}
			have, err := os.ReadFile(dst)
			if err == nil && bytes.Equal(have, want) {
				return nil
			}
			if !write {
				stale = append(stale, dst)
				return nil
			}
			return os.WriteFile(dst, want, 0o644)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// A twin whose source was deleted or renamed.
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "web", "storage":
				if path != root {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), dstSuffix) && !sources[path] {
			if !write {
				stale = append(stale, path)
				return nil
			}
			return os.Remove(path)
		}
		return nil
	})
	sort.Strings(stale)
	return stale, err
}

// Mirror returns the SQLite twin of the PostgreSQL store file at path.
func Mirror(path string) ([]byte, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	// The twin lands in the same package as its source, so a top-level name
	// the rename leaves alone would be declared twice.
	for _, d := range f.Decls {
		for _, name := range topLevelNames(d) {
			if rename(name) == name && name != "_" {
				return nil, fmt.Errorf("%s: top-level %s must be named pgXxx so its SQLite twin gets a name of its own", path, name)
			}
		}
	}

	rootImported := false
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		if p == pgImport && imp.Name == nil {
			rootImported = true
		}
		if p == pgImport || strings.HasPrefix(p, pgImport+"/") {
			imp.Path.Value = strconv.Quote(liteImport + strings.TrimPrefix(p, pgImport))
		}
	}

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			// storm's root package, which holds the cross-table queries, is
			// named for its engine: pg.X becomes lite.X.
			if x, ok := n.X.(*ast.Ident); ok && rootImported && x.Name == "pg" {
				x.Name = "lite"
			}
		case *ast.Ident:
			n.Name = rename(n.Name)
		}
		return true
	})

	var body bytes.Buffer
	if err := format.Node(&body, fset, f); err != nil {
		return nil, err
	}
	header := fmt.Sprintf("// Code generated by internal/storage/mirror from %s. DO NOT EDIT.\n\n", filepath.Base(path))
	out, err := format.Source(append([]byte(header), body.Bytes()...))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("format %s twin", path), err)
	}
	return out, nil
}

// rename maps pgXxx to liteXxx and leaves every other name alone.
func rename(name string) string {
	if len(name) > 2 && strings.HasPrefix(name, "pg") && name[2] >= 'A' && name[2] <= 'Z' {
		return "lite" + name[2:]
	}
	return name
}

// topLevelNames lists what a declaration adds to the package scope. A method
// adds nothing: it is scoped to its receiver, which is renamed with it.
func topLevelNames(d ast.Decl) []string {
	var out []string
	switch d := d.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil {
			out = append(out, d.Name.Name)
		}
	case *ast.GenDecl:
		for _, sp := range d.Specs {
			switch sp := sp.(type) {
			case *ast.TypeSpec:
				out = append(out, sp.Name.Name)
			case *ast.ValueSpec:
				for _, n := range sp.Names {
					out = append(out, n.Name)
				}
			}
		}
	}
	return out
}
