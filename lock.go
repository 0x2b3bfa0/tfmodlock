package main

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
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

func (e entry) hashes() hashes { return hashes{e.Visible, e.Hidden} }

type lockFile struct {
	Version  int     `json:"version"`
	Packages []entry `json:"packages"`
}

// problems are the reasons for a refusal, one per line.
type problems []string

func (p problems) Error() string { return strings.Join(p, "\n") }

func readLock(path string) (lockFile, error) {
	var f lockFile
	data, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	// Repeated and differently cased member names, which a hand-resolved merge
	// conflict could leave behind, are errors by default, as is trailing data.
	if err := json.Unmarshal(data, &f, json.RejectUnknownMembers(true)); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	if f.Version != 1 {
		return f, fmt.Errorf("%s: unsupported version %d", path, f.Version)
	}
	seen := map[identity]bool{}
	for _, e := range f.Packages {
		if len(e.Sources) == 0 || !strings.HasPrefix(e.Visible, "h1:") ||
			e.Hidden != "" && !strings.HasPrefix(e.Hidden, "h1:") {
			return f, fmt.Errorf("%s: entry %v needs sources and h1: hashes", path, e.Sources)
		}
		for _, source := range e.Sources {
			id := identity{source, e.Version}
			if seen[id] {
				return f, fmt.Errorf("%s: duplicate entry for %s %s", path, source, e.Version)
			}
			seen[id] = true
		}
	}
	return f, nil
}

func writeLock(path string, f lockFile) error {
	for _, e := range f.Packages {
		slices.Sort(e.Sources)
	}
	slices.SortFunc(f.Packages, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.Sources[0], b.Sources[0]), cmp.Compare(a.Version, b.Version))
	})
	data, err := json.Marshal(f, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// find returns the index of the entry locking the first of ids that has one,
// or -1.
func (f lockFile) find(ids ...identity) int {
	for _, id := range ids {
		i := slices.IndexFunc(f.Packages, func(e entry) bool {
			return e.Version == id.version && slices.Contains(e.Sources, id.source)
		})
		if i >= 0 {
			return i
		}
	}
	return -1
}

func installed(obs []observed, id identity) bool {
	return slices.ContainsFunc(obs, func(o observed) bool { return o.identity == id })
}

// verify lists the differences between the lock and what is installed.
func verify(f lockFile, obs []observed) problems {
	var found problems
	report := func(what string, id identity) {
		found = append(found, what+": "+id.String())
	}
	for _, o := range obs {
		switch i := f.find(o.identity); {
		case i < 0:
			report("not in the lock", o.identity)
		case f.Packages[i].Visible != o.visible:
			report("files changed", o.identity)
		case f.Packages[i].Hidden != o.hidden:
			report("hidden files changed", o.identity)
		}
	}
	for _, e := range f.Packages {
		if !slices.ContainsFunc(e.Sources, func(s string) bool { return installed(obs, identity{s, e.Version}) }) {
			// init keeps removed calls in a reused data directory.
			report("locked but not installed (if removed, run init on a fresh data directory, then lock)",
				identity{strings.Join(e.Sources, ", "), e.Version})
		}
	}
	return found
}

// alternate returns the module's address on the other tool's default registry,
// or no source if it is on neither.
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

// update returns the lock for what is installed, and the changes it refuses
// to make unless acceptChanged.
func update(old lockFile, obs []observed, acceptChanged bool) (lockFile, problems) {
	f := lockFile{Version: 1, Packages: []entry{}}
	var refused problems
	for _, o := range obs {
		other := o.alternate()
		sources := []string{o.source}
		if i := old.find(o.identity, other); i >= 0 {
			switch e := old.Packages[i]; {
			case e.hashes() == o.hashes:
				// Keep the other registry's address, unless it is installed
				// too and so speaks for itself.
				if slices.Contains(e.Sources, other.source) && !installed(obs, other) {
					sources = append(sources, other.source)
				}
			case !acceptChanged:
				refused = append(refused, "content differs from the lock: "+o.String())
			}
		}

		// Two installed addresses with the same content share one entry.
		if i := f.find(o.identity, other); i >= 0 && f.Packages[i].hashes() == o.hashes {
			sources = append(sources, f.Packages[i].Sources...)
			f.Packages = slices.Delete(f.Packages, i, i+1)
		}
		slices.Sort(sources)
		f.Packages = append(f.Packages, entry{slices.Compact(sources), o.version, o.visible, o.hidden})
	}
	return f, refused
}
