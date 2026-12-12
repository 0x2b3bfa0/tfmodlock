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
GOPRIVATE=github.com/0x2b3bfa0/* go install github.com/0x2b3bfa0/tfmodlock@latest

terraform init          # or: tofu init
tfmodlock lock          # writes tfmodlock.json; commit it
```

In CI, on a fresh checkout:

```sh
terraform init
tfmodlock verify
```

```
tfmodlock lock   [-data-dir DIR] [-keep-git] [-accept-changed] [ROOT]
tfmodlock verify [-data-dir DIR] [-keep-git] [ROOT]
```

`ROOT` defaults to `.`. The data directory is `-data-dir`, else `TF_DATA_DIR`,
else `.terraform`; relative paths start at `ROOT`.

Both commands **delete everything named `.git`** inside downloaded packages.
Its contents differ between downloads, so they cannot be hashed, yet module code
could read them. A module that runs Git in its own directory will then find
_your_ repository instead. Pass `-keep-git` to leave `.git` alone. Run `verify`
again after anything that downloads modules, such as `init -upgrade`.

If you remove the last module call, delete `tfmodlock.json`.

After upgrading a module, run `lock` again. If the content changed while the
source and version did not, `lock` refuses unless you pass `-accept-changed`.

If you use both Terraform and OpenTofu with registry modules, run `lock` once
with each: they record different default registry hosts. After a version change
the lock lists only the host of the tool that wrote it.

Exit codes: `0` ok, `1` verification failed, `2` usage or runtime error.

## The lock file

One `tfmodlock.json` per root module, with stable ordering so diffs stay small:

```json
{
  "version": 1,
  "packages": [
    {
      "sources": [
        "registry.opentofu.org/cloudposse/label/null",
        "registry.terraform.io/cloudposse/label/null"
      ],
      "version": "0.25.0",
      "visible": "h1:...",
      "hidden": "h1:..."
    }
  ]
}
```

A package is a source (without any `//subdir`) at a version; non-registry sources
have no `version`. `sources` lists every address it has been locked under, with
the registry host as `init` records it. The two default hosts share an entry only
while their content is identical.

## How it works

`init` lists every module call in `.terraform/modules/modules.json` and
downloads each package below `.terraform/modules`. `tfmodlock` hashes each
package **as a whole**, not only the `//subdir` that is called, because code can
reach the rest with `../`. Apart from deleting `.git`, it only reads the data
directory. It never uses the network and never runs Terraform. Local modules of
your own configuration are not locked.

The first call to a package gets the full download. Later calls get a
[copy without dot files](https://github.com/hashicorp/terraform/blob/v1.15.3/internal/copy/copy_dir.go)
([OpenTofu does the same](https://github.com/opentofu/opentofu/blob/main/internal/copy/copy_dir.go)),
and which call comes first varies between runs. So each package has two hashes:

- `visible`: files and symlinks without a dot-prefixed path component. Every
  copy must match it.
- `hidden`: the rest, except `.git`. A copy has all of them or none, and at
  least one copy must have them.

Hashes are the `h1:` hashes of Go's `go.sum`, computed with
[`dirhash.Hash1`](https://pkg.go.dev/golang.org/x/mod/sumdb/dirhash) over file
names and contents. A symlink is listed as such, with its target as content.
(`dirhash.HashDir` would not do: it gives one hash, includes `.git` and follows
symlinks.)

Besides changed, added and removed packages, it fails on:

- symlinks that leave their package,
- files that are not regular files, directories or symlinks,
- names that differ only in case,
- anything unexpected in `.terraform/modules`,
- copies of a package that differ.

Neither [Terraform](https://github.com/hashicorp/terraform) nor
[OpenTofu](https://github.com/opentofu/opentofu) reads `.git` in installed
modules, as far as a review of the source of Terraform 1.15.3 and OpenTofu could
tell, so deleting it does not affect them. The deletion never follows symlinks:
a local source that `init` links to, rather than copies, keeps your `.git`.

## Limitations

- The first `lock` trusts what was downloaded.
- `.git` is not hashed. With `-keep-git`, or for a local source that `init`
  links to instead of copying, a module that reads files from it is not covered.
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

  `core.eol` covers repositories whose `.gitattributes` marks files as text. If
  modules contain symlinks, also set `core.symlinks` to `true` on Windows.
- Run after a fresh `init`. A reused data directory can report false
  differences, and `init` keeps removed module calls in it, so `lock` would
  keep them too.
- Do not call one module both by its registry address and by the Git URL that
  the registry resolves to, even from inside another module. `init` downloads
  it once and puts the hidden files under only one of the two, at random, so
  `verify` fails intermittently.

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
  covers only Git, and only the calls you write yourself.
- Go's [`go.sum`](https://go.dev/ref/mod#go-sum-files), the model for this tool.

## License

[Apache-2.0](LICENSE)
