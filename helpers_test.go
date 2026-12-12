package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mods is where init puts packages, relative to the root.
const mods = ".terraform/modules/"

// check stops the test on an error.
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// writeTree writes files under dir. Content "-> target" makes a symlink.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	check(t, os.MkdirAll(dir, 0o755))
	links := map[string]string{}
	for name, content := range files {
		path := filepath.Join(dir, name)
		check(t, os.MkdirAll(filepath.Dir(path), 0o755))
		if target, ok := strings.CutPrefix(content, "-> "); ok {
			links[path] = target
		} else {
			check(t, os.WriteFile(path, []byte(content), 0o644))
		}
	}
	// Windows needs a link's target to exist to tell a directory link apart.
	for _, path := range slices.Sorted(maps.Keys(links)) {
		check(t, os.Symlink(links[path], path))
	}
}

// writeRoot makes a root with the given manifest records and extra files.
// Relative Dirs are relative to the root, as init writes them.
func writeRoot(t *testing.T, records []call, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	data, err := json.Marshal(map[string]any{"Modules": append([]call{{Dir: "."}}, records...)})
	check(t, err)
	all := map[string]string{".terraform/modules/modules.json": string(data)}
	maps.Copy(all, files)
	writeTree(t, root, all)
	return root
}

// h1 computes by hand the hash of name/content pairs given in name order.
func h1(pairs ...string) string {
	var summary strings.Builder
	for pair := range slices.Chunk(pairs, 2) {
		fmt.Fprintf(&summary, "%x  %s\n", sha256.Sum256([]byte(pair[1])), pair[0])
	}
	sum := sha256.Sum256([]byte(summary.String()))
	return "h1:" + base64.StdEncoding.EncodeToString(sum[:])
}

// found is a package as observe would report it.
func found(source, version, hash string) observed {
	return observed{source: source, version: version, hash: hash}
}
