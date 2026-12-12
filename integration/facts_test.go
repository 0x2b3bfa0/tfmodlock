//go:build integration

// Checks against real terraform and tofu of what tfmodlock assumes about "init".
package integration

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var tools = []string{"terraform", "tofu"}

// writeTree writes files under dir. Content "-> target" makes a symlink.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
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

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func command(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CHECKPOINT_DISABLE=1", "TF_DATA_DIR=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// git runs git ignoring the user's commit settings, such as signing.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	command(t, dir, "git", append([]string{
		"-c", "user.name=test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", "-c", "core.hooksPath=/dev/null",
	}, args...)...)
}

// writeModuleRepo makes a local git repository with one tagged commit.
func writeModuleRepo(t *testing.T, files map[string]string, tag string) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "module")
	git(t, dir, "tag", tag)
	return "git::file://" + dir
}

func initRoot(t *testing.T, tool, dir string) {
	t.Helper()
	command(t, dir, tool, "init", "-input=false", "-no-color")
}

type call struct{ Key, Source, Version, Dir string }

func calls(t *testing.T, root string) map[string]call {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".terraform/modules/modules.json"))
	check(t, err)
	var manifest struct{ Modules []call }
	check(t, json.Unmarshal(data, &manifest))
	byKey := map[string]call{}
	for _, c := range manifest.Modules {
		byKey[c.Key] = c
	}
	return byKey
}

// entries splits a package into dot-prefixed paths and the rest. Each value
// is the file content, or "-> target" for a symlink.
func entries(t *testing.T, root string) (dot, rest map[string]string) {
	t.Helper()
	dot, rest = map[string]string{}, map[string]string{}
	check(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		var content string
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			content = "-> " + target
		} else {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			content = string(data)
		}
		if strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			dot[name] = content
		} else {
			rest[name] = content
		}
		return nil
	}))
	return dot, rest
}

func TestInstallFacts(t *testing.T) {
	url := writeModuleRepo(t, map[string]string{
		"main.tf":        "module \"child\" {\n  source = \"./child\"\n}\n",
		"child/main.tf":  "output \"a\" { value = 1 }\n",
		".hidden":        "h\n",
		".dir/file":      "h\n",
		"child/.hidden2": "h\n",
		"linkdir":        "-> child",
	}, "v1")

	for _, tool := range tools {
		t.Run(tool, func(t *testing.T) {
			root := t.TempDir()
			source := url + "?ref=v1"
			writeTree(t, root, map[string]string{"main.tf": "module \"a\" {\n  source = \"" + source + "\"\n}\n" +
				"module \"b\" {\n  source = \"" + source + "\"\n}\n"})
			initRoot(t, tool, root)

			byKey := calls(t, root)
			for _, key := range []string{"a", "a.child", "b", "b.child"} {
				dir := byKey[key].Dir
				want := ".terraform/modules/" + key
				// A nested local call lives inside its parent's directory.
				if parent, child, ok := strings.Cut(key, "."); ok {
					want = byKey[parent].Dir + "/" + child
				}
				if dir != want && !strings.HasPrefix(dir, want+"/") {
					t.Errorf("%s: Dir = %q, want %q or below", key, dir, want)
				}
				t.Logf("%s: %+v", key, byKey[key])
			}

			dotA, restA := entries(t, filepath.Join(root, byKey["a"].Dir))
			dotB, restB := entries(t, filepath.Join(root, byKey["b"].Dir))
			if (len(dotA) == 0) == (len(dotB) == 0) {
				t.Fatalf("want exactly one copy with dot entries, got %d and %d", len(dotA), len(dotB))
			}
			full := dotA
			if len(full) == 0 {
				full = dotB
			}
			for _, name := range []string{".hidden", ".dir/file", "child/.hidden2", ".git/HEAD"} {
				if _, ok := full[name]; !ok {
					t.Errorf("full copy lacks %s", name)
				}
			}
			if !reflect.DeepEqual(restA, restB) {
				t.Errorf("non-dot entries differ:\n%v\n%v", restA, restB)
			}
			if restA["linkdir"] != "-> child" {
				t.Errorf("linkdir = %q, want the same symlink", restA["linkdir"])
			}
		})
	}
}

func TestRegistryHosts(t *testing.T) {
	var copies []map[string]string
	for _, tool := range tools {
		root := t.TempDir()
		writeTree(t, root, map[string]string{"main.tf": "module \"label\" {\n  source  = \"cloudposse/label/null\"\n  version = \"0.25.0\"\n}\n"})
		initRoot(t, tool, root)

		got := calls(t, root)["label"]
		host := map[string]string{"terraform": "registry.terraform.io", "tofu": "registry.opentofu.org"}[tool]
		if want := host + "/cloudposse/label/null"; got.Source != want || got.Version != "0.25.0" {
			t.Errorf("%s recorded %q %q, want %q 0.25.0", tool, got.Source, got.Version, want)
		}
		_, rest := entries(t, filepath.Join(root, got.Dir))
		copies = append(copies, rest)
	}
	if !reflect.DeepEqual(copies[0], copies[1]) {
		t.Error("non-dot files differ between terraform and tofu")
	}
}
