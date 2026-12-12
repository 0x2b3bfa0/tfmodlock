package main

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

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

func hashOf(t *testing.T, files map[string]string) hashes {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	got, err := hashTree(dir)
	check(t, err)
	return got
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

func TestKnownVector(t *testing.T) {
	got := hashOf(t, map[string]string{"a": "x\n"})
	if want := (hashes{visible: h1("a", "x\n")}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestHiddenSeparate(t *testing.T) {
	plain := hashOf(t, map[string]string{"a": "x"})
	for _, name := range []string{".h", "d/.h/f"} {
		got := hashOf(t, map[string]string{"a": "x", name: "y"})
		if got.visible != plain.visible || got.hidden != h1(name, "y") {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestGitIgnored(t *testing.T) {
	plain := hashOf(t, map[string]string{"a": "x", "sub/b": "y"})
	got := hashOf(t, map[string]string{"a": "x", "sub/b": "y", ".git/x": "z", "sub/.git": "z"})
	if got != plain {
		t.Errorf("got %+v, want %+v", got, plain)
	}
}

func TestIgnoredMetadata(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a": "x"})
	before, err := hashTree(dir)
	check(t, err)
	check(t, os.Chmod(filepath.Join(dir, "a"), 0o755))
	check(t, os.Chtimes(filepath.Join(dir, "a"), time.Unix(0, 0), time.Unix(0, 0)))
	check(t, os.MkdirAll(filepath.Join(dir, "empty/.empty"), 0o700))
	after, err := hashTree(dir)
	check(t, err)
	if after != before {
		t.Errorf("got %+v, want %+v", after, before)
	}
}

func TestDetects(t *testing.T) {
	base := map[string]string{"a": "b", "b": "line\n"}
	before := hashOf(t, base).visible
	for name, files := range map[string]map[string]string{
		"changed bytes":      {"a": "c", "b": "line\n"},
		"renamed file":       {"c": "b", "b": "line\n"},
		"file to symlink":    {"a": "-> b", "b": "line\n"},
		"CRLF instead of LF": {"a": "b", "b": "line\r\n"},
	} {
		if hashOf(t, files).visible == before {
			t.Errorf("%s: not detected", name)
		}
	}
}

func TestErrors(t *testing.T) {
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"f": "x"})
	rejects(t, map[string]map[string]string{
		"absolute link outside": {"l": "-> " + filepath.Join(outside, "f")},
		"relative link outside": {"l": "-> .."},
		"dangling link outside": {"l": "-> ../missing"},
		"hidden link outside":   {".l": "-> .."},
		"link through a link":   {"d/self": "-> .", "l": "-> d/self/../.."},
	})
}

// rejects checks that none of the trees can be hashed.
func rejects(t *testing.T, trees map[string]map[string]string) {
	t.Helper()
	for name, files := range trees {
		dir := filepath.Join(t.TempDir(), "root")
		writeTree(t, dir, files)
		if _, err := hashTree(dir); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDanglingInsideAllowed(t *testing.T) {
	// A later copy of a package lacks hidden files, so links to them dangle.
	hashOf(t, map[string]string{"l": "-> .missing", "d/l": "-> ../missing/f"})
}

func TestCaseCollision(t *testing.T) {
	if checkCase([]string{"a", "d/a", "d/b"}) != nil {
		t.Error("distinct paths rejected")
	}
	for _, paths := range [][]string{{"A", "a"}, {"d", "D"}, {"d/x", "d/X"}} {
		if checkCase(paths) == nil {
			t.Errorf("%v: no error", paths)
		}
	}

	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"A": "x", "a": "y"})
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Skip("case-insensitive volume")
	}
	if _, err := hashTree(dir); err == nil {
		t.Error("A and a: no error")
	}

	// Only the directory names collide, so the walk must check those too.
	dir = t.TempDir()
	writeTree(t, dir, map[string]string{"A/x": "x", "a/y": "y"})
	if _, err := hashTree(dir); err == nil {
		t.Error("A/x and a/y: no error")
	}
}

func TestSymlinkDir(t *testing.T) {
	got := hashOf(t, map[string]string{"d/f": "x", "link": "-> d"})
	if want := h1("d/f", "x", "link\x00symlink", "d"); got.visible != want {
		t.Errorf("got %s, want %s", got.visible, want)
	}
}

func TestSymlinkRoot(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a": "x", "l": "-> " + filepath.Join(dir, "a")})
	link := filepath.Join(t.TempDir(), "root")
	check(t, os.Symlink(dir, link))
	got, err := hashTree(link)
	check(t, err)
	want, err := hashTree(dir)
	check(t, err)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestObserveCopies(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"bare/f": "x", "full/f": "x", "full/.h": "y",
		"other/f": "z", "otherhidden/f": "x", "otherhidden/.h": "z",
	})
	observeDirs := func(names ...string) ([]observed, error) {
		p := pkg{identity: identity{"s", "1"}}
		for _, name := range names {
			p.dirs = append(p.dirs, filepath.Join(dir, name))
		}
		return observe([]pkg{p})
	}
	got, err := observeDirs("bare", "full")
	check(t, err)
	want := []observed{{identity{"s", "1"}, hashes{h1("f", "x"), h1(".h", "y")}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, names := range [][]string{{"bare", "other"}, {"full", "otherhidden"}} {
		if _, err := observeDirs(names...); err == nil {
			t.Errorf("%v: no error", names)
		}
	}
}
