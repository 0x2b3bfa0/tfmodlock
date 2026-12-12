package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// pkg is a downloaded module package and every directory holding a copy of it.
type pkg struct {
	source, version string
	dirs            []string
}

var errNoManifest = errors.New("no modules.json: run terraform init or tofu init first")

// stripSubdir removes the "//subdir" of a module source, keeping the query.
func stripSubdir(source string) string {
	source, query, hasQuery := strings.Cut(source, "?")
	scheme, path, ok := strings.Cut(source, "://")
	if !ok {
		scheme, path = "", source
	}
	path, _, _ = strings.Cut(path, "//")
	if ok {
		path = scheme + "://" + path
	}
	if hasQuery {
		path += "?" + query
	}
	return path
}

func isLocal(source string) bool {
	return strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../")
}

// loadPackages reads the manifest that init wrote. Relative directories in it
// are relative to rootDir.
func loadPackages(rootDir, dataDir string) ([]pkg, error) {
	modules, err := filepath.Abs(filepath.Join(dataDir, "modules"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(modules)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(modules, "modules.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist) && len(entries) == 0:
		return nil, errNoManifest
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%s has packages but no modules.json", modules)
	case err != nil:
		return nil, fmt.Errorf("reading the module manifest: %w", err)
	}
	var manifest struct {
		Modules []struct{ Key, Source, Version, Dir string }
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parsing modules.json: %w", err)
	}

	type identity struct{ source, version string }
	records := map[string]identity{} // remote calls by key
	referenced := map[string]bool{}  // package directory names
	for _, m := range manifest.Modules {
		if m.Source == "" {
			continue // the root module
		}
		dir := m.Dir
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
			referenced[name] = true
		}
		if !isLocal(m.Source) {
			if !inside || name != m.Key {
				return nil, fmt.Errorf("module %s: expected in %s, found in %s", m.Key, filepath.Join(modules, m.Key), dir)
			}
			records[m.Key] = identity{stripSubdir(m.Source), m.Version}
		}
	}

	for _, entry := range entries {
		if name := entry.Name(); name != "modules.json" && !referenced[name] {
			return nil, fmt.Errorf("%s is not used by any module: run init on a fresh data directory", filepath.Join(modules, name))
		}
	}

	dirs := map[identity][]string{}
	for _, name := range slices.Sorted(maps.Keys(referenced)) {
		dir := filepath.Join(modules, name)
		id, ok := records[name]
		if !ok {
			return nil, fmt.Errorf("%s: no module source recorded for it", dir)
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%s: not a directory", dir)
		}
		dirs[id] = append(dirs[id], dir)
	}

	var pkgs []pkg
	for id, d := range dirs {
		pkgs = append(pkgs, pkg{id.source, id.version, d})
	}
	slices.SortFunc(pkgs, func(a, b pkg) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.version, b.version))
	})
	return pkgs, nil
}
