# Contributing

## Setup

Use the Go version in [go.mod](go.mod) and the pnpm version in [package.json](package.json).
From the repository root:

```bash
pnpm install --frozen-lockfile
uv sync --project packaging/python --locked --only-group dev --no-install-project
go build
```

Install the pnpm dependencies before building: the Go binary embeds generated JavaScript and inspector assets. The uv command installs the Python dependencies used by the type checker.

## Testing

```bash
go test ./...
pnpm dm check
```

For CLI changes, see [the CLI test guide](test/cli/README.md) for running the golden tests and reviewing changes to expected output. To measure coverage, use `pnpm test:coverage:all`: it merges unit and CLI subprocess coverage into `coverage.out`.

For parser changes, use the Rust toolchain pinned in [parsers/rust-toolchain.toml](parsers/rust-toolchain.toml). The [parser fixture guide](internal/parsermanager/testdata/README.md) explains how to rebuild the fixture and parser catalog.

## Pull requests

Branch from `main`. Keep each pull request focused, describe the behavior change and list the checks you ran. Use signed Conventional Commits and leave the Git hooks enabled.
