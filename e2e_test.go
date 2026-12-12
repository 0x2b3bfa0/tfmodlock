//go:build integration

// End-to-end tests with real terraform and tofu, see testdata. (Need the network.)
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){"tfmodlock": main})
}

// Every script runs once per tool, as $TOOL, with the $OTHER one at hand.
func TestScript(t *testing.T) {
	for _, tools := range [][2]string{{"terraform", "tofu"}, {"tofu", "terraform"}} {
		t.Run(tools[0], func(t *testing.T) {
			testscript.Run(t, testscript.Params{
				Dir: "testdata",
				Setup: func(e *testscript.Env) error {
					e.Setenv("TOOL", tools[0])
					e.Setenv("OTHER", tools[1])
					e.Setenv("CHECKPOINT_DISABLE", "1")
					e.Setenv("GIT_CONFIG_NOSYSTEM", "1")
					// Git for Windows rewrites line endings and symlinks
					// unless told not to, also in the clones init makes.
					e.Setenv("GIT_CONFIG_COUNT", "2")
					e.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
					e.Setenv("GIT_CONFIG_VALUE_0", "false")
					e.Setenv("GIT_CONFIG_KEY_1", "core.symlinks")
					e.Setenv("GIT_CONFIG_VALUE_1", "true")
					// $WORK as the path of a file:// URL, on every system.
					e.Setenv("SRC", "/"+strings.TrimPrefix(filepath.ToSlash(e.WorkDir), "/"))
					for _, who := range []string{"AUTHOR", "COMMITTER"} {
						e.Setenv("GIT_"+who+"_NAME", "test")
						e.Setenv("GIT_"+who+"_EMAIL", "test@example.com")
					}
					return nil
				},
				Cmds: map[string]func(*testscript.TestScript, bool, []string){
					"expand": expand,
				},
			})
		})
	}
}

// expand replaces $VARIABLES in files, to give them absolute module sources.
func expand(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) == 0 {
		ts.Fatalf("usage: expand file...")
	}
	for _, name := range args {
		data := os.Expand(ts.ReadFile(name), ts.Getenv)
		ts.Check(os.WriteFile(ts.MkAbs(name), []byte(data), 0o644))
	}
}
