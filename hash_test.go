package main

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	for name, content := range files {
		path := filepath.Join(dir, name)
		check(t, os.MkdirAll(filepath.Dir(path), 0o755))
		if target, ok := strings.CutPrefix(content, "-> "); ok {
			check(t, os.Symlink(target, path))
		} else {
			check(t, os.WriteFile(path, []byte(content), 0o644))
		}
	}
}

func hashOf(t *testing.T, files map[string]string) result {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	got, err := hashTree(dir)
	check(t, err)
	return got
}

// h1 computes by hand the hash of name/content pairs given in name order.
func h1(pairs ...string) string {
	var summary string
	for i := 0; i < len(pairs); i += 2 {
		summary += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(pairs[i+1])), pairs[i])
	}
	sum := sha256.Sum256([]byte(summary))
	return "h1:" + base64.StdEncoding.EncodeToString(sum[:])
}

func TestKnownVector(t *testing.T) {
	got := hashOf(t, map[string]string{"a": "x\n"})
	if want := (result{visible: h1("a", "x\n")}); got != want {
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
	for name, files := range map[string]map[string]string{
		"absolute link outside": {"l": "-> " + filepath.Join(outside, "f")},
		"relative link outside": {"l": "-> .."},
		"dangling link outside": {"l": "-> ../missing"},
		"hidden link outside":   {".l": "-> .."},
		"link through a link":   {"d/self": "-> .", "l": "-> d/self/../.."},
		"newline in a name":     {"a\nb": "x"},
		"newline in a link":     {"a\nb": "-> a"},
	} {
		dir := filepath.Join(t.TempDir(), "root")
		writeTree(t, dir, files)
		if _, err := hashTree(dir); err == nil {
			t.Errorf("%s: no error", name)
		}
	}

	dir := t.TempDir()
	check(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644))
	if _, err := hashTree(dir); err == nil {
		t.Error("FIFO: no error")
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
	real := t.TempDir()
	writeTree(t, real, map[string]string{"a": "x", "l": "-> " + filepath.Join(real, "a")})
	link := filepath.Join(t.TempDir(), "root")
	check(t, os.Symlink(real, link))
	got, err := hashTree(link)
	check(t, err)
	want, err := hashTree(real)
	check(t, err)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
