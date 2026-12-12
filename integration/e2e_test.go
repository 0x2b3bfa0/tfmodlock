//go:build integration

package integration

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var binary string

func TestMain(m *testing.M) {
	os.Unsetenv("TF_DATA_DIR")
	dir, err := os.MkdirTemp("", "tfmodlock")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "tfmodlock")
	build := exec.Command("go", "build", "-o", binary, "..")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// tfmodlock runs the binary in dir and checks its exit code.
func tfmodlock(t *testing.T, dir string, want int, args ...string) string {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil && !errors.As(err, new(*exec.ExitError)) {
		t.Fatal(err)
	}
	if code := cmd.ProcessState.ExitCode(); code != want {
		t.Fatalf("tfmodlock %v: exit %d, want %d\n%s", args, code, want, out)
	}
	return string(out)
}

func freshInit(t *testing.T, tool, root string) {
	t.Helper()
	check(t, os.RemoveAll(filepath.Join(root, ".terraform")))
	initRoot(t, tool, root)
}

func moduleCall(name, source string) string {
	return "module \"" + name + "\" {\n  source = \"" + source + "\"\n}\n"
}

func lockBytes(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "tfmodlock.json"))
	check(t, err)
	return string(data)
}

func TestEndToEnd(t *testing.T) {
	for _, tool := range tools {
		t.Run(tool, func(t *testing.T) {
			nested := writeModuleRepo(t, map[string]string{"main.tf": "output \"n\" { value = 1 }\n"}, "v1")
			lib := writeModuleRepo(t, map[string]string{
				"main.tf":       moduleCall("nested", nested+"?ref=v1") + moduleCall("child", "./child"),
				"child/main.tf": "output \"c\" { value = 1 }\n",
				".hidden":       "h\n",
				".dir/file":     "h\n",
				"link":          "-> child",
			}, "v1")
			root := t.TempDir()
			both := moduleCall("a", lib+"?ref=v1") + moduleCall("b", lib+"?ref=v1")
			writeTree(t, root, map[string]string{"main.tf": both})

			initRoot(t, tool, root)
			tfmodlock(t, root, 0, "lock")
			locked := lockBytes(t, root)
			if n := strings.Count(locked, `"visible"`); n != 2 || !strings.Contains(locked, `"hidden"`) {
				t.Fatalf("want two packages and a hidden hash:\n%s", locked)
			}

			// Which copy gets the hidden files varies; the result must not.
			for range 5 {
				freshInit(t, tool, root)
				tfmodlock(t, root, 0, "verify")
				tfmodlock(t, root, 0, "lock")
				if got := lockBytes(t, root); got != locked {
					t.Fatalf("lock changed:\n%s", got)
				}
			}

			// A moved tag, of a module called by another module.
			repo := strings.TrimPrefix(nested, "git::file://")
			writeTree(t, repo, map[string]string{"main.tf": "output \"n\" { value = 2 }\n"})
			git(t, repo, "commit", "-q", "-a", "-m", "change")
			git(t, repo, "tag", "-f", "v1")
			freshInit(t, tool, root)
			if out := tfmodlock(t, root, 1, "verify"); !strings.Contains(out, nested) {
				t.Errorf("moved tag: source not named:\n%s", out)
			}
			tfmodlock(t, root, 1, "lock")
			git(t, repo, "tag", "-f", "v1", "HEAD~1")

			// init keeps a removed call in a reused data directory, so the stale
			// lock only shows on a fresh one.
			freshInit(t, tool, root)
			writeTree(t, root, map[string]string{"main.tf": both + moduleCall("c", nested+"?ref=v1")})
			initRoot(t, tool, root)
			tfmodlock(t, root, 0, "lock", "-accept-changed")
			writeTree(t, root, map[string]string{"main.tf": moduleCall("c", nested+"?ref=v1")})
			initRoot(t, tool, root)
			tfmodlock(t, root, 0, "verify")
			freshInit(t, tool, root)
			if out := tfmodlock(t, root, 1, "verify"); !strings.Contains(out, "fresh data directory") {
				t.Errorf("no hint:\n%s", out)
			}
		})
	}
}

// init records Dirs relative or absolute, following TF_DATA_DIR.
func TestDataDirEndToEnd(t *testing.T) {
	lib := writeModuleRepo(t, map[string]string{"main.tf": "output \"a\" { value = 1 }\n"}, "v1")
	for _, tool := range tools {
		root := t.TempDir()
		writeTree(t, root, map[string]string{"main.tf": moduleCall("a", lib+"?ref=v1")})
		var locks []string
		for _, dir := range []string{"data", filepath.Join(root, "absolute")} {
			t.Setenv("TF_DATA_DIR", dir)
			initRoot(t, tool, root)
			tfmodlock(t, t.TempDir(), 0, "lock", root)
			locks = append(locks, lockBytes(t, root))
			t.Setenv("TF_DATA_DIR", "")
			tfmodlock(t, t.TempDir(), 0, "verify", "-data-dir", dir, root)
		}
		if locks[0] != locks[1] {
			t.Errorf("%s: relative and absolute differ", tool)
		}
	}
}

// One lock serves both tools once each has added its registry address. (Needs
// the network.)
func TestBothRegistries(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"main.tf": "module \"label\" {\n  source  = \"cloudposse/label/null\"\n  version = \"0.25.0\"\n}\n"})

	freshInit(t, "terraform", root)
	tfmodlock(t, root, 0, "lock")
	freshInit(t, "tofu", root)
	tfmodlock(t, root, 1, "verify")
	tfmodlock(t, root, 0, "lock")
	tfmodlock(t, root, 0, "verify")
	freshInit(t, "terraform", root)
	tfmodlock(t, root, 0, "verify")
}
