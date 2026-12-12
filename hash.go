package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/sumdb/dirhash"
)

// hashes are the two hashes of a package; hidden is "" if nothing is hidden.
type hashes struct{ visible, hidden string }

// observed is a package as it is installed.
type observed struct {
	identity
	hashes
}

// Marks a symlink in the list of names; no real file name contains NUL.
const symlink = "\x00symlink"

// hashTree hashes the files and symlinks under root, keeping those with a
// dot-prefixed path component apart and skipping anything in or named .git.
func hashTree(root string) (hashes, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return hashes{}, err
	}
	var paths, visible, hidden []string
	targets := map[string]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		paths = append(paths, name)

		entry := name
		switch {
		case d.IsDir():
			return nil
		case d.Type() == fs.ModeSymlink:
			target, err := checkLink(root, path)
			if err != nil {
				return err
			}
			entry += symlink
			targets[entry] = filepath.ToSlash(target) // same hash on Windows
		case !d.Type().IsRegular():
			return fmt.Errorf("%s: not a file, directory or symlink", path)
		}
		if strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			hidden = append(hidden, entry)
		} else {
			visible = append(visible, entry)
		}
		return nil
	})
	if err != nil {
		return hashes{}, err
	}
	if err := checkCase(paths); err != nil {
		return hashes{}, fmt.Errorf("%s: %w", root, err)
	}

	open := func(entry string) (io.ReadCloser, error) {
		if target, ok := targets[entry]; ok {
			return io.NopCloser(strings.NewReader(target)), nil
		}
		return os.Open(filepath.Join(root, entry))
	}
	var h hashes
	if h.visible, err = dirhash.Hash1(visible, open); err != nil {
		return hashes{}, err
	}
	if len(hidden) > 0 {
		h.hidden, err = dirhash.Hash1(hidden, open)
	}
	return h, err
}

// observe hashes every copy of every package and checks that they agree.
// A copy made by init from another one has no hidden files at all.
func observe(pkgs []pkg) ([]observed, error) {
	var all []observed
	for _, p := range pkgs {
		o := observed{identity: p.identity}
		for _, dir := range p.dirs {
			h, err := hashTree(dir)
			if err != nil {
				return nil, err
			}
			visibleDiffers := o.visible != "" && h.visible != o.visible
			hiddenDiffers := o.hidden != "" && h.hidden != "" && h.hidden != o.hidden
			if visibleDiffers || hiddenDiffers {
				return nil, fmt.Errorf("%s: copies differ: %s", p.source, strings.Join(p.dirs, ", "))
			}
			o.visible, o.hidden = h.visible, cmp.Or(o.hidden, h.hidden)
		}
		all = append(all, o)
	}
	return all, nil
}

// checkLink returns the target of a symlink, which must stay inside root.
func checkLink(root, path string) (string, error) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		// Dangling: all we can check is where the target points.
		resolved, err = target, nil
		if !filepath.IsAbs(target) {
			resolved = filepath.Join(filepath.Dir(path), target)
		}
	}
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s: symlink points outside the package: %s", path, target)
	}
	return target, nil
}

// checkCase rejects paths that a case-insensitive volume cannot tell apart.
func checkCase(paths []string) error {
	seen := map[string]string{}
	for _, path := range paths {
		lower := strings.ToLower(path)
		if other, ok := seen[lower]; ok {
			return fmt.Errorf("%q and %q differ only in case", other, path)
		}
		seen[lower] = path
	}
	return nil
}

// removeGit deletes everything named .git in the packages. WalkDir follows no
// symlinks, so a package installed as a link to a local directory, or a link
// inside a package, never leads to deleting outside the data directory.
func removeGit(pkgs []pkg) error {
	for _, p := range pkgs {
		for _, dir := range p.dirs {
			err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.Name() != ".git" || path == dir {
					return err
				}
				if err := os.RemoveAll(path); err != nil {
					return err
				}
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}
