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

func TestObserveCopies(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"bare/f": "x", "full/f": "x", "full/.h": "y",
		"other/f": "z", "otherhidden/f": "x", "otherhidden/.h": "z",
	})
	observeDirs := func(names ...string) ([]observed, error) {
		p := pkg{source: "s", version: "1"}
		for _, name := range names {
			p.dirs = append(p.dirs, filepath.Join(dir, name))
		}
		return observe([]pkg{p})
	}
	got, err := observeDirs("bare", "full")
	check(t, err)
	want := []observed{{"s", "1", h1("f", "x"), h1(".h", "y")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, names := range [][]string{{"bare", "other"}, {"full", "otherhidden"}} {
		if _, err := observeDirs(names...); err == nil {
			t.Errorf("%v: no error", names)
		}
	}
}

func TestReadRejects(t *testing.T) {
	good := `{"version": 1, "packages": [{"sources": ["s"], "visible": "h1:a"}]}`
	read := func(content string) error {
		path := filepath.Join(t.TempDir(), "lock")
		check(t, os.WriteFile(path, []byte(content), 0o644))
		_, err := readLock(path)
		return err
	}
	check(t, read(good))
	for name, content := range map[string]string{
		"empty file":      "",
		"unknown field":   strings.Replace(good, `"version"`, `"x": 1, "version"`, 1),
		"unknown version": strings.Replace(good, `"version": 1`, `"version": 2`, 1),
		"no sources":      strings.Replace(good, `["s"]`, `[]`, 1),
		"no hash":         strings.Replace(good, `h1:a`, ``, 1),
		"unknown prefix":  strings.Replace(good, `h1:a`, `h2:a`, 1),
		"unknown hidden":  strings.Replace(good, `"visible"`, `"hidden": "h2:a", "visible"`, 1),
		"duplicate entry": strings.Replace(good, `}]`, `}, {"sources": ["s"], "visible": "h1:b"}]`, 1),
		"repeated member": strings.Replace(good, `"visible"`, `"visible": "h1:stale", "visible"`, 1),
		"member case":     strings.Replace(good, `"visible"`, `"VISIBLE"`, 1),
		"trailing data":   good + good,
		"trailing brace":  good + "}",
		"merge conflict":  "<<<<<<< HEAD\n" + good + "\n=======\n" + good + "\n>>>>>>> x\n",
	} {
		if read(content) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWriteStable(t *testing.T) {
	dir := t.TempDir()
	write := func(packages ...entry) string {
		path := filepath.Join(dir, "lock")
		check(t, writeLock(path, lockFile{Version: 1, Packages: packages}))
		data, err := os.ReadFile(path)
		check(t, err)
		return string(data)
	}
	a1 := entry{Sources: []string{"a?x=1&y=2"}, Version: "1", Visible: "h1:a"}
	a2 := entry{Sources: []string{"a?x=1&y=2"}, Version: "2", Visible: "h1:a"}
	b := entry{Sources: []string{tf, tofu}, Visible: "h1:b", Hidden: "h1:h"}
	got := write(b, a2, a1)
	want := `{
  "version": 1,
  "packages": [
    {
      "sources": [
        "a?x=1&y=2"
      ],
      "version": "1",
      "visible": "h1:a"
    },
    {
      "sources": [
        "a?x=1&y=2"
      ],
      "version": "2",
      "visible": "h1:a"
    },
    {
      "sources": [
        "registry.opentofu.org/a/b/c",
        "registry.terraform.io/a/b/c"
      ],
      "visible": "h1:b",
      "hidden": "h1:h"
    }
  ]
}
`
	if got != want {
		t.Errorf("got:\n%s", got)
	}
	if got := write(); got != "{\n  \"version\": 1,\n  \"packages\": []\n}\n" {
		t.Errorf("empty lock:\n%s", got)
	}
}

func locked(version, visible, hidden string, sources ...string) entry {
	return entry{Sources: sources, Version: version, Visible: visible, Hidden: hidden}
}

func lockOf(entries ...entry) lockFile {
	return lockFile{Version: 1, Packages: append([]entry{}, entries...)}
}

func TestVerify(t *testing.T) {
	lock := lockOf(locked("1", "v", "h", tofu, tf))
	ok := observed{tf, "1", "v", "h"}
	if got := verify(lock, []observed{ok}); got != nil {
		t.Errorf("pass: %v", got)
	}
	// Each case: what is installed, and a word every problem list must contain.
	for name, obs := range map[string][]observed{
		"removed":            {},
		"added":              {ok, {"other", "", "v", ""}},
		"visible changed":    {{tf, "1", "w", "h"}},
		"hidden disappeared": {{tf, "1", "v", ""}},
		"hidden changed":     {{tf, "1", "v", "i"}},
		"version changed":    {{tf, "2", "v", "h"}},
		"address not listed": {{custom, "1", "v", "h"}},
	} {
		if got := verify(lock, obs); len(got) == 0 {
			t.Errorf("%s: passed", name)
		}
	}
	if got := verify(lockOf(locked("", "v", "", "s")), []observed{{"s", "", "v", "h"}}); len(got) != 1 {
		t.Errorf("hidden appeared: %v", got)
	}
	if got := verify(lock, nil); len(got) != 1 || !strings.Contains(got[0], "fresh data directory") {
		t.Errorf("no hint for a stale lock: %v", got)
	}
	got := verify(lockOf(locked("", "v", "", "s"), locked("", "v", "", "r")), nil)
	if len(got) != 2 || !strings.Contains(got[0], "s") || !strings.Contains(got[1], "r") {
		t.Errorf("nothing installed: %v", got)
	}
}

func TestUpdate(t *testing.T) {
	old := lockOf(locked("1", "v", "h", tofu, tf))
	for _, c := range []struct {
		name    string
		old     lockFile
		obs     []observed
		refused bool // without -accept-changed
		want    lockFile
	}{
		{"unchanged keeps both hosts", old, []observed{{tf, "1", "v", "h"}}, false, old},
		{"visible changed", old, []observed{{tf, "1", "w", "h"}}, true, lockOf(locked("1", "w", "h", tf))},
		{"hidden vanished", old, []observed{{tf, "1", "v", ""}}, true, lockOf(locked("1", "v", "", tf))},
		{"hidden appeared", lockOf(locked("1", "v", "", tf)), []observed{{tf, "1", "v", "h"}}, true, lockOf(locked("1", "v", "h", tf))},
		{"other host added", lockOf(locked("1", "v", "h", tf)), []observed{{tofu, "1", "v", "h"}}, false, lockOf(locked("1", "v", "h", tofu, tf))},
		{"other host differs", lockOf(locked("1", "v", "h", tf)), []observed{{tofu, "1", "w", "h"}}, true, lockOf(locked("1", "w", "h", tofu))},
		{"new version", old, []observed{{tf, "2", "w", ""}}, false, lockOf(locked("2", "w", "", tf))},
		{"custom host never merged", lockOf(locked("1", "v", "h", tf)), []observed{{custom, "1", "v", "h"}, {tf, "1", "v", "h"}}, false,
			lockOf(locked("1", "v", "h", custom), locked("1", "v", "h", tf))},
		{"both hosts installed", lockOf(), []observed{{tofu, "1", "v", "h"}, {tf, "1", "v", "h"}}, false, old},
		{"hosts now differ", old, []observed{{tofu, "1", "v", "h"}, {tf, "1", "w", "h"}}, true,
			lockOf(locked("1", "v", "h", tofu), locked("1", "w", "h", tf))},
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
