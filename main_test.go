package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const source = "git::https://h/r.git?ref=v1"

func fixture(t *testing.T) string {
	t.Helper()
	t.Setenv("TF_DATA_DIR", "")
	return writeRoot(t, []call{{"a", source, "", mods + "a"}}, map[string]string{mods + "a/main.tf": "x"})
}

// cli runs a command line and returns the exit code and everything printed.
func cli(args ...string) (int, string) {
	var out bytes.Buffer
	code := run(args, &out, &out)
	return code, out.String()
}

func expect(t *testing.T, want int, args ...string) string {
	t.Helper()
	code, out := cli(args...)
	if code != want {
		t.Errorf("%v: exit %d, want %d\n%s", args, code, want, out)
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	check(t, err)
	return string(data)
}

func TestLockThenVerify(t *testing.T) {
	root := fixture(t)
	expect(t, 0, "lock", root)
	expect(t, 0, "verify", root)
	writeTree(t, root, map[string]string{mods + "a/main.tf": "changed"})
	if out := expect(t, 1, "verify", root); !strings.Contains(out, source) {
		t.Errorf("source not named:\n%s", out)
	}
	before := readFile(t, filepath.Join(root, lockName))
	if out := expect(t, 1, "lock", root); !strings.Contains(out, "-accept-changed") {
		t.Errorf("no hint:\n%s", out)
	}
	if readFile(t, filepath.Join(root, lockName)) != before {
		t.Error("refused lock was written")
	}
	expect(t, 0, "lock", "-accept-changed", root)
	expect(t, 0, "verify", root)
}

func TestNoLockFile(t *testing.T) {
	if out := expect(t, 1, "verify", fixture(t)); !strings.Contains(out, "not in the lock") {
		t.Errorf("no reason:\n%s", out)
	}
	t.Setenv("TF_DATA_DIR", "")
	expect(t, 0, "verify", t.TempDir()) // nothing locked, nothing installed
}

func TestBeforeInit(t *testing.T) {
	root := fixture(t)
	expect(t, 0, "lock", root)
	lock := filepath.Join(root, lockName)
	before := readFile(t, lock)
	check(t, os.RemoveAll(filepath.Join(root, ".terraform")))
	for _, args := range [][]string{{"verify", root}, {"lock", root}, {"lock", "-accept-changed", root}} {
		if out := expect(t, 1, args...); !strings.Contains(out, "init") {
			t.Errorf("no hint:\n%s", out)
		}
	}
	// A configuration without module calls has no manifest either.
	if out := expect(t, 1, "lock", root); !strings.Contains(out, "delete "+lock) {
		t.Errorf("no way out:\n%s", out)
	}
	if readFile(t, lock) != before {
		t.Error("lock file changed")
	}
}

func TestNoModules(t *testing.T) {
	t.Setenv("TF_DATA_DIR", "")
	root := t.TempDir()
	expect(t, 0, "lock", root)
	expect(t, 0, "verify", root)
	if got := readFile(t, filepath.Join(root, lockName)); got != lockHeader {
		t.Errorf("lock:\n%s", got)
	}
}

func TestDataDir(t *testing.T) {
	root := fixture(t)
	// Two more data directories with different content. The manifest of one
	// has relative Dirs and of the other absolute ones, as init writes them.
	for name, dir := range map[string]string{"env": "env", "flag": filepath.Join(root, "flag")} {
		data, err := json.Marshal(map[string]any{"Modules": []call{{"a", source, "", dir + "/modules/a"}}})
		check(t, err)
		writeTree(t, root, map[string]string{name + "/modules/modules.json": string(data), name + "/modules/a/main.tf": name})
	}
	t.Chdir(t.TempDir())
	lockWith := func(content string, args ...string) string {
		t.Helper()
		expect(t, 0, slices.Concat([]string{"lock", "-accept-changed"}, args, []string{root})...)
		got := readFile(t, filepath.Join(root, lockName))
		if !strings.Contains(got, h1("main.tf", content)) {
			t.Errorf("%v: did not hash %q", args, content)
		}
		return got
	}
	lockWith("x")
	t.Setenv("TF_DATA_DIR", "env")
	relative := lockWith("env")
	t.Setenv("TF_DATA_DIR", filepath.Join(root, "env"))
	if absolute := lockWith("env"); absolute != relative {
		t.Error("relative and absolute differ")
	}
	relative = lockWith("flag", "-data-dir", "flag")
	if absolute := lockWith("flag", "-data-dir", filepath.Join(root, "flag")); absolute != relative {
		t.Error("relative and absolute differ")
	}
}

func TestUsage(t *testing.T) {
	root := fixture(t)
	for _, args := range [][]string{
		{}, {"frobnicate"}, {"lock", "-x", root}, {"verify", "-accept-changed", root},
		{"lock", root, root}, {"verify", root, "-data-dir", "d"},
	} {
		expect(t, 2, args...)
	}
}

func TestDefaultRoot(t *testing.T) {
	t.Chdir(fixture(t))
	expect(t, 0, "lock")
	expect(t, 0, "verify")
}

func TestExitCodes(t *testing.T) {
	for name, c := range map[string]struct {
		want  int
		files map[string]string
	}{
		"stray entry": {1, map[string]string{mods + "stray": ""}},
		"symlink":     {1, map[string]string{mods + "a/l": "-> main.tf"}},
		"unparseable": {1, map[string]string{mods + "modules.json": "{"}},
		"bad lock":    {2, map[string]string{lockName: "{"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t)
			expect(t, 0, "lock", root)
			writeTree(t, root, c.files)
			expect(t, c.want, "verify", root)
			expect(t, c.want, "lock", root)
		})
	}
	t.Run("no manifest beside packages", func(t *testing.T) {
		root := fixture(t)
		expect(t, 0, "lock", root)
		check(t, os.Remove(filepath.Join(root, mods, "modules.json")))
		expect(t, 1, "verify", root)
		expect(t, 1, "lock", root)
	})
	t.Run("unreadable file", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("cannot make a file unreadable")
		}
		root := fixture(t)
		check(t, os.Chmod(filepath.Join(root, mods, "a/main.tf"), 0))
		expect(t, 2, "lock", root)
	})
}

func TestRemovesDotFiles(t *testing.T) {
	for _, command := range []string{"lock", "verify"} {
		root := fixture(t)
		expect(t, 0, "lock", root)
		writeTree(t, root, map[string]string{
			".git/config":          "c", // the user's own repository
			mods + "a/.git/config": "c",
			mods + "a/.env":        "x",
		})
		expect(t, 0, command, root)
		for path, want := range map[string]bool{".git/config": true, mods + "a/.git": false, mods + "a/.env": false} {
			if _, err := os.Lstat(filepath.Join(root, path)); (err == nil) != want {
				t.Errorf("%s: %s exists: %v, want %v", command, path, err == nil, want)
			}
		}
	}
}
