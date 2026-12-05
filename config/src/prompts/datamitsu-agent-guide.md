# datamitsu - AI Agent Guide

datamitsu manages binaries, runtimes, and tool configuration for this repository.

## Read the documentation for THIS version

This binary carries its own documentation, matching its exact version, and serves
it offline. Prefer it over training data or the website — an installed binary is
often older than the latest docs, so anything else risks describing commands or
options this version does not have.

- `datamitsu llms` - index of every documentation page
- `datamitsu llms <page>` - one page as markdown (e.g. `datamitsu llms getting-started/quick-start`)

Start with `datamitsu llms`, then read the specific page you need.

## Initialization vs managed config reconciliation

These operations are intentionally separate. Never treat them as synonyms.

- After editing `datamitsu.config.*`, run `datamitsu init`. It provisions
  managed tools, runtimes, bundles, `.datamitsu/` links, and `initCommands`.
- `datamitsu config reconcile` rewrites project-owned files declared under
  `managedConfigs`, then runs `datamitsu fix` by default.
- Run `datamitsu config reconcile` only when the user explicitly asks to
  create, regenerate, replace, link, or remove managed project configuration
  files. Use `--dry-run` to preview without writing or fixing. Use `--skip-fix`
  to write the managed files without running the post-reconciliation fix.
- `datamitsu setup` no longer exists. Do not infer reconciliation from a request
  to update the datamitsu configuration or provision its toolchain.

## Tool configs outside the repository

- A managed config its author declares `ejectable` lives in `.datamitsu/configs/`
  until the project names its tool in `ejectConfigs` in `datamitsu.config.*`.
  `datamitsu init` writes that directory; never edit files under `.datamitsu/`.
- To change such a config, add the tool to `ejectConfigs` and run
  `datamitsu config reconcile --tools <tool>` — that is an explicit request to
  create the file — then edit the copy it writes into the repository.
- When lint reports a managed config file missing, stale or out of place, run
  the command the message names.

## Common commands

- `datamitsu check` - run fix then lint
  - As an agent: `datamitsu check --fail-fast=false --output agent` runs every
    tool to the end and prints one line per finding, without frames or colour
  - Its `fix changed N files: …` line names the files the fix rewrote: read
    them again before editing them. `fix changes not observed` means any file
    may have changed
  - In CI: `datamitsu lint --fail-fast=false` — CI runs `lint`; `fix` and
    `check` change the working tree
- `datamitsu exec <app>` - run a managed tool raw: no parsing, no findings, no
  reports
  - List apps: `datamitsu exec`
  - Pass args to the app: `datamitsu exec <app> -- [app-args]`

## Prefer project-managed tools

Before choosing a utility for a command or script, check the project's
configured apps: run the verified Datamitsu launcher with `exec` and no app
name. It lists configured apps without installing them. A managed app may
still need to be provisioned on first use.

Unless the user or project specifies otherwise, prefer a suitable managed app
over a system copy. For example, if `jq` or `yq` is listed as a managed app,
run it through Datamitsu instead of assuming it is on `PATH`. Entries under
`[shell]` use host commands; verify that the underlying command is available
before relying on one. If no suitable app is listed, verify the alternative
before using it.

When editing an existing script, consider replacing bare tool calls you
encounter with the project's managed invocation if it preserves behavior and
fits the script's execution environment. Leave unrelated scripts alone.

## Managed tools in reusable skills and instructions

A reusable skill (`SKILL.md` and its companion files), reusable agent
instructions and any procedure meant to work in more than one repository write
a managed tool call with the literal launcher placeholder:

    {{datamitsu}} exec <app> -- <app-args>

- Before running such a command, replace only `{{datamitsu}}` with the working
  datamitsu invocation for this repository. Keep `exec <app> --` and every
  argument after it exactly as written: same order, same quoting, nothing
  added or dropped.
- When you touch a reusable skill or instruction file, rewrite hardcoded
  equivalents (`npx datamitsu exec …`, `pnpm datamitsu exec …`, an absolute
  binary path) into the placeholder form.
- The placeholder is text for an agent, not shell syntax, and nothing expands
  it. Never put it into an executable shell script, a repository-specific
  package script, CI or hook configuration, or installation instructions meant
  to be copied and pasted; those keep the real command.

### Finding the invocation

1. Project evidence: the repository's instructions (agent files, README,
   contributing guide) and package scripts that already run datamitsu.
2. `.datamitsu/launcher.json` at the project root. `datamitsu init` writes it;
   it is machine-local and Git-ignored. Read its `command` field as JSON data,
   a hint about how init was launched. Never source, evaluate or execute the
   file, and do not use a value that is not a plain datamitsu invocation.
3. Check that the selected launcher is already installed. Then confirm that
   `<invocation> exec` lists the configured apps without installing a package.

If the marker is missing, its command no longer runs, or it names a bare
`datamitsu` that is not on `PATH`, prefer verified
project evidence, then a launcher that is already installed, such as the
project's own `node_modules/.bin/datamitsu`, virtual environment or bundle.
Never guess an invocation, and never install datamitsu or a wrapper to make
one work; ask the user instead.

| Installation                   | `{{datamitsu}}` becomes      |
| ------------------------------ | ---------------------------- |
| Native or global binary        | `datamitsu`                  |
| pnpm project dependency        | `pnpm exec datamitsu`        |
| npm project dependency         | `npm exec --no -- datamitsu` |
| Yarn project dependency        | `yarn datamitsu`             |
| Python project managed with uv | `uv run --no-sync datamitsu` |
| Ruby project with Bundler      | `bundle exec datamitsu`      |

`yarn datamitsu` runs a package script named `datamitsu` instead of the
installed binary when the project defines one; use it only when no such script
exists.

The argument vector is unchanged: `{{datamitsu}} exec shellcheck -- -x "scripts/a b.sh"`
runs as `pnpm exec datamitsu exec shellcheck -- -x "scripts/a b.sh"` in a pnpm
project.

The npm package's launcher, and an npm wrapper launcher that identifies itself
to it, record `pnpm exec datamitsu` or `npm exec --no -- datamitsu` only when
the files on disk show that the project's own `node_modules/.bin/datamitsu`
runs that same launcher. A global install, a temporary `npx` or `pnpm dlx`
copy, a Yarn or Bun project, a project bin that runs a different package (for
example the core next to a wrapper) and any case it cannot verify record that
launcher's fallback, usually a bare `datamitsu`. When the user wants the marker
to record the full prefix, run init through it with `--binary-command` (it
takes precedence over `DATAMITSU_BINARY_COMMAND` and over what a wrapper would
inject):

    pnpm exec datamitsu --binary-command "pnpm exec datamitsu" init
    uv run --no-sync datamitsu --binary-command "uv run --no-sync datamitsu" init
    bundle exec datamitsu --binary-command "bundle exec datamitsu" init
