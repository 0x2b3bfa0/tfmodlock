# tfmodlock

A lock file for Terraform and OpenTofu **modules**.

`.terraform.lock.hcl` pins providers, but not modules. A moved tag or a
re-published release silently changes the code that the next `init` downloads,
including modules called by other modules. `tfmodlock` records what was
downloaded and fails on any difference.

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

## How it works

`init` lists every module call in `.terraform/modules/modules.json` and
downloads each package below `.terraform/modules`. `tfmodlock` hashes each
package as a whole and compares the hashes with `tfmodlock.json`. Apart from deleting
`.git`, it only reads the data directory. It never uses the network and never runs Terraform. Local
modules of your own configuration are not locked.

Hashes are the `h1:` hashes of Go's `go.sum`, computed with
[`dirhash.Hash1`](https://pkg.go.dev/golang.org/x/mod/sumdb/dirhash). Each
package has two:

- `visible`: files and symlinks without a dot-prefixed path component.
- `hidden`: the rest, except `.git`. When a package is called more than once,
  `init` leaves these out of all copies but one, and which one varies.

It also fails on symlinks that leave their package, special files, names that
differ only in case, unexpected files in `.terraform/modules`, and copies of a
package that differ.

## Limitations

- The first `lock` trusts what was downloaded.
- `.git` is not hashed. With `-keep-git`, or for a local source that `init`
  links to instead of copying, a module that reads files from it is not covered.
- Permissions are ignored: a change to an executable bit goes unnoticed.
- There is no public checksum log as in Go, and `init` produces the files under
  your own Git settings.
- Git line-ending conversion (`core.autocrlf`) changes the hashes.
- Run after a fresh `init`. A reused data directory can report false
  differences, and `init` keeps removed module calls in it, so `lock` would
  keep them too.
- Do not call one module both by its registry address and by the Git URL that
  the registry resolves to, even from inside another module. `init` downloads
  it once and puts the hidden files under only one of the two, at random, so
  `verify` fails intermittently.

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
