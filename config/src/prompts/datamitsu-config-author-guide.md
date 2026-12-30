# datamitsu - Configuration Author Guide

This repository writes a datamitsu configuration. It can write a wrapper package that
other repositories load, or a project configuration that defines its own apps, tools, or
managed configs. The datamitsu binary that ran `datamitsu init` wrote this guide.
Therefore, this guide describes the exact version that runs this configuration.

## Read the reference for THIS version

Do not add a field, placeholder, or command from memory. If the type declarations do not
list it, this version does not accept it.

- `.datamitsu/datamitsu.config.d.ts` - the typed API. Reference it from every config
  file with `/// <reference path="./.datamitsu/datamitsu.config.d.ts" />`
- `datamitsu llms reference/configuration-api` - every field and its validation
- `datamitsu llms guides/configuration` - load order and the JavaScript runtime
- `datamitsu llms guides/managed-configs` - `.datamitsu/`, links, and managed files
- `datamitsu llms how-to/maintain-wrapper` - version bumps and verification
- `datamitsu llms contributing/creating-wrappers` - packaging a wrapper

## Writing a layer

- A config runs in goja, not Node.js. It has no `require`, `node:*` modules, file
  system, or network access. The globals are listed in `guides/configuration`.
- `getConfig(input)` receives every earlier layer. Spread the values you change
  (`...input`, `...input.apps`, `...input.managedConfigs?.[key]`). If you return a fresh
  object without those values, you drop what earlier layers declared.
- Keep evaluation deterministic. A config that reads the clock, calls `Math.random()` or
  writes to `console.*` still loads, but Datamitsu never caches it. Each command
  evaluates the whole chain again.
- `version` identifies the configuration release. The final resolved configuration must
  have it. The embedded default supplies `core`, and layers inherit it as a normal
  scalar. A standalone config that discards the incoming config must supply its own
  value. Use a nonempty, single-line label with at most 80 characters and no leading or
  trailing whitespace. It can be a package release version or a static label such as
  `core`; it does not need to be semver. A layer can override it. Validation checks the
  final result.
- Set `version` manually or populate it with your own build process. Datamitsu does not
  prescribe version generation. Config JS cannot import or read package metadata. See
  `datamitsu llms reference/configuration-api`.
- `getMinVersion()` independently returns the oldest datamitsu core that has every field
  and behavior the config uses. It remains a semver string. Raise it when you adopt a
  newer feature. It does not set or replace `version`.
- Branch on `facts()` and `datamitsuConfigInputs`, not on guesses about the machine.
- Use `merge(base, overrides, ...)` for nested settings. Later values win. Arrays
  replace earlier arrays. The helper copies plain objects and arrays without mutating
  its inputs. It requires a core release that includes it; raise `getMinVersion()` when
  you adopt it.

## Downloads

- Every item fetched from the network - binary, archive, JAR, runtime, or remote config
  - needs a SHA-256 digest. Use `hash`, or `jarHash` for a JVM app's JAR. Write it in
    canonical form as `"sha256:<64 lowercase hex>"`. An `expectChainHash` pin uses
    `"xxh3:<32 lowercase hex>"`. If a hash is missing or is bare hex, loading fails. Do
    not write a placeholder or copy a version or hash from memory.
- Bump versions with `datamitsu devtools pull-releases`, `pull-node`, `pull-uv` and
  `pull-runtimes`. These commands read hashes from published artifacts, apply the
  minimum release age, and write hashes in canonical form.
- Bun, Node, UV and Go apps need a `lockFile`. Run `datamitsu config lockfile <app>`
  whenever the app's version or dependencies change. Do not edit a lock file by hand.
- After you change apps or runtimes, run `datamitsu devtools verify-all`. It downloads
  and hash-checks binary apps and managed runtimes for every configured platform. It
  installs Bun, Node, UV, JVM and Go apps only for this machine's platform. A pass here
  does not verify their other platforms.

## Apps, tools and managed configs

- App names must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`. A trailing dot, a Windows
  reserved device name, or names that differ only by case are rejected.
- `dependsOn` puts binary, uv and Go dependencies on an app's `PATH`. Within one
  dependency closure, app names must produce distinct Windows executable filenames after
  the `.exe` suffix and case folding. For a direct dependency, `${APP_BIN:<alias>}`
  resolves in `runtimeEnv`, `prepare.args`, and `prepare.env`. A plain dependency uses
  its app name as the alias. `{ app: "compiler", as: "cc" }` binds only `cc`. `PATH` is
  rejected in `env`, `runtimeEnv`, and `prepare.env`.
- To turn a tool off, set `skip: true` and provide a `skipReason`. Do not delete the
  tool or omit it conditionally. If a managed config's `tools` names a missing tool,
  loading fails.
- Pass a managed config's path to its tool with `{managedConfig:<key>}`, never a literal
  path. Only the placeholder knows whether a project ejected the file. Mark a managed
  config `ejectable` when only its tool reads it.

## Agent instructions for consumers

A wrapper that ships agent instructions to repositories that use it includes
`sharedStorage["datamitsu-agent-prompt"]` in those instructions. This guide,
`sharedStorage["datamitsu-config-author-prompt"]`, is for the repository that writes the
configuration. Never ship this guide to consumers.

## Checking a change

- Run `datamitsu init` after every config edit. Run `datamitsu config reconcile` only
  when the user asks for managed files to be written.
- `datamitsu config show` prints the resolved configuration. `datamitsu inspect` browses it.
- `datamitsu check` must pass afterwards.
- `datamitsu config reconcile --force` regenerates selected managed files from
  configuration layers without their current file overrides. Project-layer settings
  still apply. The command permits removal of customized internalized copies, respects
  `--tools` and `--dry-run`, and does not bypass hash verification.

## Upgrading the core or an upstream configuration

If the repository has a local configuration, review every `expectChainHash` after an
upgrade, including pins that still match. Use the project's verified launcher to run
`config chain-hash` and `config reconcile --dry-run`. Compare the incoming render
against the local result in a disposable copy if needed. A matching pin alone does
not prove the local override is still needed.

- Remove an obsolete override together with its pin.
- Prefer composing with `existingContent` when a local change can preserve the incoming
  render. Verify that both the inherited changes and the intentional local settings survive.
- Keep a pin where a full replacement still depends on the reviewed upstream template.
  Update it only after comparing the new input and output. Never bypass hash verification
  to apply an upgrade.

## Recent changes to review

Entries are newest first. Each entry names the first version that has the change and
tells you what to do about it.

- **after v0.7.5** - Replace operation `priority` with `dependsOn` only where
  another tool's `fix` or `lint` must finish first. Use tool keys from the same
  operation; do not convert the old priority list into a chain. Set
  `allowFailedDependencies: true` only if a tool can still run after a prerequisite
  fails, for example when a formatter can process the selected files. This does
  not override fail-fast. Raise `getMinVersion()` to the first core release that
  supports the operation dependency fields you use.
  See `datamitsu llms reference/configuration-api`.

- **after v0.7.3** - Use distinct repository file paths in `otherFileNameList`.
  Remove entries that name directories, contain the main file, or ambiguously
  alias it. Use the actual file names and avoid symlinked parent directories.

- **after v0.6.2** - Names such as `tool` and `tool.exe` cannot be linked in the same
  dependency `PATH` directory. Rename one app and update references.

- **after v0.6.2** - App keys cannot end with a dot. Windows can strip it when it
  creates a directory. Rename those keys and update their references.

- **after v0.6.2** - Single-file binary apps run under their app names inside a new
  store directory. Before upgrading the core, rebuild and re-pin OCI bundles used for
  offline provisioning. A full `store seed` or `store import` of a bundle built for the
  old layout fails with a rebuild message and writes nothing. Automatic pulls download
  those apps directly. See `datamitsu llms guides/binary-management`.

- **after v0.6.2** - Declare project-local skills and agent profiles under `ai`. Run
  `datamitsu init` to provision them. For sources, targets, and ownership rules, run
  `datamitsu llms reference/configuration-api`.

- **After v0.6.2:** Config serializers accept named formatting options. To share a
  style, pass the same options object to each managed file's serializer. See the Format
  Utilities section of the Configuration API reference. Existing calls do not need to
  change.

- **after v0.6.2** - The `datamitsu` and `datamitsu-fix` tool keys are reserved for
  built-in results. Rename any tool that uses either key and update its references,
  including `managedConfigs.*.tools`, `ejectConfigs`, `.datamitsuignore`, and `--tools`
  selectors. App keys are not affected. See
  `datamitsu llms reference/configuration-api`.

- **after v0.6.2** - Unknown tool names in `.datamitsuignore` now fail `lint` and
  `check`. When you remove or rename a tool, remove or update its references in
  `.datamitsuignore`, including any rules your wrapper generates. See the [Ignore Rules
  reference](/docs/reference/ignore-rules#linting). For the installed version, run
  `datamitsu llms reference/ignore-rules`.

- **after v0.5.3** - `.datamitsuignore` is root-only. A file below the git root no
  longer applies its rules. The core config-placement check reports that file (and any
  `datamitsu.config.*` or `.datamitsu/` below the root) as an error that fails `lint`
  and `check`. Move the rules from each nested file into the root file. Prefix relative
  globs with that file's directory. For example, change `*.go: tool` in
  `src/.datamitsuignore` to `src/*.go: tool`. A pattern with a `**/` prefix needs both
  `src/…` and `src/**/…` forms. See the [Ignore Rules
  reference](/docs/reference/ignore-rules#migrating-nested-rules). Then delete the
  nested files. A wrapper-generated root file is not affected.

- **after v0.5.3** - `apps.<name>.prepare` runs in a restricted provisioning subprocess.
  It cannot run datamitsu provisioning commands or clear the store recursively. Declare
  required tools and runtimes with `dependsOn` before the prepare step; do not try to
  provision them inside that step. Datamitsu stops and reaps the whole prepare process
  tree before it accepts output or publishes prepared state. A child that inherits
  output pipes cannot write late after preparation is reported complete. App installs
  without the completion marker are not ready and rebuild on use, including old
  markerless store entries. Runtime-owned cache variables are reserved by the core. Apps
  for a runtime receive manager-selected cache paths derived from that runtime's name
  and identity, overriding inherited values. The identity change rebuilds affected apps.
  Old store entries remain until `datamitsu store clear`; they are not migrated or
  removed per runtime.

- **after v0.5.3** - Managed content bundles are staged and atomically published only
  after all files and archives are complete and their readiness marker is written. Older
  markerless `{store}/.bundles/` entries are rebuilt once on the next provisioning
  attempt. No config change is needed. These static bundles are separate from OCI store
  layers.

- **after v0.5.3** - UV runtimes may declare `pythonDownloads`, a platform-keyed catalog
  of upstream CPython metadata with a mandatory canonical SHA-256 `hash` that replaces
  upstream `sha256`. Entries must be stable, default-GIL CPython and must match
  `pythonVersion` exactly. Generate pins with
  `datamitsu devtools pull-runtimes --runtime uv`. Do not copy unpinned metadata or add
  an invented fallback. An empty map remains loadable. However, provisioning CPython
  without a matching pinned host entry now fails with an actionable regeneration
  message. Updating entries changes uv runtime identity, so the affected interpreter
  data is rebuilt. Existing app environments may also rebuild when their runtime
  identity changes. Old store entries remain until `datamitsu store clear`.

- **after v0.5.3** - `datamitsu runtime list` inventories exact configured runtime names
  without installing them. `datamitsu runtime run <name> -- <args...>` runs only the
  configured Node, Bun, uv/CPython, Go, or JVM interpreter. Managed runtimes are
  provisioned automatically when needed. uv runs pinned CPython directly and does not
  resolve or install script/project dependencies. There is no default runtime or kind
  alias. pnpm is inventory-only because it is a package manager, not an interpreter. Bun
  may be run directly and also supports configured Bun apps. A child process receives
  the arguments after `--` unchanged.

- **after v0.5.3** - `datamitsu config reconcile --create-missing` creates only managed
  config files that are missing and never touches an existing file.
  `config reconcile --json` prints a machine-readable summary. `datamitsu init` records
  how the binary was invoked in `.datamitsu/launcher.json`, and `facts().binaryCommand`
  falls back to that value. Configurations that ship hooks (for example, a lefthook
  managed config) can add a `config reconcile --create-missing` step before their check
  command to provision newly added monorepo subprojects. Use `facts().binaryCommand` for
  the invocation so the hook runs datamitsu the way the project installed it.

- **after v0.5.2** - The final resolved configuration requires a top-level `version`: a
  nonempty, one-line label of at most 80 characters with no surrounding whitespace. It
  can be a package release version or a static label such as `core`; it does not need to
  be semver. The embedded default supplies `core`, inherited as a normal scalar. A layer
  that discards the input config must supply its own value. `getMinVersion()` remains
  the separate semver minimum core version.

- **after v0.5.1** - A name in a project layer's `ejectConfigs` that the configuration
  chain does not define is now a warning, not a load error. A project that pins your
  configuration must keep working when a release adds, renames, or drops a tool.
  `ejectConfigs` does not need coordination with the tools a layer defines. A configured
  name that owns no ejectable managed config still causes a load error.

- **after v0.5.1** - Config JS exposes `merge(base, overrides, ...)` for recursive,
  non-mutating settings merges. Later values win and arrays replace earlier arrays.
  Adopt it instead of local merge helpers once the consuming core includes it.
  `config reconcile --force` discards selected managed files' disk overrides while
  replaying every configuration layer, including project layers. It keeps tool scoping,
  dry-run, and chain-hash verification, and permits removal of customized internalized
  copies.

- **after v0.4.1** - Go apps may carry `files`/`archives` (the source-blob form). The
  module source is staged before the build, and the lock file must describe the shipped
  module itself: `packageName` points inside it. `go.sum` may be empty for a stdlib-only
  module. `config lockfile` generates the lock from the staged source (`go mod tidy`),
  never from a remote package with the same name.

- **after v0.4.1** - Tool operations accept `{bin:<alias>}` placeholders. The
  placeholder selects the exact executable of the operation app's direct dependency,
  bound under the edge's alias (binary, uv, and go targets). Datamitsu validates it at
  load time against the app's `dependsOn` edges.

- **after v0.4.1** - Apps declare a one-time preparation step: `apps.<name>.prepare`
  runs once after the app and its whole `dependsOn` closure are installed. It fills
  keyed, project-independent state that the app receives as `${APP_PREPARED}`.
  `dependsOn` entries may also be objects (`{ app, as }`) that bind a dependency under
  an alias for `${APP_BIN:<alias>}`. This resolves binary, uv, and Go targets. Raise
  `getMinVersion()` to at least the first version with these fields. An older core
  silently drops `prepare` and passes `${APP_PREPARED}` through as a literal string. A
  literal `{word:…}` in tool arguments is now a load error; previously it reached the
  tool unchanged. Quote it or use a supported placeholder.

- **after v0.4.0** - Hash pins are canonical `alg:value` digests:
  `"sha256:<64 lowercase hex>"` for every download pin (`hash`, `jarHash`, archive
  hashes, parser hashes), and `"xxh3:<32 lowercase hex>"` for `expectChainHash`. Bare
  hex values fail loading with an error that explains the format. The `hashType` field
  is gone; the digest contains the algorithm. Add the `sha256:` prefix to each existing
  pin; the values are otherwise unchanged. Hand-written `binaryApps.json` pin maps still
  accept loose input and normalize it on load.

- **after v0.4.0** - Release sources accept `downloadAuth: auto | required | none`
  (default `auto`). `tokenEnv` authorizes discovery independently. Datamitsu resolves
  download auth per asset. Public native assets keep anonymous URLs. GitLab package
  access follows package metadata, and unknown same-origin endpoints require an explicit
  policy. External origins never receive the source credential. Run `pull-releases`
  again once to regenerate entries from the initial multi-source implementation; their
  generation fingerprints are invalidated automatically. Changing `downloadAuth` also
  invalidates entries. Missing required tokens fail before download. Hashes remain
  mandatory. See `datamitsu llms reference/cli-commands`.

- **after v0.4.0** - The binary registry is `binaryApps.json`. Use
  `devtools pull-releases` with named `sources` for GitHub, GitLab, Gitea, or Forgejo.
  Replace `owner`/`repo` with `source`/`repository`; the old command and shape are
  removed. Download `auth` stores origin-scoped token environment-variable references,
  never token values. If SHA-256 is missing, downloading is refused. Checksum files need
  their own pinned SHA-256. See `datamitsu llms reference/cli-commands` for the contract
  and migration.

- **after v0.4.0** - `devtools pull-releases` accepts a strict top-level `platforms`
  list in its JSON manifest. The list filters available targets; it does not require
  every selected target in every app. Datamitsu saves removal of unselected binary
  records before pulling, even if a pull fails. Changing or removing the list changes
  `configHash` and reruns detection at the same tag. See
  `datamitsu llms reference/cli-commands` for supported identifiers.

- **after v0.3.1** - `lint --baseline` and `check --baseline` gate only on findings that
  the baseline does not hold. They never override a tool's exit code
  (`datamitsu llms guides/reports`). A configuration that does not need baselines is
  unchanged. For a project that adopts baselines, let a linter exit 0 on its findings
  (use its exit-zero argument in the operation's `args`) and gate with the operation's
  `failOn`, where the tool's parser module declares the severity contract.

- **after v0.3.1** - If no declared parser recognizes output, Datamitsu's built-in
  fallback reads it and tries standard formats
  (`datamitsu llms guides/architecture/parsers`). A tool without an `outputParser` that
  prints SARIF, Checkstyle, compiler lines, or a similar format now has findings. Those
  findings block its cached passes, and an `error` finding fails a run that the tool
  itself passed. Declare the format key for the tool
  (`datamitsu devtools parsers sniff <captured output>` names it), or use its own parser
  if one exists. A declared parser that recognizes nothing is now `parse-failed`. For a
  JSON or XML parser, this also applies when the tool exits 0 but prints no document in
  that format. Make sure the tool prints the format its parser reads. Every cache is
  cold once.

- **after v0.3.1** - The parser module name `embedded` is reserved for Datamitsu's
  built-in fallback. A `parsers` entry named `embedded`, or an `outputParser.module`
  that names it, fails loading (`datamitsu llms reference/configuration-api`). Rename
  the entry and the tools that name it.

- **after v0.3.1** - `outputParser.parser` accepts a format key - `sarif`,
  `codeclimate`, `eslint-json`, `json`, `checkstyle-xml`, `junit-xml`,
  `github-annotations`, `azure-logissue`, `msvc`, `gcc` - for a tool without its own
  parser that prints a standard format on request
  (`datamitsu llms reference/configuration-api`). To configure such a tool, pass its
  format flag and name the format: `ruff check --output-format sarif` as `sarif`,
  `shellcheck -f checkstyle` as `checkstyle-xml`, and `typos --format brief` as `gcc`.
  Keep a tool's own parser when one exists, because its format is richer. These keys
  come with the parser module released with this core (descriptor schema 3). Bump the
  `parsers` pin and check it with `datamitsu devtools parsers list`; the command then
  lists the format keys.

- **after v0.3.1** - `facts().ci` says which CI runs the job: `vendor` (`github`,
  `gitlab`, `azure`, `teamcity`, … or `generic`), `isCI`, `isPR`, `sha`, `ref`,
  `baseRef`, and `prNumber` (`datamitsu llms reference/configuration-api`). Branch on
  `facts().ci.isCI` instead of `facts().env.CI`, which Azure Pipelines and TeamCity do
  not set. A wrapper that forks `config.d.ts` must also declare `ci` on `Facts`.

- **after v0.3.1** - A tool operation takes `failOn` (`error` by default, `warning`,
  `info`, `hint`), the lowest level of parsed finding that fails the run, in addition to
  the tool's exit code. `--fail-on`/`DATAMITSU_FAIL_ON` raise it for one run
  (`datamitsu llms reference/configuration-api`). With the default, a tool that exits 0
  on a finding its parser reads as an error now fails the run (semgrep without
  `--error`, trivy without `--exit-code`). Pass the tool's own gate flag or accept the
  failure. Set `failOn` only when you want a stricter gate than the tool's own. A parser
  module older than descriptor schema 2 gates nothing. If the run requests a threshold
  from such a module, it warns once. The terminal shows findings at or above `failOn`
  and counts the rest. Every cache is cold once.

- **after v0.3.1** - A finding with no level printed by the tool is an error when the
  tool failed and a warning when it passed; it was always a warning before. The parser
  module released with this core (descriptor schema 2) sets levels only from what a tool
  printed, reports golangci-lint's linter as the rule, and adds rule URLs
  (`datamitsu llms guides/architecture/parsers`). Bump the `parsers` pin and check it
  with `datamitsu devtools parsers list`. A module with this contract shows a `levels`
  line per tool.

- **after v0.3.1** - Tools run by `fix`, `lint`, and `check` no longer see
  `GITHUB_ACTIONS`, AI agent markers, or `FORCE_COLOR`, and always get `NO_COLOR=1`.
  `CI` still passes through, and `exec` is unchanged
  (`datamitsu llms reference/tool-environment`). A tool that needs one of these
  variables names it in `inheritEnv`. You can remove an
  `env: { GITHUB_ACTIONS: "false" }` setting that was kept only to stop annotations.
  Every execution cache is cold once.

- **after v0.3.1** - A tool operation can name host variables in `inheritEnv`. The tool
  receives the host's value, and that value is part of the operation's cache identity
  (`datamitsu llms reference/configuration-api`). `NO_COLOR` is rejected in an
  operation's `env` and `inheritEnv`; remove it from any `env` setting.

- **after v0.3.1** - Datamitsu caches a lint pass only when the tool's `outputParser`
  ran and reported nothing, at any level. Files with findings from a tool that exits 0
  run again every time. A `parser` key that its module does not list, or a module that
  cannot be fetched, now warns once per run and leaves the tool's output unparsed and
  uncached. Check keys with `datamitsu devtools parsers list`. `--no-parse` only changes
  what a failure shows. Every execution cache is cold once. Before bumping a tool whose
  output is parsed, record the tool's fixture pair again
  (`datamitsu llms how-to/maintain-wrapper`).

- **after v0.3.1** - Usage errors exit 2, and `--fail-on-skip` exits 4; both previously
  exited 1. A failed tool still exits 1. `fix`, `lint`, and `check` accept
  `--fail-fast=false` (`DATAMITSU_FAIL_FAST=false`) to run every tool to the end. A CI
  step or script in the configuration's repository that expects exit 1 for a mistaken
  invocation or `--fail-on-skip` must now expect 2 or 4. CI runs
  `datamitsu lint --fail-fast=false`.

- **after v0.3.1** - Each `devtools pull-*` command that writes a file saves it after
  each entry that changes. A failed or interrupted run keeps entries it already pulled.
  `pull-runtimes` no longer discards successful runtimes when one fails, and it pulls
  pnpm first. The JVM runtime uses the previous Temurin feature release while the newest
  release has no build past the minimum release age. A GitHub release lookup reads
  beyond the first page of prereleases. Commit the successful part of a failed pull and
  rerun the rest.

- **after v0.3.1** - Each `devtools pull-*` command processes entries in alphabetical
  order with a `[n/N]` counter and writes the keys of every object in sorted order. The
  first pull after upgrading rewrites an existing registry in that order. Commit that
  diff on its own.

- **after v0.3.1** - Each `devtools pull-*` command retries transient failures and
  prints each retry. It reports every app or package that still failed and exits with
  status 1 if any failed. `pull-releases` no longer stops at a new app without a release
  old enough to meet the age limit; it records the failure and continues. With
  `--verify-extraction`, a platform whose asset cannot be downloaded fails the app
  instead of being dropped or passed to the next asset. Signature, certificate,
  provenance, and SBOM files are never candidates. Let CI fail on the exit code instead
  of searching the log. Run large pulls with `GITHUB_TOKEN` set. Rerun a failed pull:
  each `pull-*` command keeps the previous state of a failed entry.

- **after v0.3.1** - With `extractDir: true`, a binary app runs `binaryPath` inside the
  extracted directory instead of failing on the directory itself. It requires
  `binaryPath` and a tar or zip `contentType`. `devtools verify-all` checks that the
  path is executable. Set it for a tool that reads files beside its binary, such as
  protoc and its `include/`, after loading the registry, with the exact `binaryPath`
  (`bin/protoc`). `pull-releases` writes neither the flag nor a path that it could only
  guess. A guessed path that passes single-file verification fails a directory install.
  See `datamitsu llms guides/binary-management`.

- **after v0.3.1** - `devtools verify-all` and `pull-releases --verify-extraction` fail
  when `binaryPath` extracts something that is not an executable, such as a completion
  script. `pull-releases` keeps a manually fixed `binaryPath` when the asset's name does
  not change. It derives the next path from the entry for the same os/arch/libc, and
  detects builds named only `alpine`, `win64`, `win`, or `.exe`. It never records an
  illumos, Solaris, NetBSD, or Android build for Linux. It skips installers
  (`*-setup.exe`, `.msix`, `.dmg`) and prefers the asset named after the app when a
  release contains several programs. Set any failing `binaryPath` to the real binary.
  Remove hand-added or hand-corrected entries that the next `pull-releases` now detects.

- **after v0.3.1** - `datamitsu config lockfile` resolves transitive dependencies within
  the minimum release age. uv records the window in the lock, and a Go app fails on a
  module younger than that window. Existing locks still install. Regenerate them to
  apply the window to their dependencies.

- **after v0.3.1** - Managed configs can stay out of the repository. Mark configs that
  only their tool reads as `ejectable`, pass their path with `{managedConfig:<key>}`,
  and leave `ejectConfigs` to the projects.

- **after v0.3.1** - A configuration names itself with the top-level `name`, and an app
  can declare `officialUrl`. Set `name` in a wrapper. Set `officialUrl` only when the
  derived link is missing or wrong.

- **after v0.3.1** - Every native binary app in an app's `dependsOn` closure is on its
  `PATH` under its app name. An app that looks up a dependency on `PATH` no longer needs
  a `runtimeEnv` binding for it.

- **v0.3.0** - An app that runs another app declares it in `dependsOn`. Do this instead
  of using `required: true`, hand-written `--apps` lists, or a search of the store for
  the binary. `runtimeEnv` holds execution-only variables.

- **v0.3.0** - pnpm is a runtime of its own. A Node or Bun runtime names it with
  `pnpmRuntime`. Regenerate runtimes with `datamitsu devtools pull-runtimes`.

- **v0.3.0** - `setup` is gone. Managed files are written by `datamitsu config reconcile`.
