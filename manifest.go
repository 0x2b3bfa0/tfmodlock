package main

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// identity tells packages apart: a source without subdirectory, at a version.
type identity struct{ source, version string }

func (id identity) String() string {
	return strings.TrimSpace(id.source + " " + id.version)
}

// pkg is a downloaded module package and every directory holding a copy of it.
type pkg struct {
	identity
	dirs []string
}

// call is a module call as init records it in modules.json.
type call struct{ Key, Source, Version, Dir string }

var errNoManifest = errors.New("no modules.json: run terraform init or tofu init first")

// stripSubdir removes the "//subdir" of a module source, keeping the query.
func stripSubdir(source string) string {
	base, query, hasQuery := strings.Cut(source, "?")
	scheme, path, ok := strings.Cut(base, "://")
	if ok {
		scheme += "://"
	} else {
		scheme, path = "", base
	}
	path, _, _ = strings.Cut(path, "//")
	if hasQuery {
		path += "?" + query
	}
	return scheme + path
}

func isLocal(source string) bool {
	return strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../")
}

// readManifest returns the calls listed in the modules directory, along with
// everything else found there.
func readManifest(modules string) ([]call, []os.DirEntry, error) {
	entries, err := os.ReadDir(modules)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	data, err := os.ReadFile(filepath.Join(modules, "modules.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist) && len(entries) == 0:
		return nil, nil, errNoManifest
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, fmt.Errorf("%s has packages but no modules.json", modules)
	case err != nil:
		return nil, nil, fmt.Errorf("reading the module manifest: %w", err)
	}
	var manifest struct{ Modules []call }
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, nil, fmt.Errorf("parsing modules.json: %w", err)
	}
	return manifest.Modules, entries, nil
}

// loadPackages reads the manifest that init wrote. Relative directories in it
// are relative to rootDir.
func loadPackages(rootDir, dataDir string) ([]pkg, error) {
	modules, err := filepath.Abs(filepath.Join(dataDir, "modules"))
	if err != nil {
		return nil, err
	}
	calls, entries, err := readManifest(modules)
	if err != nil {
		return nil, err
	}

	remote := map[string]identity{} // remote calls by key
	referenced := map[string]bool{} // package directory names
	for _, c := range calls {
		if c.Source == "" {
			continue // the root module
		}
		dir := c.Dir
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(rootDir, dir)
		}
		if dir, err = filepath.Abs(dir); err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(modules, dir)
		inside := err == nil && filepath.IsLocal(rel) && rel != "."
		name, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if inside {
			// Dot files are deleted, so a module must not be one.
			if strings.Contains(filepath.ToSlash(rel), "/.") {
				return nil, fmt.Errorf("module %s: %s is in a dot directory, which cannot be locked", c.Key, dir)
			}
			referenced[name] = true
		}
		if isLocal(c.Source) {
			continue
		}
		if !inside || name != c.Key {
			return nil, fmt.Errorf("module %s: expected in %s, found in %s", c.Key, filepath.Join(modules, c.Key), dir)
		}
		remote[c.Key] = identity{stripSubdir(c.Source), c.Version}
	}

	for _, entry := range entries {
		if name := entry.Name(); name != "modules.json" && !referenced[name] {
			return nil, fmt.Errorf("%s is not used by any module: run init on a fresh data directory", filepath.Join(modules, name))
		}
	}

	copies := map[identity][]string{}
	for _, name := range slices.Sorted(maps.Keys(referenced)) {
		dir := filepath.Join(modules, name)
		id, ok := remote[name]
		if !ok {
			return nil, fmt.Errorf("%s: no module source recorded for it", dir)
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%s: not a directory", dir)
		}
		copies[id] = append(copies[id], dir)
	}

	var pkgs []pkg
	for id, dirs := range copies {
		pkgs = append(pkgs, pkg{id, dirs})
	}
	slices.SortFunc(pkgs, func(a, b pkg) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.version, b.version))
	})
	return pkgs, nil
}
