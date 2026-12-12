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
  tfmodlock lock   [-data-dir DIR] [-accept-changed] [ROOT]
  tfmodlock verify [-data-dir DIR] [ROOT]`

const (
	exitOK     = iota
	exitFailed // verification failed
	exitError  // usage or runtime error
)

// options is a parsed command line.
type options struct {
	command, root, dataDir string
	acceptChanged          bool
}

// badLock is a lock file that exists but cannot be used.
type badLock struct{ error }

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run runs a command line and returns the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	opts, ok := parse(args, stderr)
	if !ok {
		return exitError
	}
	summary, err := execute(opts)
	if err != nil {
		// One line per problem, each with the prefix.
		fmt.Fprintln(stderr, "tfmodlock:", strings.ReplaceAll(err.Error(), "\n", "\ntfmodlock: "))
		return exitCode(err)
	}
	fmt.Fprintln(stdout, "tfmodlock:", summary)
	return exitOK
}

// parse reads the command line, explaining on stderr what is wrong with it.
func parse(args []string, stderr io.Writer) (options, bool) {
	var o options
	if len(args) == 0 || args[0] != "lock" && args[0] != "verify" {
		fmt.Fprintln(stderr, usage)
		return o, false
	}
	o.command = args[0]
	flags := flag.NewFlagSet(o.command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, usage) }
	flags.StringVar(&o.dataDir, "data-dir", "", "")
	if o.command == "lock" {
		flags.BoolVar(&o.acceptChanged, "accept-changed", false, "")
	}
	if flags.Parse(args[1:]) != nil {
		return o, false
	}
	if flags.NArg() > 1 {
		fmt.Fprintln(stderr, usage)
		return o, false
	}
	o.root = cmp.Or(flags.Arg(0), ".")
	o.dataDir = cmp.Or(o.dataDir, os.Getenv("TF_DATA_DIR"), ".terraform")
	if !filepath.IsAbs(o.dataDir) {
		o.dataDir = filepath.Join(o.root, o.dataDir)
	}
	return o, true
}

// execute runs a command and returns what to report on success.
func execute(o options) (string, error) {
	lockPath := filepath.Join(o.root, "tfmodlock.json")
	old, err := readLock(lockPath)
	switch {
	case errors.Is(err, fs.ErrNotExist) && o.command == "lock":
		// The first lock starts from an empty one.
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("no %s: run tfmodlock lock first", lockPath)
	case err != nil:
		return "", badLock{err}
	}

	pkgs, err := loadPackages(o.root, o.dataDir)
	// Without a manifest nothing is installed, which is only fine if nothing
	// is locked either.
	switch {
	case errors.Is(err, errNoManifest) && len(old.Packages) > 0:
		// A configuration without module calls has no manifest either.
		return "", problems{err.Error(), "if no module is called any more, delete " + lockPath}
	case err != nil && !errors.Is(err, errNoManifest):
		return "", err
	}
	obs, err := observe(pkgs)
	if err != nil {
		return "", err
	}

	if o.command == "verify" {
		if found := verify(old, obs); found != nil {
			return "", found
		}
		return fmt.Sprintf("%d packages verified", len(obs)), nil
	}
	f, refused := update(old, obs, o.acceptChanged)
	if refused != nil {
		return "", append(refused, "lock not written; if the change is expected, use -accept-changed")
	}
	if err := writeLock(lockPath, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d packages locked in %s", len(f.Packages), lockPath), nil
}

// exitCode tells a failed verification apart from a failure to verify: the
// file system or the lock file being broken is the latter, everything wrong
// with what init left behind is the former.
func exitCode(err error) int {
	if _, ok := errors.AsType[badLock](err); ok {
		return exitError
	}
	if _, ok := errors.AsType[*fs.PathError](err); ok {
		return exitError
	}
	return exitFailed
}
