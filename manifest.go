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

// identity tells packages apart: a source without its "//subdir", at a
// version. Sources that are not from a registry have no version.
type identity struct{ source, version string }

func (id identity) String() string {
	return strings.TrimSpace(id.source + " " + id.version)
}

// alternate returns the module's address on the other tool's default registry,
// or an identity without source if it is on neither.
func (id identity) alternate() identity {
	const tf, tofu = "registry.terraform.io/", "registry.opentofu.org/"
	if rest, ok := strings.CutPrefix(id.source, tf); ok {
		return identity{tofu + rest, id.version}
	}
	if rest, ok := strings.CutPrefix(id.source, tofu); ok {
		return identity{tf + rest, id.version}
	}
	return identity{version: id.version}
}

// pkg is a downloaded module package and every directory holding a copy of it.
type pkg struct {
	identity
	dirs []string
}

// call is a module call as init records it in modules.json.
type call struct{ Key, Source, Version, Dir string }

// errNoManifest means that init has not run, or found no module calls.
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

// secretParams are the query parameters that go-getter reads credentials from.
var secretParams = []string{"sshkey", "aws_access_key_id", "aws_access_key_secret", "aws_access_token"}

// redact removes credentials from a module source, so that the lock file
// never records them: the user information of a URL, and secretParams.
func redact(source string) string {
	base, query, hasQuery := strings.Cut(source, "?")
	if scheme, rest, ok := strings.Cut(base, "://"); ok {
		authority, path, hasPath := strings.Cut(rest, "/")
		if _, host, ok := strings.CutLast(authority, "@"); ok {
			authority = host
		}
		base = scheme + "://" + authority
		if hasPath {
			base += "/" + path
		}
	}
	if !hasQuery {
		return base
	}
	var kept []string
	for param := range strings.SplitSeq(query, "&") {
		if key, _, _ := strings.Cut(param, "="); !slices.Contains(secretParams, key) {
			kept = append(kept, param)
		}
	}
	if len(kept) == 0 {
		return base
	}
	return base + "?" + strings.Join(kept, "&")
}

// isLocal reports whether source is a path in the calling module's package.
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

// within returns the slash-separated path of dir below modules, if it is there.
func within(modules, dir string) (string, bool) {
	rel, err := filepath.Rel(modules, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// loadPackages reads the manifest that init wrote and returns the packages it
// downloaded, checking that nothing else is in the modules directory. Relative
// directories in the manifest are relative to rootDir.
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
	used := map[string]bool{}       // package directory names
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
		rel, inside := within(modules, dir)
		name, _, _ := strings.Cut(rel, "/")
		if inside {
			// Dot files are deleted, so no module may be in one.
			if strings.Contains(rel, "/.") {
				return nil, fmt.Errorf("module %s: %s is in a dot directory, which cannot be locked", c.Key, dir)
			}
			used[name] = true
		}
		if isLocal(c.Source) {
			continue
		}
		if !inside || name != c.Key {
			return nil, fmt.Errorf("module %s: expected in %s, found in %s", c.Key, filepath.Join(modules, c.Key), dir)
		}
		remote[c.Key] = identity{redact(stripSubdir(c.Source)), c.Version}
	}

	for _, entry := range entries {
		if name := entry.Name(); name != "modules.json" && !used[name] {
			return nil, fmt.Errorf("%s is not used by any module: run init on a fresh data directory", filepath.Join(modules, name))
		}
	}

	copies := map[identity][]string{}
	for _, name := range slices.Sorted(maps.Keys(used)) {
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
		pkgs = append(pkgs, pkg{identity: id, dirs: dirs})
	}
	slices.SortFunc(pkgs, func(a, b pkg) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.version, b.version))
	})
	return pkgs, nil
}
