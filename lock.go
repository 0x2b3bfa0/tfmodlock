package main

import (
	"cmp"
	"os"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsimple"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// lockName is the name of the lock file in each root module.
const lockName = ".tfmodlock.hcl"

const lockHeader = `# This file is maintained automatically by "tfmodlock lock".
# Manual edits may be lost in future updates.
`

// entry locks a package at one of its addresses.
type entry struct {
	Source  string   `hcl:"source,label"`
	Version string   `hcl:"version,optional"`
	Hashes  []string `hcl:"hashes"`
}

func (e entry) identity() identity { return identity{e.Source, e.Version} }

// lockFile is the content of a lock file.
type lockFile struct {
	Modules []entry `hcl:"module,block"`
}

// problems are the reasons for a refusal, one per line.
type problems []string

func (p problems) Error() string { return strings.Join(p, "\n") }

// readLock reads a lock file.
func readLock(path string) (lockFile, error) {
	var f lockFile
	data, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	return f, hclsimple.Decode(path, data, nil, &f)
}

// writeLock writes a lock file, in the order of its entries.
func writeLock(path string, f lockFile) error {
	file := hclwrite.NewEmptyFile()
	for _, e := range f.Modules {
		file.Body().AppendNewline()
		block := file.Body().AppendNewBlock("module", []string{e.Source}).Body()
		if e.Version != "" {
			block.SetAttributeValue("version", cty.StringVal(e.Version))
		}
		var hashes []cty.Value
		for _, hash := range e.Hashes {
			hashes = append(hashes, cty.StringVal(hash))
		}
		block.SetAttributeValue("hashes", cty.ListVal(hashes))
	}
	return os.WriteFile(path, append([]byte(lockHeader), file.Bytes()...), 0o644)
}

// find returns the index of the entry for id, or -1.
func (f lockFile) find(id identity) int {
	return slices.IndexFunc(f.Modules, func(e entry) bool { return e.identity() == id })
}

// installed reports whether the package id is among those observed.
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
		case !slices.Contains(f.Modules[i].Hashes, o.hash):
			report("files changed", o.identity)
		}
	}
	for _, e := range f.Modules {
		// The other tool's registry address of what is installed is fine.
		if id := e.identity(); !installed(obs, id) && !installed(obs, id.alternate()) {
			// init keeps removed calls in a reused data directory.
			report("locked but not installed (if removed, run init on a fresh data directory, then lock)", id)
		}
	}
	return found
}

// update returns the lock for what is installed, and the changes it refuses
// to make unless acceptChanged.
func update(old lockFile, obs []observed, acceptChanged bool) (lockFile, problems) {
	var f lockFile
	var refused problems
	for _, o := range obs {
		other := o.alternate()
		i := old.find(o.identity)
		if i < 0 {
			i = old.find(other)
		}
		if i >= 0 && !slices.Contains(old.Modules[i].Hashes, o.hash) && !acceptChanged {
			refused = append(refused, "content differs from the lock: "+o.String())
		}
		f.Modules = append(f.Modules, entry{o.source, o.version, []string{o.hash}})
		// Keep the other registry's address while its content is the same,
		// unless it is installed too and so speaks for itself.
		if j := old.find(other); j >= 0 && slices.Contains(old.Modules[j].Hashes, o.hash) && !installed(obs, other) {
			f.Modules = append(f.Modules, entry{other.source, other.version, []string{o.hash}})
		}
	}
	slices.SortFunc(f.Modules, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Version, b.Version))
	})
	return f, refused
}
