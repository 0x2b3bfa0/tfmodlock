//go:build unix

package main

import (
	"path/filepath"
	"syscall"
	"testing"
)

// Windows can create neither of these.
func TestUnixErrors(t *testing.T) {
	rejects(t, map[string]map[string]string{
		"newline in a name": {"a\nb": "x"},
		"newline in a link": {"a\nb": "-> a"},
	})

	dir := t.TempDir()
	check(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644))
	if _, err := hashTree(dir); err == nil {
		t.Error("FIFO: no error")
	}
}
