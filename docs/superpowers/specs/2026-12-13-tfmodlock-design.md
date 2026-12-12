# tfmodlock: design

Status: approved by the owner on 2026-12-13.

## Intent

Terraform and OpenTofu lock providers (`.terraform.lock.hcl`) but not modules. A moved
tag or a re-published release silently changes the code that the next `init` downloads,
including modules called by other modules. `tfmodlock` records what was downloaded and
fails when anything differs. It is a small Go tool, in a repository under
`github.com/0x2b3bfa0`, private until the owner decides otherwise.

## Goals

- Lock every downloaded module package, direct and transitive, for Terraform and OpenTofu.
- Fail on any difference. No severity levels, no heuristics.
- Same input, same lock file: across runs, machines, Linux and macOS.
- The only change to `.terraform` is deleting `.git` inside packages, unless `-keep-git`
  is given (added after approval, at the owner's request). Deletion never follows
  symlinks. No network access; never runs Terraform itself.
- A README that cites prior art.

- Short, simple and explainable code: one small package, the standard library plus
  `golang.org/x/mod`.

## Non-goals and anti-goals

- Providers (already locked by `.terraform.lock.hcl`).
- Capability or security scanning (that is tfcap's job).
- Downloading modules, rewriting sources, updating versions, CI actions.
- Anti-goals: passing when something changed; flaky failures; deleting or editing files.

## Commands

    tfmodlock lock   [-data-dir DIR] [-accept-changed] [ROOT]
    tfmodlock verify [-data-dir DIR] [ROOT]

Both run after `terraform init` or `tofu init`. ROOT defaults to `.`. The data directory
is `-data-dir`, else `TF_DATA_DIR`, else `ROOT/.terraform`.

- `lock` writes `ROOT/tfmodlock.json`. For a package whose source and version are
  unchanged, it refuses (exit 1) any hash change, including a hidden hash that appears
  or disappears, unless `-accept-changed` is given.
  With no downloaded packages it writes an empty lock.
- `verify` never writes. It fails on: missing lock file; package added, removed or
  changed; any condition listed under "Always errors".
- Exit codes: 0 ok, 1 verification failure, 2 usage or runtime error.

## How installs work (the facts the design rests on)

- `DATA/modules/modules.json` lists each module call: `Key`, `Source`, `Version`, `Dir`.
- A downloaded package lands whole in `DATA/modules/<key>`; `Dir` may point to a
  subdirectory of it.
- Within one `init` run, the first call to a package downloads it, hidden files and
  `.git` included. Later calls get a copy without any dot-prefixed file or directory.
  Which call is first varies between runs.
- Copies recreate symlinks with the same target and do not follow them, so a symlink,
  including one to a directory, is recorded as a symlink and never traversed.
- Nested modules with `./` sources live inside their parent's package directory.
- Local modules of the root configuration live outside `DATA/modules`.

## Packages

A package directory is a direct child of `DATA/modules` referenced by a `Dir` in the
manifest. Its identity is (source without `//subdir`, version) of the record whose `Key`
equals the directory name. All directories with the same identity must agree.

A lock entry lists every address the package has been locked under, in `sources`, with
the full registry hostname as recorded by `init`. Nothing is stripped or inferred:
Terraform and OpenTofu record different default registry hosts (tested with Terraform
1.15.3 and OpenTofu 1.11.1), so one lock can serve both only by listing both.

- `verify` passes a package only if its installed address is in `sources` and its version
  and hashes match. An entry counts as removed only if none of its addresses is installed.
- `lock` adds an installed address to an existing entry only if the version and both
  hashes are identical and the addresses differ only in the default registry host
  (`registry.terraform.io`, `registry.opentofu.org`). If the content differs, it refuses
  unless `-accept-changed` is given, which replaces the entry and its `sources`.
- `lock` keeps the other default address of an entry whose content is unchanged. When the
  version changes, the new entry lists only the installed address, so a project using
  both tools runs `lock` once with each. Local calls inside a package need no entry: the whole
package is hashed, not only `Dir`, because code can reach siblings with `../`.

## Hashing (approach B)

Each package has two hashes:

- `visible`: every file and symlink with no dot-prefixed path component. Every copy of
  the package must match it.
- `hidden`: every file and symlink with a dot-prefixed component, excluding anything in
  or named `.git`. A copy has either none of them or all of them. If the lock has a
  hidden hash, at least one copy must carry matching hidden files.

Hashes are Go's `go.sum` `h1:` hashes, computed by `golang.org/x/mod/sumdb/dirhash.Hash1`
over a list of names that tfmodlock builds itself (`dirhash.HashDir` is not used: it does
no filtering and follows file symlinks). A file is listed by its slash separated path and
its bytes. A symlink is listed as `<path>\0symlink` with its target string as content; no
real filename contains NUL, so the two cannot be confused. `Hash1` sorts the list and
rejects newlines in names. Directories, permissions, timestamps are ignored and line
endings are not normalized. A lock entry whose hash does not start with `h1:` is rejected.

## Always errors

- A symlink whose target resolves outside its package directory.
- Anything that is not a regular file, directory or symlink (FIFO, socket, device).
- Two paths in a package that differ only in case, since the tree cannot exist intact on
  both Linux and a default macOS volume.
- Anything in `DATA/modules` other than `modules.json` and referenced package directories.
- A non-local call whose `Dir` is outside `DATA/modules`.
- Copies of one identity that disagree.
- Missing or unparseable manifest while the lock lists packages.

If a package directory is itself a symlink (local absolute or `file::` sources), its
target is hashed and becomes the containment boundary.

Local modules of the root configuration, including ones outside ROOT such as
`../shared`, are the user's own code and are not locked.

The implementation starts by testing the facts under "How installs work" against real
`terraform` and `tofu`. A fact that turns out wrong goes back to the owner before the
hashing rules are changed.

## Lock file

`tfmodlock.json`, stable ordering, trailing newline:

    {
      "version": 1,
      "packages": [
        {
          "sources": [
            "registry.opentofu.org/terraform-aws-modules/kms/aws",
            "registry.terraform.io/terraform-aws-modules/kms/aws"
          ],
          "version": "4.0.0",
          "visible": "h1:...",
          "hidden": "h1:..."
        }
      ]
    }

`version` and `hidden` are omitted when empty.

## Approaches considered

- A, hash only visible files: simplest, but code could load an unchecked hidden file.
- **B, separate visible and hidden hashes (chosen):** checks everything except `.git`,
  modifies nothing, needs no network.
- C, download each source independently and compare: strongest, but reimplements
  registry, Git, OCI and authentication handling.

## Limitations to document

- The first `lock` trusts what was downloaded.
- `.git` is not hashed.
- Permissions are ignored, so a change to an executable bit goes unnoticed.
- Unlike Go, there is no public checksum log, and the files are produced by `init` under
  the user's own Git settings.
- Git line-ending conversion (for example `core.autocrlf` on Windows) changes hashes.
- Run after a fresh `init`; a reused `.terraform` directory can report false differences.

## Testing and README

- Unit tests for hashing and verification on fixture trees.
- Integration tests running real `terraform` and `tofu` against local `git::file://`
  modules, including a package called twice, a nested package, hidden files, and a
  moved tag.
- CI on Linux and macOS.
- README: usage, how it works, limitations, and prior art with links: hashicorp/terraform
  issue 31301, opentofu/opentofu issue 586, tfcap, tofulock, vendir, the TFLint
  `terraform_module_version` rule, pinning git sources to commit SHAs, and Go's `go.sum` and its `dirhash` package.

## Left to the builder

Message wording, release
tooling, license (default Apache-2.0).
