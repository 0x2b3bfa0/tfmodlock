package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func hashOf(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	got, err := hashPackage(dir)
	check(t, err)
	return got
}

func TestKnownVector(t *testing.T) {
	got := hashOf(t, map[string]string{"a": "x\n"})
	if want := h1("a", "x\n"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestDeletesDotFiles(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"a": "x", "sub/b": "y",
		".h": "z", ".git/config": "z", "sub/.git": "z", "sub/.d/f": "z", ".l": "-> ..",
	})
	got, err := hashPackage(dir)
	check(t, err)
	if want := hashOf(t, map[string]string{"a": "x", "sub/b": "y"}); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, name := range []string{".h", ".git", "sub/.git", "sub/.d", ".l"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s: not deleted", name)
		}
	}
}

func TestIgnoredMetadata(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a": "x"})
	before, err := hashPackage(dir)
	check(t, err)
	check(t, os.Chmod(filepath.Join(dir, "a"), 0o755))
	check(t, os.Chtimes(filepath.Join(dir, "a"), time.Unix(0, 0), time.Unix(0, 0)))
	check(t, os.MkdirAll(filepath.Join(dir, "empty/empty"), 0o700))
	after, err := hashPackage(dir)
	check(t, err)
	if after != before {
		t.Errorf("got %s, want %s", after, before)
	}
}

func TestDetects(t *testing.T) {
	base := map[string]string{"a": "b", "b": "line\n"}
	before := hashOf(t, base)
	for name, files := range map[string]map[string]string{
		"changed bytes":      {"a": "c", "b": "line\n"},
		"renamed file":       {"c": "b", "b": "line\n"},
		"CRLF instead of LF": {"a": "b", "b": "line\r\n"},
	} {
		if hashOf(t, files) == before {
			t.Errorf("%s: not detected", name)
		}
	}
}

func TestRejectsSymlinks(t *testing.T) {
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"f": "x"})
	rejects(t, map[string]map[string]string{
		"to a file":      {"a": "x", "l": "-> a"},
		"to a directory": {"d/f": "x", "l": "-> d"},
		"dangling":       {"l": "-> missing"},
		"outside":        {"l": "-> " + filepath.Join(outside, "f")},
		// Reads as inside the package, resolves outside it.
		"dangling through a link": {"d/self": "-> .", "l": "-> d/self/../../missing"},
	})
}

// rejects checks that none of the trees can be hashed.
func rejects(t *testing.T, trees map[string]map[string]string) {
	t.Helper()
	for name, files := range trees {
		dir := filepath.Join(t.TempDir(), "root")
		writeTree(t, dir, files)
		if _, err := hashPackage(dir); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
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
	if _, err := hashPackage(dir); err == nil {
		t.Error("A and a: no error")
	}

	// Only the directory names collide, so the walk must check those too.
	dir = t.TempDir()
	writeTree(t, dir, map[string]string{"A/x": "x", "a/y": "y"})
	if _, err := hashPackage(dir); err == nil {
		t.Error("A/x and a/y: no error")
	}
}

// A local source is installed as a link to the user's own directory.
func TestRejectsLinkedPackage(t *testing.T) {
	own := t.TempDir()
	writeTree(t, own, map[string]string{"main.tf": "x", ".git/config": "c", ".env": "s"})
	link := filepath.Join(t.TempDir(), "root")
	check(t, os.Symlink(own, link))
	if _, err := hashPackage(link); err == nil {
		t.Error("no error")
	}
	for _, name := range []string{".git/config", ".env"} {
		if _, err := os.Stat(filepath.Join(own, name)); err != nil {
			t.Error("deleted a file outside the package:", err)
		}
	}
}

func TestObserveCopies(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"bare/f": "x", "full/f": "x", "full/.h": "y", "other/f": "z"})
	observeDirs := func(names ...string) ([]observed, error) {
		p := pkg{source: "s", version: "1"}
		for _, name := range names {
			p.dirs = append(p.dirs, filepath.Join(dir, name))
		}
		return observe([]pkg{p})
	}
	got, err := observeDirs("bare", "full")
	check(t, err)
	if want := []observed{found("s", "1", h1("f", "x"))}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, err := observeDirs("bare", "other"); err == nil {
		t.Error("different copies: no error")
	}
}
