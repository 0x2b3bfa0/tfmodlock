package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/sumdb/dirhash"
)

// observed is a package as it is installed.
type observed struct {
	identity
	hash string
}

// observe cleans and hashes every copy of every package and checks that they
// agree.
func observe(pkgs []pkg) ([]observed, error) {
	var all []observed
	for _, p := range pkgs {
		o := observed{identity: p.identity}
		for _, dir := range p.dirs {
			hash, err := hashPackage(dir)
			if err != nil {
				return nil, err
			}
			if o.hash != "" && hash != o.hash {
				return nil, fmt.Errorf("%s: copies differ: %s", p.source, strings.Join(p.dirs, ", "))
			}
			o.hash = hash
		}
		all = append(all, o)
	}
	return all, nil
}

// hashPackage deletes the dot files in a package and returns the go.sum hash
// of everything that is left.
func hashPackage(dir string) (string, error) {
	if err := clean(dir); err != nil {
		return "", err
	}
	return dirhash.HashDir(dir, "", dirhash.Hash1)
}

// clean deletes everything with a dot-prefixed name in a package: init leaves
// such files out of some copies, and .git differs between downloads. It rejects
// whatever would not be read the way it is hashed.
//
// WalkDir follows no symlinks, not even root, so this never deletes outside
// the package.
func clean(root string) error {
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case path == root:
			if !d.IsDir() {
				return fmt.Errorf("%s: not a directory; a local source that init links to cannot be locked", path)
			}
		case strings.HasPrefix(d.Name(), "."):
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			if d.IsDir() {
				return fs.SkipDir
			}
		case !d.IsDir() && !d.Type().IsRegular():
			return fmt.Errorf("%s: symlinks and special files are not supported", path)
		default:
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return checkCase(paths)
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
