// Command tfmodlock locks the content of downloaded Terraform and OpenTofu
// modules and fails on any difference.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const usage = `usage:
  tfmodlock lock   [-data-dir DIR] [-keep-git] [-accept-changed] [ROOT]
  tfmodlock verify [-data-dir DIR] [-keep-git] [ROOT]`

const (
	exitOK     = iota
	exitFailed // verification failed
	exitError  // usage or runtime error
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "lock" && args[0] != "verify" {
		fmt.Fprintln(stderr, usage)
		return exitError
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, usage) }
	dataDir := flags.String("data-dir", "", "")
	keepGit := flags.Bool("keep-git", false, "")
	var acceptChanged bool
	if command == "lock" {
		flags.BoolVar(&acceptChanged, "accept-changed", false, "")
	}
	if flags.Parse(args[1:]) != nil {
		return exitError
	}
	if flags.NArg() > 1 {
		fmt.Fprintln(stderr, usage)
		return exitError
	}
	root := cmp.Or(flags.Arg(0), ".")
	data := cmp.Or(*dataDir, os.Getenv("TF_DATA_DIR"), ".terraform")
	if !filepath.IsAbs(data) {
		data = filepath.Join(root, data)
	}
	lockPath := filepath.Join(root, "tfmodlock.json")

	// fail reports an error: the file system failing is not a failed
	// verification, everything wrong with what init left behind is.
	fail := func(err error) int {
		fmt.Fprintln(stderr, "tfmodlock:", err)
		if errors.As(err, new(*fs.PathError)) {
			return exitError
		}
		return exitFailed
	}
	refuse := func(problems []string, hint string) int {
		fmt.Fprintln(stderr, "tfmodlock: "+strings.Join(problems, "\ntfmodlock: ")+hint)
		return exitFailed
	}

	old, err := readLock(lockPath)
	switch {
	case errors.Is(err, fs.ErrNotExist) && command == "lock":
	case errors.Is(err, fs.ErrNotExist):
		return refuse([]string{"no " + lockPath + ": run tfmodlock lock first"}, "")
	case err != nil:
		fmt.Fprintln(stderr, "tfmodlock:", err)
		return exitError
	}

	pkgs, err := loadPackages(root, data)
	// Without a manifest nothing is installed, which is only fine if nothing
	// is locked either.
	if errors.Is(err, errNoManifest) {
		if len(old.Packages) > 0 {
			// A configuration without module calls has no manifest either.
			return refuse([]string{err.Error()}, "\ntfmodlock: if no module is called any more, delete "+lockPath)
		}
	} else if err != nil {
		return fail(err)
	}
	// .git cannot be hashed, as it differs between downloads, and so module
	// code must not get to read it.
	if !*keepGit {
		if err := removeGit(pkgs); err != nil {
			return fail(err)
		}
	}
	obs, err := observe(pkgs)
	if err != nil {
		return fail(err)
	}

	if command == "verify" {
		if problems := verify(old, obs); problems != nil {
			return refuse(problems, "")
		}
		fmt.Fprintf(stdout, "tfmodlock: %d packages verified\n", len(obs))
		return exitOK
	}
	f, problems := update(old, obs, acceptChanged)
	if problems != nil {
		return refuse(problems, "\ntfmodlock: lock not written; if the change is expected, use -accept-changed")
	}
	if err := writeLock(lockPath, f); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "tfmodlock: %d packages locked in %s\n", len(f.Packages), lockPath)
	return exitOK
}
