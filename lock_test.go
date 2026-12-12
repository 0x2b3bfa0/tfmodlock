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

func TestReadRejects(t *testing.T) {
	good := `{"version": 1, "packages": [{"sources": ["s"], "hash": "h1:a"}]}`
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
		"old format":      strings.Replace(good, `"hash"`, `"visible"`, 1),
		"duplicate entry": strings.Replace(good, `}]`, `}, {"sources": ["s"], "hash": "h1:b"}]`, 1),
		"repeated member": strings.Replace(good, `"hash"`, `"hash": "h1:stale", "hash"`, 1),
		"member case":     strings.Replace(good, `"hash"`, `"HASH"`, 1),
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
	a1 := entry{Sources: []string{"a?x=1&y=2"}, Version: "1", Hash: "h1:a"}
	a2 := entry{Sources: []string{"a?x=1&y=2"}, Version: "2", Hash: "h1:a"}
	b := entry{Sources: []string{tf, tofu}, Hash: "h1:b"}
	got := write(b, a2, a1)
	want := `{
  "version": 1,
  "packages": [
    {
      "sources": [
        "a?x=1&y=2"
      ],
      "version": "1",
      "hash": "h1:a"
    },
    {
      "sources": [
        "a?x=1&y=2"
      ],
      "version": "2",
      "hash": "h1:a"
    },
    {
      "sources": [
        "registry.opentofu.org/a/b/c",
        "registry.terraform.io/a/b/c"
      ],
      "hash": "h1:b"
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

func locked(version, hash string, sources ...string) entry {
	return entry{Sources: sources, Version: version, Hash: hash}
}

func lockOf(entries ...entry) lockFile {
	return lockFile{Version: 1, Packages: append([]entry{}, entries...)}
}

func TestVerify(t *testing.T) {
	lock := lockOf(locked("1", "h", tofu, tf))
	ok := observed{identity{tf, "1"}, "h"}
	if got := verify(lock, []observed{ok}); got != nil {
		t.Errorf("pass: %v", got)
	}
	for name, obs := range map[string][]observed{
		"removed":            {},
		"added":              {ok, {identity{source: "other"}, "h"}},
		"changed":            {{identity{tf, "1"}, "i"}},
		"version changed":    {{identity{tf, "2"}, "h"}},
		"address not listed": {{identity{custom, "1"}, "h"}},
	} {
		if got := verify(lock, obs); len(got) == 0 {
			t.Errorf("%s: passed", name)
		}
	}
	if got := verify(lock, nil); len(got) != 1 || !strings.Contains(got[0], "fresh data directory") {
		t.Errorf("no hint for a stale lock: %v", got)
	}
	got := verify(lockOf(locked("", "h", "s"), locked("", "h", "r")), nil)
	if len(got) != 2 || !strings.Contains(got[0], "s") || !strings.Contains(got[1], "r") {
		t.Errorf("nothing installed: %v", got)
	}
}

func TestUpdate(t *testing.T) {
	old := lockOf(locked("1", "h", tofu, tf))
	for _, c := range []struct {
		name    string
		old     lockFile
		obs     []observed
		refused bool // without -accept-changed
		want    lockFile
	}{
		{"unchanged keeps both hosts", old, []observed{{identity{tf, "1"}, "h"}}, false, old},
		{"changed", old, []observed{{identity{tf, "1"}, "i"}}, true, lockOf(locked("1", "i", tf))},
		{"other host added", lockOf(locked("1", "h", tf)), []observed{{identity{tofu, "1"}, "h"}}, false, lockOf(locked("1", "h", tofu, tf))},
		{"other host differs", lockOf(locked("1", "h", tf)), []observed{{identity{tofu, "1"}, "i"}}, true, lockOf(locked("1", "i", tofu))},
		{"new version", old, []observed{{identity{tf, "2"}, "i"}}, false, lockOf(locked("2", "i", tf))},
		{"custom host never merged", lockOf(locked("1", "h", tf)), []observed{{identity{custom, "1"}, "h"}, {identity{tf, "1"}, "h"}}, false,
			lockOf(locked("1", "h", custom), locked("1", "h", tf))},
		{"both hosts installed", lockOf(), []observed{{identity{tofu, "1"}, "h"}, {identity{tf, "1"}, "h"}}, false, old},
		{"hosts now differ", old, []observed{{identity{tofu, "1"}, "h"}, {identity{tf, "1"}, "i"}}, true,
			lockOf(locked("1", "h", tofu), locked("1", "i", tf))},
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
