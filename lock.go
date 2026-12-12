package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"slices"
	"strings"
)

type entry struct {
	Sources []string `json:"sources"`
	Version string   `json:"version,omitempty"`
	Visible string   `json:"visible"`
	Hidden  string   `json:"hidden,omitempty"`
}

type lockFile struct {
	Version  int     `json:"version"`
	Packages []entry `json:"packages"`
}

// observed is a package as it is installed.
type observed struct{ source, version, visible, hidden string }

func readLock(path string) (lockFile, error) {
	var f lockFile
	data, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	// json/v2, unlike v1, rejects repeated and differently cased member names,
	// which a hand-resolved merge conflict could leave behind, and trailing data.
	if err := jsonv2.Unmarshal(data, &f, jsonv2.RejectUnknownMembers(true)); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	if f.Version != 1 {
		return f, fmt.Errorf("%s: unsupported version %d", path, f.Version)
	}
	seen := map[[2]string]bool{}
	for _, e := range f.Packages {
		if len(e.Sources) == 0 || !strings.HasPrefix(e.Visible, "h1:") ||
			e.Hidden != "" && !strings.HasPrefix(e.Hidden, "h1:") {
			return f, fmt.Errorf("%s: entry %v needs sources and h1: hashes", path, e.Sources)
		}
		for _, source := range e.Sources {
			key := [2]string{source, e.Version}
			if seen[key] {
				return f, fmt.Errorf("%s: duplicate entry for %s %s", path, source, e.Version)
			}
			seen[key] = true
		}
	}
	return f, nil
}

func writeLock(path string, f lockFile) error {
	f.Packages = append([]entry{}, f.Packages...) // never "null"
	for _, e := range f.Packages {
		slices.Sort(e.Sources)
	}
	slices.SortFunc(f.Packages, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.Sources[0], b.Sources[0]), cmp.Compare(a.Version, b.Version))
	})
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	enc.SetEscapeHTML(false) // keep "&" in sources readable
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return err
	}
	return os.WriteFile(path, data.Bytes(), 0o644)
}

// observe hashes every copy of every package and checks that they agree.
// A copy made by init from another one has no hidden files at all.
func observe(pkgs []pkg) ([]observed, error) {
	var all []observed
	for _, p := range pkgs {
		o := observed{source: p.source, version: p.version}
		for _, dir := range p.dirs {
			r, err := hashTree(dir)
			if err != nil {
				return nil, err
			}
			if o.visible != "" && r.visible != o.visible || o.hidden != "" && r.hidden != "" && r.hidden != o.hidden {
				return nil, fmt.Errorf("%s: copies differ: %s", p.source, strings.Join(p.dirs, ", "))
			}
			o.visible, o.hidden = r.visible, cmp.Or(o.hidden, r.hidden)
		}
		all = append(all, o)
	}
	return all, nil
}

// find returns the index of the entry locking source at version, or -1.
func find(entries []entry, source, version string) int {
	return slices.IndexFunc(entries, func(e entry) bool {
		return e.Version == version && slices.Contains(e.Sources, source)
	})
}

func installed(obs []observed, source, version string) bool {
	return slices.ContainsFunc(obs, func(o observed) bool { return o.source == source && o.version == version })
}

// verify lists the differences between the lock and what is installed.
func verify(f lockFile, obs []observed) []string {
	var problems []string
	report := func(what, source, version string) {
		problems = append(problems, strings.TrimSpace(what+": "+source+" "+version))
	}
	for _, o := range obs {
		switch i := find(f.Packages, o.source, o.version); {
		case i < 0:
			report("not in the lock", o.source, o.version)
		case f.Packages[i].Visible != o.visible:
			report("files changed", o.source, o.version)
		case f.Packages[i].Hidden != o.hidden:
			report("hidden files changed", o.source, o.version)
		}
	}
	for _, e := range f.Packages {
		if !slices.ContainsFunc(e.Sources, func(s string) bool { return installed(obs, s, e.Version) }) {
			// init keeps removed calls in a reused data directory.
			report("locked but not installed (if removed, run init on a fresh data directory, then lock)",
				strings.Join(e.Sources, ", "), e.Version)
		}
	}
	return problems
}

// alternate returns the address of a module on the other tool's default
// registry, or "" if source is on neither.
func alternate(source string) string {
	const tf, tofu = "registry.terraform.io/", "registry.opentofu.org/"
	if rest, ok := strings.CutPrefix(source, tf); ok {
		return tofu + rest
	}
	if rest, ok := strings.CutPrefix(source, tofu); ok {
		return tf + rest
	}
	return ""
}

// update returns the lock for what is installed, and the changes it refuses
// to make unless acceptChanged.
func update(old lockFile, obs []observed, acceptChanged bool) (lockFile, []string) {
	f := lockFile{Version: 1, Packages: []entry{}}
	var problems []string
	for _, o := range obs {
		sources := []string{o.source}
		i := find(old.Packages, o.source, o.version)
		if i < 0 {
			i = find(old.Packages, alternate(o.source), o.version)
		}
		if i >= 0 {
			switch e := old.Packages[i]; {
			case e.Visible == o.visible && e.Hidden == o.hidden:
				// Keep the other registry's address, unless it is installed
				// too and so speaks for itself.
				a := alternate(o.source)
				if slices.Contains(e.Sources, a) && !installed(obs, a, o.version) {
					sources = append(sources, a)
				}
			case !acceptChanged:
				problems = append(problems, fmt.Sprintf("content differs from the lock: %s %s", o.source, o.version))
			}
		}

		// Two installed addresses with the same content share one entry.
		j := find(f.Packages, o.source, o.version)
		if j < 0 {
			j = find(f.Packages, alternate(o.source), o.version)
		}
		if j >= 0 && f.Packages[j].Visible == o.visible && f.Packages[j].Hidden == o.hidden {
			all := append(f.Packages[j].Sources, sources...)
			slices.Sort(all)
			f.Packages[j].Sources = slices.Compact(all)
		} else {
			slices.Sort(sources)
			f.Packages = append(f.Packages, entry{sources, o.version, o.visible, o.hidden})
		}
	}
	return f, problems
}
