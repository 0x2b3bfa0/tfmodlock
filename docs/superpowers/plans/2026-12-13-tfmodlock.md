# tfmodlock Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go CLI that locks the content of every downloaded Terraform/OpenTofu module package and fails on any difference.

**Architecture:** Read `modules.json` to find package directories, hash each tree into a visible and a hidden hash, then compare with `tfmodlock.json`. Read-only towards the data directory, no network, never runs Terraform.

**Tech Stack:** Go 1.27, standard library plus `golang.org/x/mod/sumdb/dirhash`. `terraform` 1.15.3 and `tofu` 1.11.1 for integration tests.

**Spec:** `docs/superpowers/specs/2026-12-13-tfmodlock-design.md`

## Global Constraints

- Module path `github.com/0x2b3bfa0/tfmodlock`; repository private; license Apache-2.0.
- Linux and macOS; identical lock files on both.
- Lock file `ROOT/tfmodlock.json`, `"version": 1`, hash prefix `h1:`, stable order, trailing newline.
- Exit codes: 0 ok, 1 verification failure, 2 usage or runtime error.
- Never write inside the data directory. Never use the network outside integration tests.
- No capability scanning, no provider locking, no downloading.

## Review Focus

- `lock` or `verify` before `init`, with a non-empty lock: fails, never empties the lock (Task 4).
- Hand-edited or merge-conflicted lock file (bad JSON, unknown field, duplicate entry, unknown hash prefix): exit 2 or 1, never a pass (Task 4).
- Source strings containing `://`, `//subdir` and `?ref=` together: subdir stripped, scheme and query kept (Task 3).
- `-data-dir` or `TF_DATA_DIR`, relative or absolute, run from another directory: same result (Task 5).
- A removed module call leaving its directory behind after a second `init`: reported, with the message saying to re-run `init` on a fresh data directory (Task 6).

## Files

One `package main`, kept short, simple and explainable: `main.go` (flags, exit codes),
`hash.go`, `manifest.go`, `lock.go`, their `_test.go` files, `integration/` (build tag
`integration`), `.github/workflows/ci.yml`, `README.md`, `LICENSE`. Every
`internal/...` path below is replaced by these files, and `go test ./internal/x/` by
`go test .`. Exported-looking names in the task interfaces may be unexported.

---

### Task 1: Scaffold and confirm the install facts

**Files:** Create `go.mod`, `.gitignore`, `integration/facts_test.go`.

**Interfaces:** Produces `initRoot(t, tool, dir string)` and `writeModuleRepo(t, files map[string]string, tag string) (url string)` (a local git repository, returned as `git::file://...`) for Task 6.

- [ ] **Step 1:** `git init -b main`, `go mod init github.com/0x2b3bfa0/tfmodlock`.
- [ ] **Step 2:** Write `TestInstallFacts`, run for both `terraform` and `tofu`, on a root calling one package twice plus a nested `./` call and a symlink to a directory. Assert:
  - every call's `Dir` is `.terraform/modules/<key>` or below it
  - exactly one of the two copies contains dot-prefixed entries, including `.git`
  - the non-dot entries of both copies are identical, and the symlink is still a symlink with the same target
  - the nested call's `Dir` is inside its parent's directory
- [ ] **Step 3:** Write `TestRegistryHosts` (needs network) for `cloudposse/label/null` 0.25.0: `terraform` records `registry.terraform.io/cloudposse/label/null`, `tofu` records `registry.opentofu.org/cloudposse/label/null`, non-dot files identical.
- [ ] **Step 4:** Run `go test -tags integration ./integration/ -v`. Expected: PASS. **If any fact fails, stop and take it to the owner.**
- [ ] **Step 5:** Commit, including the spec and this plan.

### Task 2: Tree hashing

**Files:** Create `internal/tree/tree.go`, `internal/tree/tree_test.go`.

**Interfaces:** Produces `type Result struct{ Visible, Hidden string }` and `func Hash(root string) (Result, error)`. `Hidden` is `""` when there are no hidden entries. `root` may itself be a symlink; its target is then hashed and bounds containment.

Hash with `dirhash.Hash1(names, open)`. A file's name is its slash path; a symlink's name is
`<path>\x00symlink` and its content the target string. A path is hidden if any component
starts with `.`; anything in or named `.git` is skipped.

- [ ] **Step 1:** Write failing tests:
  - `TestKnownVector`: a tree with only `a` containing `x\n` gives `Visible == "h1:" + base64(sha256(hex(sha256("x\n")) + "  a\n"))`, `Hidden == ""`
  - `TestHiddenSeparate`: adding `.h` leaves `Visible` unchanged and sets `Hidden`; `d/.h/f` counts as hidden
  - `TestGitIgnored`: adding `.git/x` and `sub/.git` changes neither hash
  - `TestIgnoredMetadata`: chmod, mtime and empty directories change nothing
  - `TestDetects`: changed bytes, renamed file, file replaced by a symlink with the same target string as its content, CRLF instead of LF: `Visible` differs each time
  - `TestErrors`: symlink resolving outside root, FIFO, `A` and `a` in one directory (skip if the volume is case-insensitive, and also unit-test the collision check on a path list), newline in a name
  - `TestSymlinkDir`: a symlink to a directory is one symlink entry, not traversed
- [ ] **Step 2:** `go test ./internal/tree/`. Expected: FAIL, `Hash` undefined.
- [ ] **Step 3:** Implement with `filepath.WalkDir` (does not follow symlinks). Build the name list, then call `Hash1` twice (visible, hidden). Containment: resolve each link with `filepath.EvalSymlinks`; a dangling link is checked lexically. Case collision: compare `strings.ToLower` of full relative paths.
- [ ] **Step 4:** `go test ./internal/tree/`. Expected: PASS.
- [ ] **Step 5:** Commit.

### Task 3: Manifest to packages

**Files:** Create `internal/manifest/manifest.go`, `internal/manifest/manifest_test.go`.

**Interfaces:** Produces `type Package struct{ Source, Version string; Dirs []string }` (absolute dirs, one `Package` per source and version), `var ErrNoManifest`, `func Load(rootDir, dataDir string) ([]Package, error)`, `func StripSubdir(source string) string`. Relative `Dir` values resolve against `rootDir`.

- [ ] **Step 1:** Write failing tests:
  - `TestStripSubdir`: `git::https://h/r.git//sub?ref=v1` → `git::https://h/r.git?ref=v1`; `registry.terraform.io/a/b/c//modules/x` → `registry.terraform.io/a/b/c`; `https://h/a.zip` unchanged
  - `TestGroupsCalls`: two keys with one source and version give one `Package` with two `Dirs`
  - `TestNestedAndLocal`: a `./` child inside a package adds no package; a root-level local module outside `modules/` is ignored; its remote child under `modules/` is a package
  - `TestRejects`: stray file or unreferenced directory in `modules/`; non-local source with `Dir` outside `modules/`; referenced directory with no record whose `Key` matches it; invalid JSON
  - `TestNoManifest`: `errors.Is(err, ErrNoManifest)`
- [ ] **Step 2:** `go test ./internal/manifest/`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement. Local means the source starts with `./` or `../`.
- [ ] **Step 4:** `go test ./internal/manifest/`. Expected: PASS.
- [ ] **Step 5:** Commit.

### Task 4: Lock file, verify, update

**Files:** Create `internal/lock/{file,observe,compare}.go` and tests.

**Interfaces:**
- Consumes `tree.Hash`, `manifest.Package`.
- Produces:
  - `type Entry struct{ Sources []string; Version, Visible, Hidden string }` (JSON `sources`, `version,omitempty`, `visible`, `hidden,omitempty`)
  - `type File struct{ Version int; Packages []Entry }`
  - `type Observed struct{ Source, Version, Visible, Hidden string }`
  - `Read(path string) (File, error)`, `Write(path string, f File) error`
  - `Observe(pkgs []manifest.Package) ([]Observed, error)`
  - `Verify(f File, obs []Observed) []string` (problems; empty means pass)
  - `Update(old File, obs []Observed, acceptChanged bool) (File, []string)` (problems means refused)

- [ ] **Step 1:** Write failing tests:
  - `TestObserveCopies`: one copy with hidden files and one without pass; differing visible hashes, or two different non-empty hidden hashes, error
  - `TestReadRejects`: unknown field, unknown `version`, hash without `h1:`, two entries sharing a source and version, merge-conflict markers
  - `TestWriteStable`: shuffled input writes identical bytes, sorted by first source then version, sources sorted, trailing newline
  - `TestVerify`: pass; added; removed; visible changed; hidden appeared, disappeared, changed; version changed; address not in `sources`; entry with both hosts and one installed passes
  - `TestUpdate`: same version with a changed or vanished hash is refused and accepted with `acceptChanged`; the other default host with equal hashes is added to `sources`; with different content it is refused; an unchanged entry keeps both hosts; a new version lists only the installed address; a custom host is never merged
  - `TestEmptyObservedNeedsManifest`: covered at CLI level in Task 5; here `Verify` of a non-empty lock against no observations reports every package
- [ ] **Step 2:** `go test ./internal/lock/`. Expected: FAIL, undefined.
- [ ] **Step 3:** Implement. Decode with `DisallowUnknownFields` and reject trailing data. Two sources are alternates only if they differ solely in the prefix `registry.terraform.io/` versus `registry.opentofu.org/`.
- [ ] **Step 4:** `go test ./internal/lock/`. Expected: PASS.
- [ ] **Step 5:** Commit.

### Task 5: Command line

**Files:** Create `main.go`, `main_test.go`.

**Interfaces:** Consumes everything above. Produces `func run(args []string, stdout, stderr io.Writer) int` for `tfmodlock lock [-data-dir DIR] [-accept-changed] [ROOT]` and `tfmodlock verify [-data-dir DIR] [ROOT]`.

- [ ] **Step 1:** Write failing tests on fixture roots:
  - `TestLockThenVerify`: exit 0 and 0; edit a module file: verify exits 1 and names the source
  - `TestNoLockFile`: verify exits 1
  - `TestBeforeInit`: no manifest and a non-empty lock: both commands exit 1, lock file bytes unchanged, even with `-accept-changed`
  - `TestNoModules`: no manifest, no lock: `lock` writes an empty lock, `verify` exits 0
  - `TestDataDir`: flag beats `TF_DATA_DIR` beats `ROOT/.terraform`; relative and absolute give the same lock bytes
  - `TestUsage`: unknown command or flag, two roots: exit 2
  - `TestReadOnly`: a snapshot of the data directory is unchanged after both commands
- [ ] **Step 2:** `go test .`. Expected: FAIL, `run` undefined.
- [ ] **Step 3:** Implement with `flag.FlagSet`. A relative `-data-dir` or `TF_DATA_DIR` resolves against ROOT.
- [ ] **Step 4:** `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit.

### Task 6: End-to-end tests, README, CI, repository

**Files:** Create `integration/e2e_test.go`, `README.md`, `LICENSE`, `.github/workflows/ci.yml`, `.github/workflows/actions.lock`.

**Interfaces:** Consumes the Task 1 helpers and the built binary.

- [ ] **Step 1:** Write `TestEndToEnd` for both tools: twice-called package with hidden files plus a nested package; `lock`; five fresh `init` runs each `verify` 0 with identical lock bytes; move the git tag: `verify` 1; remove one call and `init` again in place: any failure names the stray directory and suggests a fresh data directory.
- [ ] **Step 2:** `go test -tags integration ./integration/ -v`. Expected: PASS.
- [ ] **Step 3:** README: usage, how it works, the spec's limitations, and prior art with these links: hashicorp/terraform#31301, opentofu/opentofu#586, github.com/r-morato/tfcap, github.com/Conalh/tofulock, carvel.dev/vendir, the TFLint `terraform_module_version` rule, commit SHA pinning, go.dev/ref/mod. Check each link resolves.
- [ ] **Step 4:** CI on `ubuntu-latest` and `macos-latest` running `go vet ./...`, `go test ./...` and the integration tests, with read-only permissions, `terraform` 1.15.3, `tofu` 1.11.1; lock the actions with `gh actions-lock`.
- [ ] **Step 5:** Commit, then `gh repo create 0x2b3bfa0/tfmodlock --private --source . --push`.
- [ ] **Step 6:** `gh run watch`. Expected: both jobs succeed.
