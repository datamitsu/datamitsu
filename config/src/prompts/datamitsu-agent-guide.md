# datamitsu - AI Agent Guide

datamitsu manages binaries, runtimes, and tool configuration for this repository.

## Read the documentation for THIS version

This binary includes its own documentation. The documentation matches the exact binary
version and is available offline. Prefer it to training data or the website. An
installed binary is often older than the latest documentation. Other sources can
describe commands or options that this version does not support.

- `datamitsu llms` - lists every documentation page
- `datamitsu llms <page>` - prints one page as Markdown (for example,
  `datamitsu llms getting-started/quick-start`)

Start with `datamitsu llms`. Then read the page that you need.

## Initialization vs managed config reconciliation

These operations are separate. Never treat them as synonyms.

- After you edit `datamitsu.config.*`, run `datamitsu init`. It provisions managed
  tools, runtimes, bundles, `.datamitsu/` links, and `initCommands`.
- `datamitsu config reconcile` rewrites project-owned files declared under
  `managedConfigs`. It then runs `datamitsu fix` by default.
- Run `datamitsu config reconcile` only when the user explicitly asks you to create,
  regenerate, replace, link, or remove managed project configuration files. Use
  `--dry-run` to preview without writing files or running fixes. Use `--skip-fix` to
  write the managed files without running the post-reconciliation fix.
- `datamitsu setup` no longer exists. Do not infer that the user wants reconciliation
  when they ask you to update the datamitsu configuration or provision its toolchain.

## Tool configs outside the repository

- A managed config that its author declares `ejectable` lives in `.datamitsu/configs/`
  until the project names its tool in `ejectConfigs` in `datamitsu.config.*`.
  `datamitsu init` writes that directory. Never edit files under `.datamitsu/`.
- To change such a config, add the tool to `ejectConfigs` and run
  `datamitsu config reconcile --tools <tool>`. This is an explicit request to create the
  file. Then edit the copy that the command writes into the repository.
- When lint reports that a managed config file is missing, stale, or out of place, run
  the command named in the message.

## Common commands

- `datamitsu check` - runs fix, then lint
  - As an agent: `datamitsu check --fail-fast=false --output agent` runs every
    tool to the end and prints one line per finding, without frames or colour
  - Its `fix changed N files: …` line names the files the fix rewrote: read
    them again before editing them. `fix changes not observed` means any file
    may have changed
  - In CI: `datamitsu lint --fail-fast=false` — CI runs `lint`; `fix` and
    `check` change the working tree
- `datamitsu exec <app>` - runs a managed tool raw: no parsing, no findings, and no reports
  - List apps: `datamitsu exec`
  - Pass args to the app: `datamitsu exec <app> -- [app-args]`

## Prefer project-managed tools

Before you choose a utility for a command or script, check the project's configured
apps. Run the verified Datamitsu launcher with `exec` and no app name. This lists
configured apps without installing them. A managed app may still need provisioning on
first use.

Unless the user or project specifies otherwise, prefer a suitable managed app to a
system copy. For example, if `jq` or `yq` is listed as a managed app, run it through
Datamitsu. Do not assume it is on `PATH`. Entries under `[shell]` use host commands.
Verify that the underlying command is available before relying on one. If no suitable
app is listed, verify the alternative before using it.

When you edit an existing script, consider replacing bare tool calls you encounter with
the project's managed invocation if this preserves behavior and fits the script's
execution environment. Leave unrelated scripts unchanged.

## Managed tools in reusable skills and instructions

In a reusable skill (`SKILL.md` and its companion files), reusable agent instructions,
or any procedure intended to work in more than one repository, write a managed tool call
with this literal launcher placeholder:

    {{datamitsu}} exec <app> -- <app-args>

- Before you run this command, replace only `{{datamitsu}}` with the working datamitsu
  invocation for this repository. Keep `exec <app> --` and every argument after it
  exactly as written: same order, same quoting, and do not add or remove anything.
- When you edit a reusable skill or instruction file, rewrite hardcoded equivalents
  (`npx datamitsu exec …`, `pnpm datamitsu exec …`, or an absolute binary path) in the
  placeholder form.
- The placeholder is text for an agent, not shell syntax. Nothing expands it. Never put
  it in an executable shell script, a repository-specific package script, CI or hook
  configuration, or installation instructions intended for copy and paste. Those must
  keep the real command.

### Finding the invocation

1. Check project evidence: repository instructions (agent files, README, contributing
   guide) and package scripts that already run datamitsu.
2. Check `.datamitsu/launcher.json` at the project root. `datamitsu init` writes this
   machine-local, Git-ignored file. Read its `command` field as JSON data. It is a hint
   about how init was launched. Never source, evaluate, or execute the file. Do not use
   a value that is not a plain datamitsu invocation.
3. Check that the selected launcher is already installed. Then confirm that
   `<invocation> exec` lists the configured apps without installing a package.

If the marker is missing, its command no longer runs, or it names a bare `datamitsu`
that is not on `PATH`, prefer verified project evidence. If that evidence does not
identify a working launcher, use one that is already installed, such as the project's
own `node_modules/.bin/datamitsu`, virtual environment, or bundle. Never guess an
invocation. Never install datamitsu or a wrapper to make one work; ask the user instead.

| Installation                   | `{{datamitsu}}` becomes      |
| ------------------------------ | ---------------------------- |
| Native or global binary        | `datamitsu`                  |
| pnpm project dependency        | `pnpm exec datamitsu`        |
| npm project dependency         | `npm exec --no -- datamitsu` |
| Yarn project dependency        | `yarn datamitsu`             |
| Python project managed with uv | `uv run --no-sync datamitsu` |
| Ruby project with Bundler      | `bundle exec datamitsu`      |

When the project defines a package script named `datamitsu`, `yarn datamitsu` runs that
script instead of the installed binary. Use it only if no such script exists.

The argument vector does not change:
`{{datamitsu}} exec shellcheck -- -x "scripts/a b.sh"` runs as
`pnpm exec datamitsu exec shellcheck -- -x "scripts/a b.sh"` in a pnpm project.

The npm package's launcher, and an npm wrapper launcher that identifies itself to it,
record `pnpm exec datamitsu` or `npm exec --no -- datamitsu` only when the files on disk
show that the project's own `node_modules/.bin/datamitsu` runs that same launcher. A
global install, a temporary `npx` or `pnpm dlx` copy, a Yarn or Bun project, a project
bin that runs a different package (for example, the core next to a wrapper), and any
case it cannot verify record that launcher's fallback, usually a bare `datamitsu`. When
the user wants the marker to record the full prefix, run init through it with
`--binary-command`. This option takes precedence over `DATAMITSU_BINARY_COMMAND` and
over what a wrapper would inject:

    pnpm exec datamitsu --binary-command "pnpm exec datamitsu" init
    uv run --no-sync datamitsu --binary-command "uv run --no-sync datamitsu" init
    bundle exec datamitsu --binary-command "bundle exec datamitsu" init
