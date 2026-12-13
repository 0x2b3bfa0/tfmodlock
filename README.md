> [!NOTE]
> This whole project was coded with Claude Opus 5.5.

# tfmodlock

A lock file for Terraform and OpenTofu **modules**.

`.terraform.lock.hcl` pins providers, but not modules. A moved tag or a
re-published release silently changes the code that the next `init` downloads,
including modules called by other modules. `tfmodlock` records what was
downloaded and fails on any difference: no severity levels, no heuristics.

It does not lock providers (`.terraform.lock.hcl` does), scan what modules do,
download anything or update versions.

## Usage

```sh
go install github.com/0x2b3bfa0/tfmodlock@latest

terraform init          # or: tofu init
tfmodlock lock          # writes .tfmodlock.hcl; commit it
```

In CI, on a fresh checkout:

```sh
terraform init
tfmodlock verify
terraform plan
```

Run `verify` right after `init`, before `plan`: some modules write into their
own directory, for example an `archive_file` output under `path.module`, and a
later `verify` would report that as a change.

```
tfmodlock lock   [-data-dir DIR] [-accept-changed] [ROOT]
tfmodlock verify [-data-dir DIR] [ROOT]
```

`ROOT` defaults to `.`. The data directory is `-data-dir`, else `TF_DATA_DIR`,
else `.terraform`; relative paths start at `ROOT`.

Both commands **delete every file and directory whose name starts with a dot**
inside downloaded packages, including `.git`. A module that reads one of them
fails to plan; one that runs Git in its own directory finds _your_ repository
instead. Run `verify` again after anything that downloads modules, such as
`init -upgrade`.

Without a lock file nothing is locked, so `verify` passes only if no module is
downloaded. If you remove the last module call, delete `.tfmodlock.hcl`.

After upgrading a module, run `lock` again. If the content changed while the
source and version did not, `lock` refuses unless you pass `-accept-changed`.

If you use both Terraform and OpenTofu with registry modules, run `lock` once
with each: they record different default registry hosts. After a version change
the lock lists only the host of the tool that wrote it.

Exit codes: `0` ok, `1` verification failed, `2` usage or runtime error.

## The lock file

One `.tfmodlock.hcl` per root module, in the style of `.terraform.lock.hcl`,
sorted so that diffs stay small:

```hcl
# This file is maintained automatically by "tfmodlock lock".
# Manual edits may be lost in future updates.

module "registry.opentofu.org/cloudposse/label/null" {
  version = "0.25.0"
  hashes  = ["h1:..."]
}

module "registry.terraform.io/cloudposse/label/null" {
  version = "0.25.0"
  hashes  = ["h1:..."]
}
```

Each block locks a package: a source (without any `//subdir`) at a version, as
`init` records it; non-registry sources have no `version`. Credentials are left
out: the user and password of a URL, and the `sshkey` and `aws_*` parameters of
go-getter. The address of a package on the other tool's default registry stays
in the lock while its content is identical.

## How it works

`init` lists every module call in `.terraform/modules/modules.json` and
downloads each package below `.terraform/modules`. `tfmodlock` hashes each
package **as a whole**, not only the `//subdir` that is called, because code can
reach the rest with `../`. Apart from deleting dot files, it only reads the data
directory. It never uses the network and never runs Terraform. Local modules of
your own configuration are not locked.

The first call to a package gets the full download. Later calls get a
[copy without dot files](https://github.com/hashicorp/terraform/blob/v1.15.3/internal/copy/copy_dir.go)
([OpenTofu does the same](https://github.com/opentofu/opentofu/blob/main/internal/copy/copy_dir.go)),
and which call comes first varies between runs. `.git` differs between downloads
too. Deleting all dot files makes every copy the same, so what a module can read
no longer depends on that order.

Each hash is what
[`dirhash.HashDir`](https://pkg.go.dev/golang.org/x/mod/sumdb/dirhash#HashDir)
returns for the cleaned package, with an empty prefix: the `h1:` hash of Go's
`go.sum`, over file names and contents.

Besides changed, added and removed packages, it fails on:

- symlinks inside a package, and other files that are not regular files or
  directories,
- names that differ only in case,
- local sources that `init` links to (absolute and `file://` paths), and modules
  in a dot directory,
- anything unexpected in `.terraform/modules`,
- copies of a package that differ.

The deletion never follows symlinks, so it stays inside the downloaded packages.

## Limitations

- It guarantees that downloaded modules have not changed, not what they do,
  including loading code or files from outside their package.
- The first `lock` trusts what was downloaded.
- Permissions are ignored: a change to an executable bit goes unnoticed.
- There is no public checksum log as in Go, and `init` produces the files under
  your own Git settings.
- Line endings are hashed as downloaded, and Git for Windows converts them to
  CRLF by default. To share a lock file between systems, run `init` with these
  settings (Git 2.31 or later):

  ```sh
  export GIT_CONFIG_COUNT=2
  export GIT_CONFIG_KEY_0=core.autocrlf GIT_CONFIG_VALUE_0=false
  export GIT_CONFIG_KEY_1=core.eol GIT_CONFIG_VALUE_1=lf
  ```

  `core.eol` covers repositories whose `.gitattributes` marks files as text.
- A module that ships a symlink cannot be locked. Go likewise leaves symlinks
  out of the modules that `go.sum` covers.
- Run after a fresh `init`. A reused data directory can report false
  differences, and `init` keeps removed module calls in it, so `lock` would
  keep them too.
- It reads what `init` leaves in `.terraform/modules`, including `modules.json`,
  which neither tool documents. A draft OpenTofu design
  ([opentofu/opentofu#4071](https://github.com/opentofu/opentofu/pull/4071))
  would move packages to a shared read-only cache and drop `modules.json`; if it
  ships, `tfmodlock` will not work with that OpenTofu version.

## Development

```sh
go test ./...                              # unit tests
go test -tags integration ./...            # adds end-to-end tests
```

The end-to-end tests, in `testdata`, need `terraform`, `tofu` and network. Run
them when upgrading Terraform (tested: 1.15.3) or OpenTofu (tested: 1.11.1).

## Prior art

- The open requests to lock modules:
  [hashicorp/terraform#31301](https://github.com/hashicorp/terraform/issues/31301) and
  [opentofu/opentofu#586](https://github.com/opentofu/opentofu/issues/586).
- [hashicorp/terraform#17110](https://github.com/hashicorp/terraform/issues/17110),
  where hashing `.terraform/modules` after `init` was
  [suggested](https://github.com/hashicorp/terraform/issues/17110#issuecomment-358171806)
  as a stopgap, and
  [hashicorp/terraform#37394](https://github.com/hashicorp/terraform/pull/37394),
  a closed attempt, with
  [why it was not taken](https://github.com/hashicorp/terraform/pull/37394#issuecomment-3156669088).
- [terrahash](https://github.com/ned1313/terrahash): a module lock file with
  `init`, `check` and `upgrade` commands; early-stage.
- [terraform-null-module-lock](https://github.com/Invicton-Labs/terraform-null-module-lock):
  a module that checks another module's hash from inside the configuration.
- [tfcap](https://github.com/r-morato/tfcap): locks module content and reports
  what each module can do.
- [tofulock](https://github.com/Conalh/tofulock): locks the commit behind each
  module.
- [vendir](https://carvel.dev/vendir/): vendors dependencies into your
  repository, with a lock file.
- The TFLint
  [`terraform_module_version`](https://github.com/terraform-linters/tflint-ruleset-terraform/blob/main/docs/rules/terraform_module_version.md)
  rule: requires a version (optionally an exact one) on registry modules, but
  does not check content.
- Pinning Git sources to a
  [commit SHA](https://developer.hashicorp.com/terraform/language/block/module#install-a-specific-revision):
  covers only Git, and only the calls you write yourself. Likewise OCI `digest=`
  and go-getter `checksum=` sources, and the OpenTofu registry, which
  [serves releases pinned to a commit](https://github.com/opentofu/registry/pull/4113).
- Go's [`go.sum`](https://go.dev/ref/mod#go-sum-files), the model for this tool.

## License

[Apache-2.0](LICENSE)
