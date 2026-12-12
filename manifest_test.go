package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestStripSubdir(t *testing.T) {
	for source, want := range map[string]string{
		"git::https://h/r.git//sub?ref=v1":       "git::https://h/r.git?ref=v1",
		"git::https://h/r.git?ref=a//b":          "git::https://h/r.git?ref=a//b",
		"git::file:///p/r//sub/dir":              "git::file:///p/r",
		"registry.terraform.io/a/b/c//modules/x": "registry.terraform.io/a/b/c",
		"https://h/a.zip":                        "https://h/a.zip",
	} {
		if got := stripSubdir(source); got != want {
			t.Errorf("stripSubdir(%q) = %q, want %q", source, got, want)
		}
	}
}

// rec is a module call as recorded in modules.json.
type rec struct{ Key, Source, Version, Dir string }

// writeRoot makes a root with the given manifest records and extra files.
// Relative Dirs are relative to the root, as init writes them.
func writeRoot(t *testing.T, records []rec, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	data, err := json.Marshal(map[string]any{"Modules": append([]rec{{Dir: "."}}, records...)})
	check(t, err)
	all := map[string]string{".terraform/modules/modules.json": string(data)}
	for name, content := range files {
		all[name] = content
	}
	writeTree(t, root, all)
	return root
}

func load(root string) ([]pkg, error) {
	return loadPackages(root, filepath.Join(root, ".terraform"))
}

const mods = ".terraform/modules/"

func TestGroupsCalls(t *testing.T) {
	root := writeRoot(t, []rec{
		{"b", "r.io/a/b/c//sub", "1.0.0", mods + "b/sub"},
		{"a", "r.io/a/b/c", "1.0.0", mods + "a"},
		{"c", "r.io/a/b/c", "2.0.0", mods + "c"},
	}, map[string]string{mods + "a/f": "", mods + "b/sub/f": "", mods + "c/f": ""})
	got, err := load(root)
	check(t, err)
	want := []pkg{
		{"r.io/a/b/c", "1.0.0", []string{filepath.Join(root, mods, "a"), filepath.Join(root, mods, "b")}},
		{"r.io/a/b/c", "2.0.0", []string{filepath.Join(root, mods, "c")}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNestedAndLocal(t *testing.T) {
	root := writeRoot(t, []rec{
		{"a", "git::x", "", mods + "a"},
		{"a.child", "./child", "", mods + "a/child"},
		{"local", "./local", "", "local"},
		{"shared", "../shared", "", "../shared"},
		{"local.remote", "git::y", "", mods + "local.remote"},
	}, map[string]string{mods + "a/child/f": "", mods + "local.remote/f": "", "local/f": ""})
	got, err := load(root)
	check(t, err)
	if len(got) != 2 || got[0].source != "git::x" || got[1].source != "git::y" || len(got[0].dirs) != 1 {
		t.Errorf("got %v", got)
	}
}

func TestRejects(t *testing.T) {
	a := rec{"a", "git::x", "", mods + "a"}
	files := map[string]string{mods + "a/f": ""}
	with := func(name, content string) map[string]string {
		return map[string]string{mods + "a/f": "", name: content}
	}
	for name, root := range map[string]string{
		"stray file":           writeRoot(t, []rec{a}, with(mods+"stray", "")),
		"unreferenced dir":     writeRoot(t, []rec{a}, with(mods+"old/f", "")),
		"remote outside":       writeRoot(t, []rec{a, {"b", "git::y", "", "elsewhere"}}, with("elsewhere/f", "")),
		"no record for dir":    writeRoot(t, []rec{{"a.child", "./child", "", mods + "a/child"}}, map[string]string{mods + "a/child/f": ""}),
		"local record for dir": writeRoot(t, []rec{{"a", "./x", "", mods + "a"}}, files),
		"another key's dir":    writeRoot(t, []rec{a, {"b", "git::y", "", mods + "a"}}, files),
		"missing dir":          writeRoot(t, []rec{a}, nil),
		"file as dir":          writeRoot(t, []rec{a}, map[string]string{mods + "a": ""}),
		"invalid JSON":         writeRoot(t, nil, map[string]string{mods + "modules.json": "{"}),
	} {
		if got, err := load(root); err == nil || errors.Is(err, errNoManifest) {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}

func TestNoManifest(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no data dir": nil,
		"no modules":  {".terraform/providers/f": ""},
	} {
		root := t.TempDir()
		writeTree(t, root, files)
		if _, err := load(root); !errors.Is(err, errNoManifest) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	root := t.TempDir()
	writeTree(t, root, map[string]string{mods + "a/f": ""})
	if _, err := load(root); err == nil || errors.Is(err, errNoManifest) {
		t.Errorf("packages without a manifest: got %v", err)
	}
}
