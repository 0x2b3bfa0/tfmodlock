package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	tf     = "registry.terraform.io/a/b/c"
	tofu   = "registry.opentofu.org/a/b/c"
	custom = "registry.example.com/a/b/c"
)

func TestWriteThenRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), lockName)
	f := lockOf(locked("a?x=1&y=2", "", "h1:a"), locked(tf, "1.0.0", "h1:b"))
	check(t, writeLock(path, f))
	want := lockHeader + `
module "a?x=1&y=2" {
  hashes = ["h1:a"]
}

module "registry.terraform.io/a/b/c" {
  version = "1.0.0"
  hashes  = ["h1:b"]
}
`
	if got := readFile(t, path); got != want {
		t.Errorf("got:\n%s", got)
	}
	got, err := readLock(path)
	check(t, err)
	if !reflect.DeepEqual(got, f) {
		t.Errorf("read %+v, want %+v", got, f)
	}

	check(t, writeLock(path, lockOf()))
	if got := readFile(t, path); got != lockHeader {
		t.Errorf("empty lock:\n%s", got)
	}
}

func TestReadRejectsUnparseable(t *testing.T) {
	path := filepath.Join(t.TempDir(), lockName)
	check(t, os.WriteFile(path, []byte("<<<<<<< HEAD\n"), 0o644))
	if _, err := readLock(path); err == nil {
		t.Error("merge conflict: no error")
	}
}

func locked(source, version, hash string) entry {
	return entry{Source: source, Version: version, Hashes: []string{hash}}
}

func lockOf(entries ...entry) lockFile {
	return lockFile{Modules: entries}
}

func TestVerify(t *testing.T) {
	lock := lockOf(locked(tofu, "1", "h"), locked(tf, "1", "h"))
	ok := found(tf, "1", "h")
	if got := verify(lock, []observed{ok}); got != nil {
		t.Errorf("pass: %v", got)
	}
	for name, obs := range map[string][]observed{
		"removed":            {},
		"added":              {ok, found("other", "", "h")},
		"changed":            {found(tf, "1", "i")},
		"version changed":    {found(tf, "2", "h")},
		"address not listed": {found(custom, "1", "h")},
	} {
		if got := verify(lock, obs); len(got) == 0 {
			t.Errorf("%s: passed", name)
		}
	}
	if got := verify(lockOf(locked(tf, "1", "h")), nil); len(got) != 1 || !strings.Contains(got[0], "fresh data directory") {
		t.Errorf("no hint for a stale lock: %v", got)
	}
	if got := verify(lockOf(), nil); got != nil {
		t.Errorf("nothing locked or installed: %v", got)
	}
}

func TestUpdate(t *testing.T) {
	old := lockOf(locked(tofu, "1", "h"), locked(tf, "1", "h"))
	for _, c := range []struct {
		name    string
		old     lockFile
		obs     []observed
		refused bool // without -accept-changed
		want    lockFile
	}{
		{"unchanged keeps both hosts", old, []observed{found(tf, "1", "h")}, false, old},
		{"changed", old, []observed{found(tf, "1", "i")}, true, lockOf(locked(tf, "1", "i"))},
		{"other host added", lockOf(locked(tf, "1", "h")), []observed{found(tofu, "1", "h")}, false, old},
		{"other host differs", lockOf(locked(tf, "1", "h")), []observed{found(tofu, "1", "i")}, true, lockOf(locked(tofu, "1", "i"))},
		{"new version", old, []observed{found(tf, "2", "i")}, false, lockOf(locked(tf, "2", "i"))},
		{"custom host kept apart", lockOf(locked(tf, "1", "h")), []observed{found(custom, "1", "h"), found(tf, "1", "h")}, false,
			lockOf(locked(custom, "1", "h"), locked(tf, "1", "h"))},
		{"both hosts installed", lockOf(), []observed{found(tofu, "1", "h"), found(tf, "1", "h")}, false, old},
		{"hosts now differ", old, []observed{found(tofu, "1", "h"), found(tf, "1", "i")}, true,
			lockOf(locked(tofu, "1", "h"), locked(tf, "1", "i"))},
		{"removed", old, nil, false, lockOf()},
	} {
		got, problems := update(c.old, c.obs, false)
		if (problems != nil) != c.refused {
			t.Errorf("%s: problems %v", c.name, problems)
		}
		if c.refused {
			got, problems = update(c.old, c.obs, true)
		}
		if problems != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v %v, want %+v", c.name, got, problems, c.want)
		}
	}
}
