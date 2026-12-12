package main

import (
	"cmp"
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

// hashTree hashes the files under root, keeping those with a dot-prefixed path
// component apart and skipping anything in or named .git. It rejects symlinks,
// except for root itself: nothing else is read the way it was hashed.
func hashTree(root string) (hashes, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return hashes{}, err
	}
	var paths, visible, hidden []string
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

		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: symlinks and special files are not supported", path)
		}
		if strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			hidden = append(hidden, name)
		} else {
			visible = append(visible, name)
		}
		return nil
	})
	if err != nil {
		return hashes{}, err
	}
	if err := checkCase(paths); err != nil {
		return hashes{}, fmt.Errorf("%s: %w", root, err)
	}

	open := func(name string) (io.ReadCloser, error) {
		return os.Open(filepath.Join(root, name))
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
// inside a package, never leads to deleting outside the package.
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
