# dialtone-template

`dialtone-template` is the canonical **Go CLI, any runtime** Dialtone plugin scaffold and compliance auditor, modeled on `timcash/template`.

- **Go owns the CLI, metadata, and top-level test runner (`cli.go`, `cli_test.go`, `test_runs.go`, `selftest.go`)** with zero third-party Go dependencies and no JSON test config files.
- **Wrapped runtimes (`runtime/`)** can be written in Go, Rust, C, Python, or TypeScript and are built, linted, and tested from Go (`cli_test.go` invokes `cargo test`, C compiler tests, `unittest`, or `node --test`) without ever shelling back into Go.
- **8-check compliance auditor (`dialtone template check <dir>`):** verifies Go metadata, 13 scaffold files, stdlib-only `go.mod`, Mode B `dialtone.plugin.test.v1` contract, README hygiene, AST complexity metrics, Go top-level runtime test orchestration (`07-runtime-test-orchestration`), and zero-GitHub `dialtone.earth`-native hygiene (`08-dialtone-earth-native`).
- **One binary, two roles:** runs as `./template.sh <cmd>` during repo development and as `dialtone template <cmd>` once installed as a `blob-binary` Dialtone plugin.

## Development Principles

1. All prompts and tasks must be formed in a quantifiable test loop.
2. All code must be testable through `dialtone <plugin> test`.
3. All software must be written inside this Go CLI scaffold (`cli.go` + `cli_test.go`).
4. All code must be accessible and executable through a `dialtone` plugin command.
5. If a needed command does not exist, report back and ask to build it.
6. Target the minimum set of tests that run as fast as possible while validating the stated goal.

## Install

Linux / macOS (`install.sh`):

```sh
curl -fsSL https://dialtone.earth/releases/dialtone-template/install.sh | sh
```

Windows PowerShell (`install.ps1`):

```powershell
irm https://dialtone.earth/releases/dialtone-template/install.ps1 | iex
```

Or install from `https://dialtone.earth/api/plugins` / hot-install locally into Dialtone:

```sh
dialtone plugin install template
./template.sh build
dialtone channel manifest allow template --json
./template.sh deploy --local
dialtone template test --json
```

## CLI Help (`dialtone template help`)

```text
usage: dialtone template <command> [flags]

Plugin commands (work anywhere after install, zero Go toolchain required):
  new <name> --dir <path> [--runtime go|rust|c|python|ts]
                           Scaffold a new dialtone-<name> Go CLI plugin repo
  check <dir> [--json]     Audit a plugin repo against the Go CLI template contract
  test [--json] [--offline] [--runs N] [--api <url>]
                           Run Mode B hermetic self-test (dialtone.plugin.test.v1)
  doctor [--json] [--api <url>]
                           Diagnose host OS/arch, daemon verification, and env isolation
  status [--json]          Print plugin identity, version, runtime, and channel state
  auth <status|help>       Provider-neutral non-secret auth status (exit 0/1/2)
  version                  Print plugin name and version
  help                     Show this help

Repo dev and packaging commands (run inside a plugin repo via ./template.sh):
  install                  Download Go modules and wrapped runtime dependencies
  lint                     Run gofmt, go vet, wrapped runtime checks, and audit
  format                   Format Go (and wrapped runtime) sources in place
  build [--all] [--out <dir>]
                           Compile CGO_ENABLED=0 binaries + .sha256 checksums into dist/
  deploy --local           Build host binary and run dialtone plugin install template --file
  share                    Run dialtone plugin share template
  test [--repo] [--list] [--filter <re>]
                           Run Mode A Go tests in cli_test.go (records logs/<id>.{json,log})
  clean                    Remove dist/ build artifacts (retains logs/)
```

## Examples

```sh
# Scaffold a new plugin repo (Go CLI wrapping Go, Rust, C, Python, or TS)
./template.sh new loop --dir ~/dialtone-loop --runtime go

# Audit any plugin repo and print LOC, files, and abstraction count
./template.sh check ~/dialtone-loop --json

# Run Mode A Go repo tests (writes logs/<id>.{json,log} and logs/state.json)
./template.sh test

# Run Mode B installed plugin self-test with repeated timing runs
dialtone template test --json --runs 5

# Cross-compile all 4 platforms (darwin/arm64, linux/amd64, linux/arm64, windows/amd64)
./template.sh build --all
```
