---
title: Configuration API
description: Complete reference for the datamitsu configuration API
---

# Configuration API

datamitsu uses JavaScript configuration files powered by the [goja](https://github.com/dop251/goja) JavaScript runtime. Configuration is defined in `datamitsu.config.js`, `datamitsu.config.mjs`, or `datamitsu.config.ts` at the selected repository root (Git, Git-backed Jujutsu, or Mercurial).

## Required Exports

Every config file must export:

- **`getMinVersion()`** — Returns a semver string specifying the minimum datamitsu version required. Checked before `getConfig()` is called. Configs without this function fail to load.
- **`getConfig(config)`** — Receives the previous layer's config and returns a new `Config` object.
- **`version`** — Required top-level configuration release label, validated after all layers resolve. It must be nonempty, one line, at most 80 characters, with no leading or trailing whitespace. It may be a package release version or a static label such as `core`; semver is not required. It is inherited as a scalar and may be overridden by later layers. It is independent of `getMinVersion()`, which names the minimum compatible datamitsu core version.
- **`getRemoteConfigs()`** _(optional)_ — Returns remote parent configs to load before this config.
- **`getBeforeConfigs()`** _(optional)_ — Returns local config files to load as under-layers, the config-declared equivalent of the `--before-config` flag. Honoured **only** in the auto-discovered config at the selected repository root, and **not evaluated** when a `--before-config` flag is passed (the flag wins).

```typescript
function getMinVersion(): string;
function getConfig(config: Config): Config;
function getRemoteConfigs(): Array<{ url: string; hash: string }>;
function getBeforeConfigs(): Array<{ path: string }>;
```

The special version `"dev"` (used when running from source) is treated as `v0.0.0`.

## Config Structure

The `getConfig()` function returns a `Config` object:

```typescript
interface Config {
  version: string;
  name?: string;
  apps?: BinManager.MapOfApps;
  runtimes?: BinManager.MapOfRuntimes;
  bundles?: Record<string, Bundle>;
  tools?: MapOfTools;
  parsers?: Record<string, Parser>;
  lsp?: Record<string, LspProxy | LspDerived>;
  projectTypes?: MapOfProjectTypes;
  managedConfigs?: MapOfManagedConfigs;
  ejectConfigs?: string[];
  initCommands?: MapOfInitCommands;
  ignoreRules?: string[];
  sharedStorage?: Record<string, string>;
  execution?: {
    widenTo?: Partial<Record<"fix" | "lint", "target" | "unit" | "repo">>;
  };
  oci?: OCIReference;
}
```

## Config Loading Order

Configuration is loaded in layers, each receiving the previous result as input:

```text

default (embedded config.js)
↓ [getRemoteConfigs() resolved depth-first, if exported]
--before-config flags (for wrappers/libraries)
↓ [getRemoteConfigs() resolved depth-first]
declared before-configs (auto config's getBeforeConfigs(), only when no --before-config flag)
↓ [getRemoteConfigs() resolved depth-first]
auto (datamitsu.config.{js,mjs,ts} at git root)
↓ [getRemoteConfigs() resolved depth-first]
--config flags (for CI/testing overrides)
↓
final Config

```

- Each source must export `getMinVersion()` — version is checked before `getConfig()` runs (fail-fast)
- Each source can export `getRemoteConfigs()` returning `Array<{url: string, hash: string}>` for recursive parent resolution. The `hash` is a SHA-256 digest — canonical form recommended; a bare or uppercase value is accepted and normalized there
- The auto git-root config can export `getBeforeConfigs()` returning `Array<{path: string}>` to load local files as under-layers (parity with `--before-config`). It is honoured only at the git-root layer and skipped entirely when a `--before-config` flag is present; relative paths resolve against the git-root config's directory, no hash is required (local files are not downloads)
- `ignoreRules` use append semantics across config layers
- Circular remote config dependencies are detected and produce an error

## Configuration Version (`version`)

Every resolved configuration requires a top-level version label. It must be
nonempty, one line, at most 80 characters, with no leading or trailing
whitespace. A package release version is suitable, but semver is not required:
a static label such as `core` is also valid. The embedded default supplies
`core`; a layer that discards the input config must supply its own value.

The field is inherited as a normal scalar and later layers may override it;
the loader validates only the final resolved value. This identifies the
configuration release, not a core compatibility declaration: `getMinVersion()`
independently returns the semver minimum datamitsu core version each source
requires. Existing configs without a version fail to load.

## Name (`name`)

How the configuration names itself wherever one is displayed — the inspector header, an exported
snapshot, a listing. It chains as a scalar: the last layer that sets it wins.

```javascript
export function getConfig(input) {
  return { ...input, name: "@acme/datamitsu-config" };
}
```

When no layer sets it, the name is `datamitsu.config`. A name is one line of at most 80 characters;
a blank string is a config error rather than a silent fallback, so a layer cannot half-clear it.
The field is display metadata: it never affects what is installed or executed.

## Apps (`apps`)

Apps define the tools datamitsu manages. The app kind is determined by which sub-object is present (`binary`, `bun`, `uv`, `node`, `jvm`, `go`, or `shell`).

### App Kinds

| Kind     | Sub-object | Description                                       |
| -------- | ---------- | ------------------------------------------------- |
| `binary` | `binary`   | Self-managed binaries downloaded from URLs        |
| `bun`    | `bun`      | npm packages installed and executed with Bun      |
| `uv`     | `uv`       | Python packages installed via managed UV runtime  |
| `node`   | `node`     | npm packages installed via managed Node.js + pnpm |
| `jvm`    | `jvm`      | Java applications executed via managed JDK        |
| `go`     | `go`       | Go tools built from source via managed Go SDK     |
| `shell`  | `shell`    | Shell commands with custom environment            |

### App Names

A key in `apps` must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`. That means no
spaces, no path separators, no leading `-`, and no trailing dot. Windows reserved
device names (`CON`, `PRN`, `AUX`, `NUL`, `COM1`–`COM9`, `LPT1`–`LPT9`) are rejected
even with an extension. Two names differing only by case, such as `Git` and
`git`, collide on case-insensitive file systems and are rejected.

The rule exists because an app name is not just a lookup key: it becomes a file
name in the store and, under [source mode](../guides/source-mode.md), a file name
in a directory placed on `PATH`.

This is a hard validation error on every command, not a warning and not
source-mode-specific: a config using a name outside this set fails to load.

### Common App Fields

All app kinds share metadata, environment, and version-check fields. The common
schema also exposes managed-content fields, but config validation accepts
`files`, `links`, and `archives` only on Bun, UV, Node, and Go apps (for a Go
app they carry the module source — the [source-blob form](#go-apps)).

```typescript
interface AppCommon {
  description?: string; // Human-readable text shown in app listings
  required?: boolean; // Whether the app is required for init
  lazy?: boolean; // Defer installation and link creation until first exec
  dependsOn?: AppDependency[]; // Apps that must be available when this app runs
  caches?: string[]; // Managed apps only: named isolated execution cache slots
  officialUrl?: string; // Where a person reads about this app (never fetched)
  files?: Record<string, string>; // Bun/UV/Node/Go only: filename → static content
  links?: Record<string, string>; // Bun/UV/Node/Go only: linkName → relativePath
  archives?: Record<string, ArchiveSpec>; // Bun/UV/Node/Go only: name → archive
  env?: Record<string, string>; // Install-time and run-time environment
  runtimeEnv?: Record<string, string>; // Execution-only environment (all app kinds)
  versionCheck?: {
    disabled?: boolean; // Skip version check in verify-all
    args?: string[]; // Override default ["--version"] args
  };
}
```

`lazy: true` keeps a user-invoked app out of `datamitsu init`; its environment
and `.datamitsu/` links are created on the first `datamitsu exec`. Apps consumed
by tools, hooks, or managed config files must remain eager (omit `lazy` or set
it to `false`). A selected app's dependencies are still installed even when
they are `lazy: true` or not `required`.

#### Where to read about an app (`officialUrl`)

`officialUrl` is a link for people: the app's documentation, its repository, its
package page. Nothing downloads it, runs it, or verifies it, and it takes no part
in an install. It must be an absolute `http` or `https` URL; validation checks
the shape and nothing else, because the URL is never fetched.

It inherits like any other scalar — a child layer overrides it, and removing it
uses the config's existing undefined semantics.

Leave it out and datamitsu derives one at config resolution from what the app
already declares. A derived link is reported as `officialUrl` alongside
`officialUrlDerived: true`, so `datamitsu config show`, the inspector dataset and
the inspector's app panel can tell a maintainer's choice from an address worked
out from a download URL:

| Declaration                                           | Derived link                           |
| ----------------------------------------------------- | -------------------------------------- |
| `binary` whose download URLs are on one forge         | that repository's page                 |
| `node` or `bun` with a package name                   | `https://www.npmjs.com/package/<name>` |
| `uv` with a package name                              | `https://pypi.org/project/<name>/`     |
| `go` with a module path                               | `https://pkg.go.dev/<module>`          |
| `jvm` with a Maven Central JAR URL                    | that artifact's Maven Central page     |
| `jvm` with a forge-hosted JAR URL                     | that repository's page                 |
| `shell`, or anything the rules above do not recognize | none                                   |

The forges whose release paths name a repository unambiguously are `github.com`,
`gitlab.com`, `codeberg.org` and `gitea.com`. A binary whose platforms point at
different repositories derives nothing: there is no single page to send a reader
to. There is no network lookup and no guessing — a shape the rules do not
recognize yields no link rather than one that might be wrong.

Set the field to point somewhere better than the default:

```javascript
apps: {
  eslint: {
    node: { packageName: "eslint", version: "9.0.0", binPath: "node_modules/.bin/eslint" },
    // Without this, the derived link is the npm page.
    officialUrl: "https://eslint.org/docs/latest/",
  },
}
```

#### App dependencies (`dependsOn`)

`dependsOn` names other apps that must be installed before this app runs.
Each entry is an app name or an object that also names the role under which
this app refers to the dependency in `${APP_BIN:<alias>}` bindings; the alias
defaults to the app name and must be unique among this app's direct
dependencies (case-insensitive).

```typescript
type AppDependency = string | { app: string; as?: string };
```

```javascript
const apps = {
  "doc-lint": {
    binary: docLintBinary,
    // "shellcheck" binds as "shellcheck"; jsonschema binds as "validator"
    dependsOn: ["shellcheck", { app: "jsonschema", as: "validator" }],
    runtimeEnv: { VALIDATOR_BIN: "${APP_BIN:validator}" },
  },
};
```

Provisioning expands selected roots to their transitive dependency closure,
installs dependencies before dependents, and deduplicates shared dependencies.
This applies to `init`, `install`, `exec`, planner tools (`check`, `lint`, `fix`),
LSP tools, and OCI seeding (`store seed --apps`). Init still selects its normal
roots; a dependency need not have `required: true` and cannot opt out with `lazy`.

Every name must exist in `apps`. Self-references, duplicate names in one list,
and cycles are validation errors; cycle errors show the dependency chain.
Aliases follow the app-name pattern (`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`), and
one edge per target app keeps the alias unambiguous. Shell apps may declare
dependencies but cannot be dependency targets, because core cannot install a
host PATH command.

A dependency is a run-time availability contract. Neither `dependsOn` nor
`runtimeEnv` changes the app's install identity: changing either does not
reinstall otherwise unchanged app contents. Execution caches include the full
config, so these changes still invalidate cached tool results.

**Dependencies on `PATH`.** When an app runs, every native binary app in its
`dependsOn` closure is on `PATH` under its app name, ahead of the inherited
`PATH` and behind the directories a runtime owns (a managed node's `bin/`), so
a dependency can never displace the app's own interpreter. A tool that looks a
helper up by name therefore finds the pinned one:

```javascript
const apps = {
  // a Dockerfile linter that runs ShellCheck by looking up `shellcheck` on PATH
  "dockerfile-lint": { binary: dockerfileLintBinary, dependsOn: ["shellcheck"] },
  shellcheck: { binary: shellcheckBinary },
};
```

Datamitsu links the executables under their app names in
`{store}/.dependency-path/<hash>/`. On Windows, it appends `.exe` if the name
does not already end in `.exe`, ignoring case. The directory key includes
the exact set of links, so a change selects a new directory without replacing
one a running process uses.

- The **whole closure** is linked, not only direct dependencies: a dependency
  invoked by name runs straight from the store, without a directory of its own,
  so it would otherwise miss its own helpers.
- Only **native binary, uv and Go** apps are linked on `PATH`: each has a single
  executable entry point a PATH entry can carry. Node and Bun apps need a
  launcher, so they are not PATH-linked. JVM apps also need a launcher, which
  is not supported for them; shell apps resolve through the inherited `PATH`.
- Config validation rejects names that map to the same Windows filename in one
  dependency closure, even when validation runs on another OS. For example,
  `tool` and `tool.exe` can belong to separate dependency directories, but not
  to the same one. Rename one app and update its references to resolve such a
  conflict. `${APP_BIN:...}` aliases do not change PATH filenames.
- A dependency called by name runs with the calling app's environment; its own
  `env` and `runtimeEnv` apply only when datamitsu runs it directly.
- A tool operation's own `env` is applied last and can still override `PATH`.
- On Windows the entries are symbolic links where the account may create them
  (Developer Mode or elevation) and hard links otherwise.
- In source mode the directory is a health path of the app's shim: if it is
  missing (for example after `datamitsu store clear`), the shim repairs it
  through an install instead of running a tool that cannot find its helpers.
  A repair adds the missing entries in place and never replaces the directory,
  since a running tool may still be using it.

#### Custom environment variables (`env`)

The optional `env` field applies to **every** app kind (binary, bun, uv, node,
jvm, go, shell). It is injected both at **install time** (for the bun/uv/node/go
dependency-install phase) and at **run time** (every app type).

Values support placeholder expansion, performed in Go and never written into the
committed config:

- `${STORE}` → the shared datamitsu store path (cleaned by `datamitsu store clear`).
- `${APP_DIR}` → this app's install directory (per-app, config-hashed).
- `${APP_BIN:<name>}` is available only in `runtimeEnv`, as described below.

**Precedence:** any key the runtime itself sets for the app wins. A user
config can never relocate the pnpm store, uv cache, `GOPATH`, etc. Variables
merely inherited from the calling environment are not protected: an `env` or
`runtimeEnv` key replaces the inherited value.

`PATH` is rejected in both `env` and `runtimeEnv`, in any letter case. Values
are not expanded against the inherited environment, so a `PATH` entry would
replace the inherited `PATH` wholesale. To put a binary on `PATH`, list it in
`dependsOn` (see above).

```javascript
const apps = {
  slidev: {
    node: {
      packageName: "@slidev/cli",
      // ...
    },
    // Redirect playwright to download browsers into the datamitsu store
    env: { PLAYWRIGHT_BROWSERS_PATH: "${STORE}/.playwright/browsers" },
  },
};
```

> **Migration (alpha breaking change):** `env` was previously a field on
> `AppConfigShell` (`shell.env`). It has moved to the top-level `env` field
> shared by all app kinds. Move any `shell: { env: {...} }` up one level to
> `env: {...}` on the app.

#### Execution-only environment (`runtimeEnv`)

Use `runtimeEnv` for values needed when the app executes, including version
checks, shims, `exec`, planner tools, and LSP tools. Installers never receive it.
As with `env`, keys the runtime sets for the app win, inherited values do not,
and `PATH` is rejected. A key present in both `env` and `runtimeEnv` on the same
app is a validation error.

Values support `${STORE}` and `${APP_DIR}`, plus `${APP_BIN:<alias>}`: the exact
executable path of a binary, uv, Go, Node or Bun app. Runtime apps use a native
launcher that preserves their command, arguments and environment. The launcher
holds one open executable descriptor for its process lifetime and streams
identity from that exact file. It publishes a verified hard link to the same
inode, or copies from the captured descriptor, so a replaced source cannot
silently substitute different bytes. Launcher records are mode `0640`; the
store group is trusted because their environment may contain sensitive values.
The target must be in this app's **direct** `dependsOn` list (by name or alias).
A transitive edge alone is insufficient. JVM and shell apps remain unsupported
binding targets.

When the app declares a `prepare` step, `runtimeEnv` also supports
`${APP_PREPARED}`: the app's prepared-state directory
(`{store}/.prepared/<app>/<key>/out`), the same tree the step filled. Subpaths
are allowed (`${APP_PREPARED}/browsers`). Using it without a declared step, or
in `env` (which installers see), is a validation error.

```javascript
runtimeEnv: {
  UPSTREAM: "${APP_BIN:dm-internal-lefthook-upstream}",
  DATA_DIR: "${APP_DIR}/data",
}
```

Bindings remain symbolic in the evaluated-config cache. Resolution computes
paths without downloading, installing, or spawning a process; an unresolved
target or an unsupported platform is an error. `${APP_DIR}` keeps its existing
best-effort behavior when an app has no managed install directory. `dependsOn`
and `runtimeEnv` do not change install identity, but they invalidate execution
caches as part of the full config. Prepared-state keys additionally include
the alias-to-app mappings and effective `env` and `runtimeEnv` launcher inputs
for Node and Bun dependencies in the dependency closure, so changes to those
inputs trigger preparation; the prepared app's own `runtimeEnv` is not part of
its prepared-state identity.

Managed apps declare named isolated cache slots with `caches`. The default slot
is implicit and selected by `{toolCache}`; `{toolCache:name}` selects a named
slot. For example:

```javascript
caches: ["providers"],
runtimeEnv: { CACHE_DIR: "{toolCache:providers}" },
```

Slots are siblings beneath the existing checkout/app/install-identity cache
parent. Names match `[a-z_]{1,255}`. Windows device names and `default` are
reserved; duplicate declarations and unknown references are errors. Named slots are created before
execution, including through source-mode shims; default is created only when
referenced. Read-only resolution does not create slots. Cache declarations are
execution-only and do not affect install identity. Normal `cache clear` still
removes the parent recursively without changing the store. Shell apps cannot
declare app cache slots. This is not a sandbox for app writes or arbitrary
`initCommands`.

Empty or unterminated `${APP_BIN:...}` bindings and unknown colon forms such as
`${FOO:bar}` are validation errors in `runtimeEnv` values. `${APP_BIN` in app
`env` values is rejected with a message directing you to `runtimeEnv`. Other
config data and environment keys are not APP_BIN expansion sites; documentation
or file contents can contain the literal syntax.

See [Wrapping a private binary](../how-to/maintain-wrapper.md#wrapping-a-private-binary)
for a complete binding example and the source-farm repair contract.

#### One-time preparation step (`prepare`)

`prepare` declares a step that runs **once**, after the app and its whole
`dependsOn` closure are installed, to fill the app's prepared state: data the
app would otherwise download lazily at first run — a schema catalog, a browser,
a compiled artifact. Run time exposes the result as `${APP_PREPARED}`.

```typescript
interface AppPrepare {
  args: string[]; // required, may be empty
  env?: Record<string, string>;
  binPath?: string; // another executable of this app's own install
  network: boolean; // required
  path?: "declared" | "inherit"; // default "declared"
}
```

The step is the app's own executable run directly, without a shell. The
prepared state lives in `{store}/.prepared/<app>/<key>/out`, keyed by the app
identity, its dependency closure, and the step description — a new dependency
version or a changed argument list prepares a new state, and identical
configurations share one. The state is project-independent: it is shared by
every project of the user and ships in OCI bundles.

The step writes into a private staging directory. Datamitsu waits for the prepare process tree to stop and be reaped before accepting its output or atomically publishing the prepared state; an installer descendant that inherited output pipes cannot publish late writes after preparation is reported complete.

**Placeholders.** `args` and `env` accept `${APP_PREPARED}` (the directory the
step fills), `${APP_DIR}`, and `${APP_BIN:<alias>}` (a direct dependency).
`${STORE}` and every project-bound tool placeholder (`{root}`, `{cwd}`,
`{file}`, `{files}`, `{target}`, `{toolCache}`) are validation errors: the
prepared state cannot depend on a project. Everything the step needs must be
spelled out explicitly — the inherited environment is available for proxies
and credentials, but it is not part of the key, so a step that reads a
behavior-changing variable from it may produce different states on different
machines. Neutralize such variables with explicit arguments.

**Network and offline.** `network` is required. Under `DATAMITSU_OFFLINE`, an
unprepared step that needs the network is refused before the process starts.

**PATH.** `path: "declared"` (default) limits the step to the runtime's own
directories and the binaries of its dependency closure — nothing from the host.
Use `"inherit"` when the step genuinely needs host utilities; the choice is
part of the key.

**Isolation.** `PATH`, `TMPDIR`, `TEMP`, `TMP`, `XDG_CACHE_HOME`,
`XDG_DATA_HOME` and `XDG_STATE_HOME` are rejected in `prepare.env`: datamitsu
points them at throwaway directories inside the step layout. `XDG_CONFIG_HOME`
and `HOME` stay available — tools read registry credentials through them.

**Version requirement.** A config layer using `prepare`, object
`dependsOn` edges or `${APP_PREPARED}` must raise its `getMinVersion()`:
an older core silently drops the field and hands the app a literal
`${APP_PREPARED}`. Datamitsu warns when it sees the construction without the
matching minimum version.

### Binary Apps

Binary apps download platform-specific executables with hash verification.

```javascript
const apps = {
  "golangci-lint": {
    binary: {
      version: "2.1.0",
      binaries: {
        linux: {
          amd64: {
            glibc: {
              url: "https://github.com/golangci/golangci-lint/releases/download/v2.1.0/golangci-lint-2.1.0-linux-amd64.tar.gz",
              hash: "sha256:abc123...", // canonical SHA-256 digest (mandatory)
              contentType: "tar.gz",
              binaryPath: "golangci-lint-2.1.0-linux-amd64/golangci-lint",
            },
          },
        },
        darwin: {
          arm64: {
            unknown: {
              url: "https://github.com/golangci/golangci-lint/releases/download/v2.1.0/golangci-lint-2.1.0-darwin-arm64.tar.gz",
              hash: "sha256:def456...",
              contentType: "tar.gz",
              binaryPath: "golangci-lint-2.1.0-darwin-arm64/golangci-lint",
            },
          },
        },
      },
    },
  },
};
```

**Binary-specific fields:**

```typescript
interface AppConfigBinary {
  version?: string;
  binaries: Partial<
    Record<OsType, Partial<Record<ArchType, Partial<Record<LibcType, BinaryOsArchInfo>>>>>
  >;
}

interface BinaryOsArchInfo {
  url: string;
  hash: string; // Canonical SHA-256 digest "sha256:<64 lowercase hex>" (mandatory)
  contentType: BinContentType;
  binaryPath?: string; // Path to binary within archive; with extractDir, the command inside the directory (required)
  extractDir?: boolean; // Extract entire archive to directory and run binaryPath inside it (tar or zip only)
}
```

The `binaries` map uses a three-level nested structure: `os → arch → libc → BinaryOsArchInfo`. Linux platforms use `"glibc"` or `"musl"` as the libc key; non-Linux platforms use `"unknown"`.

**Supported platforms:** `darwin/amd64/unknown`, `darwin/arm64/unknown`, `linux/amd64/glibc`, `linux/amd64/musl`, `linux/arm64/glibc`, `linux/arm64/musl`, `freebsd/amd64/unknown`, `openbsd/amd64/unknown`, `windows/amd64/unknown`, `windows/arm64/unknown`

**Supported archive types:** `tar.gz`, `tar.xz`, `tar.bz2`, `tar.zst`, `tar`, `zip`, `gz`, `bz2`, `xz`, `zst`, `binary`

**How `binaryPath` selects an archive entry:** an entry whose path equals `binaryPath` wins, then one whose path ends in `/<binaryPath>`, then one with the same file name. Among entries that match equally well, an executable entry beats a plain file, and an entry in a `bin/` directory beats one elsewhere; only then does archive order decide. A bare `binaryPath: "buf"` therefore extracts `buf/bin/buf`, not `buf/etc/bash_completion.d/buf`. Prefer the full path all the same: it leaves nothing to choose.

### UV Apps (Python)

UV apps install Python packages in isolated environments using the managed UV runtime.

```javascript
const apps = {
  yamllint: {
    uv: {
      packageName: "yamllint",
      version: "1.35.1",
      requiresPython: ">=3.12", // optional, defaults to ">=3.12"
      lockFile: "br:...", // brotli-compressed lock file (required)
      runtime: "uv-default", // optional runtime override
    },
  },
};
```

**UV-specific fields:**

```typescript
interface AppConfigUV {
  packageName: string;
  version: string;
  requiresPython?: string; // Defaults to ">=3.12"
  dependencies?: Record<string, string>; // Exact additional PyPI requirements
  lockFile: string; // Brotli-compressed with "br:" prefix (required)
  runtime?: string; // Runtime name override
}
```

UV apps may also declare exact package requirements that the generated application
does not provide itself:

```javascript
uv: {
  packageName: "wrapper",
  version: "1.2.3",
  dependencies: { jsonschema: "4.26.0" },
  lockFile: "br:...", // regenerate with `datamitsu config lockfile <app>`
}
```

These entries are pinned requirement strings, included when the locked environment
is resolved. Keep them aligned with the app's `lockFile`; changing a requirement
requires regenerating that lock file.

### Bun Apps

Bun apps install npm packages with pnpm and execute their JavaScript entrypoint with the managed Bun runtime. pnpm runs as a native binary and its lifecycle scripts reach Bun through a `node` alias, so a Bun app does not require a Node runtime for installation.

```javascript
const apps = {
  eslint: {
    bun: {
      packageName: "eslint",
      version: "10.9.0",
      binPath: "node_modules/eslint/bin/eslint.js",
      dependencies: {
        typescript: "6.0.2",
      },
      lockFile: "br:...", // brotli-compressed pnpm-lock.yaml (required)
      runtime: "bun-default", // optional runtime override
    },
  },
};
```

```typescript
interface AppConfigBun {
  binPath: string; // JavaScript entrypoint; node_modules/.bin shims are rejected
  packageName: string;
  version: string;
  lockFile: string; // pnpm-lock.yaml, optionally compressed with "br:" (required)
  dependencies?: Record<string, string>;
  runtime?: string; // Runtime name override
}
```

Installs run the pinned native `pnpm install --frozen-lockfile` with the same hardened `pnpm-workspace.yaml` policy as Node apps. Execution uses `bun run --bun --no-install <binPath>` so Node-shebang commands stay on the selected Bun runtime and Bun cannot fetch dependencies on first run.

### Node Apps (Node.js/npm)

Node apps install npm packages using the managed Node.js runtime and pnpm.

```javascript
const apps = {
  eslint: {
    node: {
      packageName: "eslint",
      version: "9.27.0",
      binPath: "node_modules/.bin/eslint",
      dependencies: {
        "typescript-eslint": "^8.32.0",
        "@eslint/js": "^9.27.0",
      },
      lockFile: "br:...", // brotli-compressed lock file (required)
      runtime: "node-default", // optional runtime override
    },
    links: {
      "eslint-config": "dist/eslint.config.js",
    },
  },
};
```

**Node-specific fields:**

```typescript
interface AppConfigNode {
  binPath: string; // Path to binary (e.g., "node_modules/.bin/eslint")
  packageName: string;
  version: string;
  lockFile: string; // Brotli-compressed with "br:" prefix (required)
  dependencies?: Record<string, string>;
  runtime?: string; // Runtime name override
}
```

### JVM Apps (Java)

JVM apps download JAR files and execute them via a managed JDK.

```javascript
const apps = {
  "openapi-generator-cli": {
    jvm: {
      version: "7.12.0",
      jarUrl:
        "https://repo1.maven.org/maven2/org/openapitools/openapi-generator-cli/7.12.0/openapi-generator-cli-7.12.0.jar",
      jarHash: "sha256:abc123...", // canonical SHA-256 digest (mandatory)
      runtime: "jvm-default",
    },
  },
};
```

**JVM-specific fields:**

```typescript
interface AppConfigJVM {
  version: string;
  jarUrl: string;
  jarHash: string; // Canonical SHA-256 digest "sha256:<64 lowercase hex>" (mandatory)
  mainClass?: string; // When set, uses java -cp instead of java -jar
  runtime?: string; // Runtime name override
}
```

### Go Apps

Go apps build a command-line tool from source using the managed Go SDK. The lock file carries both `go.mod` and `go.sum` so the build is reproducible and hash-verified.

```javascript
const apps = {
  govulncheck: {
    go: {
      packageName: "golang.org/x/vuln/cmd/govulncheck",
      version: "v1.3.0",
      lockFile: "br:...", // brotli-compressed lock file (required)
      runtime: "go-default", // optional runtime override
    },
  },
};
```

**Go-specific fields:**

```typescript
interface AppConfigGo {
  packageName: string; // Go import path, e.g. "golang.org/x/vuln/cmd/govulncheck"
  version: string; // Module version query, e.g. "v1.3.0"
  lockFile: string; // Brotli-compressed JSON {"mod","sum"} with "br:" prefix (required)
  runtime?: string; // Runtime name override
}
```

The tool is built with `go build -trimpath -mod=readonly` in an isolated, hardened environment. See the [Supply Chain Security](../guides/supply-chain-security.md#go-go-apps) guide for the full defense model.

**Shipping your own program as a source blob.** A Go app may carry its module source in `files`/`archives` (the same inline/external [archive form](#archives) other app kinds use). The source is staged into the app directory before the build, the lock file's `go.mod`/`go.sum` overwrite any files of the same name, and `packageName` points at the package **inside** the shipped module:

```javascript
const apps = {
  "my-gen": {
    go: {
      packageName: "example.com/mygen/cmd/mygen", // package inside the shipped module
      version: "v0.1.0",
      lockFile: "br:...", // go.mod + go.sum of the shipped module itself
    },
    archives: { main: { inline: "tar.br:..." } }, // the module source
  },
};
```

The lock file must describe the shipped module (generate it with `datamitsu config lockfile`, which stages the source and runs `go mod tidy` against **its** `go.mod`), so the build compiles the blob, never a remote package that happens to share the name. The archive content folds into the app's install identity — new source means a new install path. A module on the standard library alone legitimately has an **empty `go.sum`**; a module that imports something without a checksum entry still fails the `-mod=readonly` build.

### Shell Apps

Shell apps wrap system commands. Set environment variables through the shared
top-level [`env` field](#custom-environment-variables-env).

```javascript
const apps = {
  "my-script": {
    shell: {
      name: "bash",
      args: ["-c", "echo hello"],
    },
    env: { MY_VAR: "value" },
  },
};
```

**Shell-specific fields:**

```typescript
interface AppConfigShell {
  name: string; // Command name
  args?: string[]; // Default arguments
}
```

## Bundles (`bundles`)

Bundles store static content (files, archives) in a hash-keyed directory in the
global store and expose it through `.datamitsu/` symlinks. Unlike apps, bundles
are not executable.

```typescript
interface Bundle {
  version?: string;
  files?: Record<string, string>;
  archives?: Record<string, ArchiveSpec>;
  links?: Record<string, string>;
}
```

| Field      | Type                          | Description                                             |
| ---------- | ----------------------------- | ------------------------------------------------------- |
| `version`  | `string`                      | Version identifier (changes trigger cache invalidation) |
| `files`    | `Record<string, string>`      | Filename to content mapping                             |
| `archives` | `Record<string, ArchiveSpec>` | Named archives (inline or external)                     |
| `links`    | `Record<string, string>`      | Link name to relative path in install dir               |

A bundle must have at least `files` or `archives`. Link names must be unique across both apps and bundles.

Link values can point to files or directories within the install dir. Use `"."` to link to the entire bundle directory.

**Example:**

```javascript
const bundles = {
  "agent-skills": {
    version: "1.0",
    files: {
      "agents.md": "# Agent instructions...",
      "skills/search.md": "# Search skill...",
    },
    links: {
      "agent-skills-dir": ".", // link to entire bundle directory
      "agents-md": "agents.md", // link to a single file
    },
  },
};
```

Install path: `{store}/.bundles/{name}/{hash}/`

See [Managed Content (Bundles)](../guides/managed-content.md) for a full guide.

## Runtimes (`runtimes`)

Runtimes define how language-specific package managers are provisioned.

```typescript
interface RuntimeConfig {
  kind: "bun" | "node" | "uv" | "jvm" | "go" | "pnpm";
  mode: "managed" | "system";
  managed?: RuntimeConfigManaged; // Required for managed mode
  system?: RuntimeConfigSystem; // For system mode
  bun?: RuntimeConfigBun; // Required when kind is "bun"
  node?: RuntimeConfigNode; // Required when kind is "node"
  uv?: RuntimeConfigUV; // When kind is "uv"
  jvm?: RuntimeConfigJVM; // Required when kind is "jvm"
  go?: RuntimeConfigGo; // Required when kind is "go"
  pnpm?: RuntimeConfigPNPM; // Required when kind is "pnpm" (managed mode)
}
```

### Managed Mode

In managed mode, datamitsu downloads the runtime binary itself:

```javascript
const runtimes = {
  "node-default": {
    kind: "node",
    mode: "managed",
    managed: {
      binaries: {
        linux: {
          amd64: {
            glibc: {
              url: "https://nodejs.org/dist/v26.2.0/node-v26.2.0-linux-x64.tar.xz",
              hash: "sha256:abc123...", // canonical SHA-256 digest (mandatory)
              contentType: "tar.xz",
              binaryPath: "node-v26.2.0-linux-x64/bin/node",
              extractDir: true,
            },
          },
        },
        // ... other platforms
      },
    },
    node: {
      nodeVersion: "26.2.0",
      pnpmRuntime: "pnpm", // the runtime below installs this runtime's apps
    },
  },
  pnpm: {
    kind: "pnpm",
    mode: "managed",
    managed: {
      binaries: {
        linux: {
          amd64: {
            glibc: {
              url: "https://github.com/pnpm/pnpm/releases/download/v12.4.1/pnpm-linux-x64.tar.gz",
              hash: "sha256:def456...", // canonical SHA-256 digest (mandatory)
              contentType: "tar.gz",
              binaryPath: "pnpm",
              extractDir: true,
            },
          },
        },
        // ... other platforms
      },
    },
    pnpm: {
      pnpmVersion: "12.4.1",
    },
  },
};
```

### System Mode

In system mode, the runtime uses the system-installed version:

```javascript
const runtimes = {
  "uv-system": {
    kind: "uv",
    mode: "system",
    system: {
      command: "uv",
      systemVersion: "1.0", // Bump to invalidate cache
    },
    uv: {
      pythonVersion: "3.15.2", // exact major.minor.patch
      pythonDownloads: {/* generated pinned catalog entries */},
    },
  },
};
```

### Runtime Kind Configuration

**Bun Runtime:**

```typescript
interface RuntimeConfigBun {
  bunVersion: string; // e.g., "1.4.1"
  pnpmRuntime: string; // name of a runtime of kind "pnpm" (required)
}
```

**Node Runtime:**

```typescript
interface RuntimeConfigNode {
  nodeVersion: string; // e.g., "26.2.0"
  pnpmRuntime: string; // name of a runtime of kind "pnpm" (required)
}
```

**pnpm Runtime:**

```typescript
interface RuntimeConfigPNPM {
  pnpmVersion: string; // e.g., "12.4.1" (optional in system mode)
}
```

pnpm 12 ships no JavaScript implementation, so pnpm is a runtime of its own: its per-platform native archives live in the pnpm runtime's `managed.binaries`, with the same shape and validation rules as any managed runtime, and `datamitsu devtools pull-runtimes` fills them from the pnpm GitHub release. Node and Bun runtimes name it with `pnpmRuntime`, which must reference a runtime of kind `pnpm`; an app cannot select a pnpm runtime as its own. The earlier `pnpmVersion` and `pnpmHash` fields on Node and Bun runtimes were removed: a runtime that still pins pnpm that way fails to load (it has no `pnpmRuntime`) until it is regenerated.

**UV Runtime:**

```typescript
interface RuntimeConfigUV {
  pythonVersion?: string; // exact CPython version, e.g. "3.14.3"
  pythonDownloads?: Record<string, PythonDownload>;
}

interface PythonDownload {
  name: "cpython";
  arch: { family: string; variant: string };
  os: string;
  libc: string;
  major: number;
  minor: number;
  patch: number;
  prerelease: string;
  url: string;
  variant: string;
  build: string;
  hash: string; // mandatory canonical SHA-256 digest
}
```

`pythonDownloads` is the uv-managed CPython download catalog, keyed by upstream catalog platform keys. Each entry preserves the upstream catalog fields and replaces its `sha256` field with a mandatory canonical `hash` (`sha256:<64 lowercase hex>`). Catalog entries must describe stable, default-GIL CPython builds: `name` is `cpython`, `prerelease`, `variant`, and `arch.variant` are empty, and `major.minor.patch` exactly matches `pythonVersion`. The URL and hash are validated before any download. An empty or omitted map remains valid configuration, but an operation that needs managed CPython then fails with an actionable message to regenerate it using `datamitsu devtools pull-runtimes --runtime uv`; it does not fall back to an unpinned catalog. Generate or update the map with `datamitsu devtools pull-runtimes`, rather than writing upstream hashes by hand.
When `pythonDownloads` is nonempty, `pythonVersion` must be set and must have an exact `major.minor.patch` form for CPython acquisition.

The selected catalog entry is part of the uv runtime identity, so changing its URL, hash or build selects separate runtime data. uv's managed Python install directory and its readiness record live inside that runtime's `.runtime-data/<runtime-name>/<identity>/python` tree; the record is written only after the interpreter is validated. A private, one-entry catalog is used for installation and lookup, so runtime provisioning does not consult a remote catalog at execution time.

**JVM Runtime:**

```typescript
interface RuntimeConfigJVM {
  javaVersion: string; // e.g., "25"
}
```

**Go Runtime:**

```typescript
interface RuntimeConfigGo {
  goVersion: string; // Go SDK version to build with, e.g., "1.26.3"
}
```

## Tools (`tools`)

Tools define fix and lint operations that datamitsu executes.

The `datamitsu` and `datamitsu-fix` keys in `tools` are reserved for built-in
results. Rename any configured tool using either key and update its references.
App keys are unaffected. To export an older report containing an eligible
configured tool with either reserved key to SARIF, rename the tool and rerun
the check.

```typescript
interface Tool {
  name: string;
  operations: Partial<Record<"fix" | "lint", ToolOperation>>;
  outputParser?: { module: string; parser: string }; // module = parsers entry; parser = dispatch key
  projectTypes?: string[]; // Restrict to specific project types
  skip?: boolean; // Report as skipped and never run (instead of omitting the tool)
  skipReason?: string; // Human-readable reason shown in the skipped report
}

interface ToolOperation {
  app: string; // App name from apps
  args: string[]; // Supports template placeholders ({file}, {files}, {root}, {cwd}, {toolCache}, {managedConfig:<key>})
  globs?: string[]; // File patterns (doublestar syntax; `!` negation not supported). Omit to match all discovered files.
  excludeGlobs?: string[]; // Patterns removed from the matched set (doublestar syntax)
  scope: "repository" | "per-project" | "per-file";
  arity?: "many" | "one" | "dir" | "none"; // argv path shape; inferred, assert-only
  granularity?: "file" | "unit" | "repo"; // smallest complete input set; inferred
  priority?: number; // Execution order (lower = first, default: 0)
  cache?: boolean; // Disable file/unit caching, or opt a repo verdict in
  invalidateOn?: string[]; // Additional unit/repo verdict inputs
  env?: Record<string, string>; // Extra environment variables; values support {root}, {cwd}, {toolCache}, {managedConfig:<key>}
  inheritEnv?: string[]; // Host variables handed to the tool with the host's value, even stripped ones
  failOn?: "error" | "warning" | "info" | "hint"; // Lowest finding level that fails the run (default: "error")
  input?: "file" | "stdin"; // How file content reaches the tool (default: "file")
  output?: "inplace" | "stdout"; // How the result is captured (default: "inplace")
  lsp?: boolean; // false keeps the operation out of the language server (format on save)
}
```

**Example:**

```javascript
const toolsConfig = {
  prettier: {
    name: "prettier",
    operations: {
      fix: {
        app: "prettier",
        args: ["--write", "{files}"],
        globs: ["**/*.{js,ts,jsx,tsx,json,md,yaml,yml}"],
        scope: "per-project",
      },
      lint: {
        app: "prettier",
        args: ["--check", "{files}"],
        globs: ["**/*.{js,ts,jsx,tsx,json,md,yaml,yml}"],
        scope: "per-project",
      },
    },
    projectTypes: ["typescript", "javascript"],
  },
};
```

### Scope Types

| Scope         | Description                                  | Working Directory        |
| ------------- | -------------------------------------------- | ------------------------ |
| `repository`  | Runs once for the entire selected repository | Selected repository root |
| `per-project` | Runs once per detected project               | Project root             |
| `per-file`    | Runs once per matched file                   | Project root             |

See [Template Placeholders](./template-placeholders.md) for the `{file}`, `{files}`, `{target}`, `{root}`, `{cwd}`, and `{toolCache}` placeholders available in `args` (and `{root}`, `{cwd}`, `{toolCache}` in `env`). Unknown placeholders fail config loading rather than being passed through to the tool.

`scope` says where the process starts. Two other properties say what it needs and
what it can be given, and both are inferred — a tool usually declares neither.

### Granularity

`granularity` is the smallest set of files on which an operation's verdict is
complete. It decides whether datamitsu may honour a narrowed request, and whether
a result can be cached per file.

| Value  | Meaning                                   | Example            |
| ------ | ----------------------------------------- | ------------------ |
| `file` | Any subset of files is a complete input   | prettier, shfmt    |
| `unit` | Valid only over a whole project or module | tsc, golangci-lint |
| `repo` | Valid only over the whole repository      | syncpack, knip     |

Inferred when omitted:

```
scope: "per-file"                              -> file
scope: "repository" with {file} or {files}     -> file
scope: "repository" otherwise                  -> repo
scope: "per-project"                           -> unit
```

Note the last line: a per-project operation is `unit` **regardless of its
arguments**. A type checker and a formatter can carry byte-identical `args` while
one's answer depends on its siblings and the other's does not, and no inspection
of the command line can tell them apart. The default therefore errs towards
`unit`, where being wrong costs a cache entry rather than a wrong answer.

Declaring `granularity: "file"` is a speed decision — it puts the operation back
on the per-file cache — and is only correct when a file's result cannot depend on
its neighbours. datamitsu rejects it when the file list never reaches the tool,
since such an operation cannot have a per-file verdict at all.

An explicitly declared `granularity: "unit"` on a per-project operation with
`{file}` or `{files}` requests the complete eligible file set owned by that
project. A source selection widens to that set when the policy allows it;
`--widen-to=target` reports the operation as not narrowable. Nested projects
keep their own input sets and configurations. The complete input vector is
part of the unit verdict identity, so changing project ownership cannot reuse
a pass for a different set of source files. Inferred unit granularity retains
the existing narrowed-argv behavior; declare the full-input contract explicitly
for analyses whose findings depend on callers and sibling modules.

Declaring `unit` or `repo` is otherwise safe: it can only cause more work. The
one rejected combination is `scope: "repository"` with `granularity: "unit"` — a
repository-scoped operation starts one process at the git root and is never split
per unit, so its verdict covers the repository whatever it declares. Use
`scope: "per-project"` for a unit-complete verdict.

### Caching

Caching follows the operation's granularity:

| Granularity | Default                       | What a successful entry means                         |
| ----------- | ----------------------------- | ----------------------------------------------------- |
| `file`      | Enabled unless `cache: false` | This tool passed for this exact file content          |
| `unit`      | Enabled unless `cache: false` | This tool passed for every member and guard in a unit |
| `repo`      | Disabled unless `cache: true` | This tool passed for the whole tracked repository     |

A unit or repository verdict is stored only after a successful run with
complete coverage. Its input hash includes every member of the unit plus
ancestor marker/config/lock files, existing absolute file arguments, and paths
listed in `invalidateOn`. The hash also includes inherited environment variables
whose names match the toolchain-oriented allowlist documented in
[Caching Strategy](../guides/architecture/caching.md#unit-verdicts-and-the-content-hash-memo).
Each `invalidateOn` path is resolved against the unit and every ancestor up to
the git root, so a nested package can name an inherited root-level configuration
file.

`invalidateOn` does not participate in file-granularity cache entries. If one
file's result can change because a shared config changes, declare
`granularity: "unit"` and list that config instead of claiming file independence.
File entries fold in the values of the variables an operation names in
[`inheritEnv`](#inheriting-host-variables-inheritenv), and nothing else from the
inherited process environment; name such a variable there, use unit granularity
or `cache: false` when its value affects the result.
Unit and repository verdicts expire after `DATAMITSU_UNIT_CACHE_TTL` minutes
(`1440` by default; `0` disables them).

See [Caching Strategy](../guides/architecture/caching.md) for the complete key,
coverage, and persistence model.

### Arity

`arity` is the shape of paths the command line accepts.

| Value  | Meaning                      | Placeholder |
| ------ | ---------------------------- | ----------- |
| `many` | An arbitrary list of paths   | `{files}`   |
| `one`  | Exactly one path per process | `{file}`    |
| `dir`  | One directory, no file list  | `{target}`  |
| `none` | No path on the command line  | —           |

It is inferred exactly from the placeholders, so declaring it is an **assertion**,
not an override: a declared value that disagrees with the arguments is a config
error. That is what makes it worth writing. `yq -i` given two files splices the
second into the first and exits 0, so `arity: "one"` on a `yq` operation turns a
one-token edit from silent data loss into a config error.

#### Replacing `batch`

Arity replaces the old `batch` flag, which no longer exists. The key is simply
ignored if left in a config, so check the mapping below rather than assuming a
config carries over unchanged: `batch: false` on an operation carrying `{files}`
used to mean one process per file, where arity reads it as one process taking the
whole list.

| Was               | Now                                    |
| ----------------- | -------------------------------------- |
| `batch: true`     | `{files}` in `args` (arity `many`)     |
| `batch: false`    | `{file}` in `args` (arity `one`)       |
| no file in `args` | nothing to change (arity `none`/`dir`) |

### `execution.widenTo`

How far datamitsu may widen work beyond what you asked for, per operation.

```js
export const getConfig = (config) => ({
  ...config,
  execution: {
    widenTo: {
      fix: "target", // only ever touch the files I name
      lint: "unit",
    },
  },
});
```

| Value    | Meaning                                                |
| -------- | ------------------------------------------------------ |
| `target` | Only what was named; anything needing more is reported |
| `unit`   | May widen to the project containing the target         |
| `repo`   | May widen to the whole repository                      |

Default `unit` for both operations. Under it, `datamitsu fix ./one.ts` may run a
project-wide tool over that project — including one that rewrites files you did
not name, if it takes no file arguments. Set `fix: "target"` if that blast radius
is not what you want. `--widen-to` overrides it for a single run, in either
direction. The narrow-only rule applies to the editor's session policy instead —
`datamitsu.format.widenTo` in VS Code, `format.widenTo` in the language server's
[`initializationOptions`](./cli-commands.md#lsp-initialization-options), or
`DATAMITSU_LSP_FORMAT_WIDEN_TO`: that one is ambient and applies to every save,
so an editor must not be able to out-scope the project. Not even a per-tool
opt-in (`format.tools`) runs a tool beyond the project's `fix` level.

### Keeping an operation out of the editor (`lsp`)

`lsp: false` is the author's veto on running an operation from the language
server. The editor never runs it — not on save, not on "Format Document" — whatever
the editor's settings say, including a `format.tools` opt-in for that tool.
`lsp: true` is the same as leaving the field unset: the editor's session policy
decides, as described in
[What runs on save](../getting-started/installation/vscode.md#what-runs-on-save).

```javascript
const toolsConfig = {
  "go-mod-tidy": {
    name: "go-mod-tidy",
    operations: {
      fix: {
        app: "go",
        args: ["mod", "tidy"],
        scope: "per-project",
        lsp: false, // rewrites go.sum and may reach the network: not on every save
      },
    },
    projectTypes: ["golang"],
  },
};
```

A project-wide operation without `globs`, like this one, is
[already left out of the editor](../getting-started/installation/vscode.md#project-wide-tools-without-globs)
unless a user opts it in with `format.tools`; `lsp: false` takes that choice
away.

Only fix operations run in the editor today; the field is accepted on any
operation. It is unrelated to the top-level [`lsp`](#lsp-servers-lsp--reserved)
record, which declares language servers.

### Operation environment (`env`)

`env` sets fixed values for one operation. They are layered over the app's own
`env`, which is layered over the environment datamitsu was started with, so the
operation's value wins. Values support `{root}`, `{cwd}`, `{toolCache}` and
`{managedConfig:<key>}`.

Tools run by `fix`, `lint` and `check` do not see `GITHUB_ACTIONS`, the AI agent
markers or `FORCE_COLOR`: several tools switch their output format on them, and
datamitsu reads that output with a parser. They do see `CI` and every other CI
variable, and they always get `NO_COLOR=1`, which `env` cannot set, in any letter
case. Return a stripped variable with `inheritEnv`. The full list, with what
each variable changes, is the generated
[Tool Environment](./tool-environment.md) page. `datamitsu exec` strips nothing.

#### Inheriting host variables (`inheritEnv`)

`inheritEnv` names host environment variables the tool is handed with the
host's value, even the ones datamitsu strips — the value is read when the task
starts, never written in the config. A variable the host sets to the empty
string is handed as empty, and one the host does not set adds nothing. `env` is
layered after it, so a fixed value in `env` wins over an inherited one. A name
datamitsu does not strip is accepted too.

```javascript
lint: {
  app: "my-reporter", // writes GitHub annotations on purpose, and has no parser
  args: ["check"],
  scope: "repository",
  inheritEnv: ["GITHUB_ACTIONS"],
},
```

The values are part of the operation's cache identity, for its per-file entries
and its unit verdicts alike: the configuration names the variables but never
holds their values, so a run under another value runs the tool again instead of
replaying a result recorded under the old one.

The field is per operation, because a tool's lint and fix can need different
things. Each name must be an uppercase variable name (`^[A-Z_][A-Z0-9_]*$`),
listed once; `NO_COLOR`, `PATH` (which would compete with the `PATH` the runtime
sets) and every `DATAMITSU_*` name are rejected.

### Failing on findings (`failOn`)

`failOn` is the lowest level of finding that fails an operation: `"error"` (the
default), `"warning"`, `"info"` or `"hint"`. It adds failures to the tool's own
exit code and never removes one: a tool that exits non-zero fails at any
threshold, and a tool that exits 0 fails when its parsed output holds a finding
at or above `failOn`. It applies to `fix` and `lint` alike — a fixer that leaves a
finding above the threshold behind has not fixed it.

```javascript
lint: {
  app: "yamllint",
  args: ["-f", "parsable", "{files}"],
  scope: "repository",
  failOn: "warning", // a warning fails the run, even when yamllint exits 0
},
```

What gates is what the terminal shows: a run prints the findings at or above the
operation's threshold and counts the rest (see
[findings in the terminal](./cli-commands.md#findings-in-the-terminal)).
[`--fail-on`](./cli-commands.md#failing-on-findings---fail-on) and
`DATAMITSU_FAIL_ON` raise every operation's threshold for one run; they never
lower one.

A finding's level comes from its [parser](../guides/architecture/parsers.md#levels):
the level the tool printed, or — for a finding the tool printed no level for —
error when the tool failed and warning when it passed. A threshold is therefore
only meaningful with a parser module whose levels come from what the tool
printed: descriptor schema 2 or later, which
[`devtools parsers list`](./cli-commands.md#devtools-parsers) shows as a `levels`
line. With an older module the exit code alone decides, and a run whose threshold
is not the default warns once, naming the tools:
`failOn ignored for <tool>: parser module predates the severity contract`.

`failOn` is part of no cache identity: a pass is recorded only for output with no
finding of any level, which holds at every threshold.

### Skipping a tool (`skip` / `skipReason`)

Set `skip: true` to keep a tool in the config but report it as **skipped** rather
than running it. This is preferable to conditionally omitting the tool: an omitted
tool is invisible, whereas a skipped one is shown in the run summary (`⊘ <tool>
skipped (<reason>)`), the footer's `· N skipped` count, and the `--explain=json`
`skipped` array. Use `skipReason` to explain why.

A tool is **also** skipped automatically when its binary has no build for the
current OS/architecture/libc — a soft skip that no longer fails the run. See
[`--fail-on-skip`](./cli-commands.md#skipped-tools) to harden CI against that case.

```javascript
// BAD: conditionally omitting the tool — datamitsu never reports it was left out
const toolsConfig = {
  ...(facts().env.CI && { trufflehog: { name: "trufflehog", operations: { lint } } }),
};

// GOOD: keep the tool, mark it skipped with a reason
const toolsConfig = {
  trufflehog: {
    name: "trufflehog",
    skip: !facts().env.CI,
    skipReason: "runs in CI only",
    operations: { lint: { app: "trufflehog", scope: "repository" } },
  },
};
```

### Output Parser (`outputParser`)

A tool may reference a WASM [output parser](#output-parsers-parsers) to turn its
raw text output into structured results. The reference is an object with two
parts: **`module`** — the `parsers` entry to load (a specific WASM artifact, so
different versions are different entries) — and **`parser`** — the parser inside
that module to run (a name from `datamitsu devtools parsers list`). `module` must
name an existing `parsers` entry; a dangling reference is a config error.

```javascript
const toolsConfig = {
  hadolint: {
    name: "hadolint",
    outputParser: { module: "core", parser: "hadolint" },
    operations: { lint: { app: "hadolint", args: ["{file}"], scope: "per-file" } },
  },
  eslint: {
    name: "eslint",
    outputParser: { module: "core", parser: "eslint" },
    operations: {
      lint: { app: "eslint", args: ["--format", "json", "{file}"], scope: "per-file" },
    },
  },
};
```

Keeping `module` and `parser` separate is what makes multiple module versions
work: declare `parsers: { core: {…v2}, core_legacy: {…v1} }` and point each tool's
`outputParser.module` at the version it needs.

`embedded` is reserved: it is the fallback parser module built into datamitsu
([the embedded fallback](../guides/architecture/parsers.md#the-embedded-fallback)),
so a `parsers` entry cannot take the name and `outputParser.module` cannot name
it; either fails the configuration load.

`parser` also accepts a **format key**, for a tool that has no parser of its own
but prints a standard format on request. Pass the tool the flag that selects the
format and name the format:

| `parser`             | Example flag                                          |
| -------------------- | ----------------------------------------------------- |
| `sarif`              | `ruff check --output-format sarif`, `semgrep --sarif` |
| `checkstyle-xml`     | `shellcheck -f checkstyle`, `hadolint -f checkstyle`  |
| `gcc`                | `typos --format brief`, `shellcheck -f gcc`           |
| `codeclimate`        | `ruff check --output-format gitlab`                   |
| `github-annotations` | `ruff check --output-format github`                   |
| `junit-xml`          | `golangci-lint run --output.junit-xml.path=stdout`    |

```javascript
const toolsConfig = {
  ruff: {
    name: "ruff",
    outputParser: { module: "core", parser: "sarif" },
    operations: {
      lint: {
        app: "ruff",
        args: ["check", "--output-format", "sarif", "{files}"],
        scope: "per-project",
      },
    },
  },
};
```

A tool's own format is usually richer than a standard one, and its parser reads
it without a conversion in between: prefer a tool's parser when the module has
one, a format key when the tool prints a standard shape, and know that the line
formats (`gcc`, `msvc`, `github-annotations`, `azure-logissue`) carry only a
file, a line, a column, a level and the text. The
[parser catalog](./parser-catalog.md#format-parsers) lists every format key, and
[format parsers](../guides/architecture/parsers.md#format-parsers) says what each
recognizes. A module older than the one that introduced them does not know the
keys: `datamitsu devtools parsers list` shows what the pinned module carries.

See [WASM Output Parsers](../guides/architecture/parsers.md) for the architecture.

### Formatting input/output modes (`input` / `output`)

By default a tool receives file paths as arguments (`input: "file"`) and either
mutates files in place or has its combined stdout+stderr captured for reporting
(`output: "inplace"`). A **formatter** that reads from standard input and writes
the formatted document to standard output uses the stdin → stdout → diff contract
instead:

| Field    | Values                    | Default     | Meaning                                                                |
| -------- | ------------------------- | ----------- | ---------------------------------------------------------------------- |
| `input`  | `"file"` \| `"stdin"`     | `"file"`    | `"stdin"` pipes the target file's content to the tool's standard input |
| `output` | `"inplace"` \| `"stdout"` | `"inplace"` | `"stdout"` captures stdout (kept apart from stderr) as the new content |

When `output: "stdout"`, datamitsu treats the tool's stdout as the full new file
text, computes a **minimal line-based diff** against the original, and applies
only the changed lines — no change yields no edits. This keeps the formatter
sandboxed from the filesystem and produces precise edits (reusable as LSP
`TextEdit` ranges later). Use it with `scope: "per-file"`.

```javascript
// BAD: a stdin-only formatter forced through the in-place vehicle — it never
// receives the file and its formatted output is swallowed into the report.
const toolsConfig = {
  shfmt: {
    name: "shfmt",
    operations: {
      fix: { app: "shfmt", args: ["{file}"], scope: "per-file" },
    },
  },
};

// GOOD: feed content on stdin, capture stdout, let the core diff + apply.
const toolsConfig = {
  shfmt: {
    name: "shfmt",
    operations: {
      fix: {
        app: "shfmt",
        args: [], // tool reads stdin, writes stdout
        scope: "per-file",
        input: "stdin",
        output: "stdout",
      },
    },
  },
};
```

See [Formatting pipeline](../guides/tooling-system.md#formatting-stdin--stdout--diff)
for the end-to-end flow.

## Project Types (`projectTypes`)

Project types define markers used to detect project boundaries in the repository.

```javascript
const projectTypes = {
  typescript: {
    markers: ["package.json", "tsconfig.json"],
  },
  golang: {
    markers: ["go.mod"],
  },
  python: {
    markers: ["pyproject.toml", "setup.py"],
  },
};
```

## Managed Configs (`managedConfigs`)

Managed config entries define project-owned files that `datamitsu config reconcile`
writes before running `datamitsu fix`. Use `datamitsu config reconcile --dry-run`
to preview without either action.

```typescript
interface ManagedConfig {
  content?: (context: ConfigContext) => string;
  deleteOnly?: boolean; // Only delete, don't create
  ejectable?: boolean; // Live in .datamitsu/configs/ until a project ejects the tool
  expectChainHash?: string; // Pin the upstream-chain hash; abort reconciliation on drift
  linkTarget?: string; // Create symlink instead of writing content
  otherFileNameList?: string[]; // Conflicting files to delete
  projectTypes?: string[]; // Restrict to project types
  scope?: "project" | "git-root"; // Where to create: "project" (default) or "git-root" (once at root)
  tools?: string[]; // Tool name(s) this config belongs to; enables `config reconcile --tools` scoping
}
```

The optional `tools` field associates a config file with one or more tools (by
name, matching keys in [`tools`](#tools-tools)). `datamitsu config reconcile --tools <names>`
then regenerates only the config files whose `tools` intersect the selected set —
every other config, including unassociated infrastructure files, is left
untouched. Omit `tools` for files not tied to a single tool (`.gitignore`,
`lefthook.yaml`); those are skipped whenever `--tools` is passed. A name that is
not a configured tool is a load error: declare a tool that should not run with
[`skip: true`](#skipping-a-tool-skip--skipreason) instead of removing it.

### Keeping configs out of the repository (`ejectable` / `ejectConfigs`)

An entry marked `ejectable` does not have to live in the repository. Until a
project asks for it, datamitsu renders it into `.datamitsu/configs/<key>` —
git-ignored, written by `datamitsu init` — and the tool reads it from there:

```javascript
// shared config
tools: {
  gitleaks: {
    name: "gitleaks",
    operations: {
      lint: { app: "gitleaks", args: ["dir", "--config", "{managedConfig:.gitleaks.toml}", "{target}"], scope: "repository" },
    },
  },
},
managedConfigs: {
  ".gitleaks.toml": { scope: "git-root", tools: ["gitleaks"], ejectable: true, content: (ctx) => "..." },
},
```

```javascript
// project config: keep gitleaks' config in the repository to edit it
return { ...input, ejectConfigs: ["gitleaks"] };
```

- **`{managedConfig:<key>}`** is resolved once the whole chain is known, so a
  shared layer never needs to know whether a later layer ejects the file. It
  becomes `{root}/<key>` (`{cwd}/<key>` for a project-scoped entry) when the file
  is in the repository and `{root}/.datamitsu/configs/<key>` when it is not. The
  key must exist and must list the tool in its `tools`. It works for every
  managed config, ejectable or not.
- **`ejectable`** requires `content`, a non-empty `tools` and `scope: "git-root"`,
  and cannot be combined with `linkTarget` or `deleteOnly`. Declare it only for a
  file nothing but the tool needs: the tool must receive the path explicitly, and
  an editor extension, CI action, `datamitsu exec` or another tool that discovers
  the file by name will not find it.
- **`ejectConfigs`** names tools, not files; every ejectable entry whose `tools`
  include a named tool moves into the repository. Each name must be a configured
  tool that owns at least one ejectable entry. Duplicates are an error. A name
  that is not a configured tool only warns — the project layer usually pins a
  shared configuration, and an older or newer release of it may not define the
  tool yet or any more, which must not stop every datamitsu command in the
  repository. A configured name that owns no ejectable entry is an error.
- **Rendering.** An internal render has no `originalContent` and an empty project
  context; `context.placement` is `"internal"`. Build a path that the file itself
  resolves (a JavaScript import, a file-relative `extends`) from
  `datamitsuDirFromOutput`, and one the tool resolves against its working
  directory (gitleaks' `extend.path`) from `datamitsuDir`. A `content` that
  throws or renders nothing for an ejectable entry fails the config load.
- **Moving back.** When an entry stops being ejected, `datamitsu config reconcile`
  deletes the repository copy — and any `otherFileNameList` file — only if it
  holds nothing the configuration would not render again: re-rendering it from
  its own content must equal rendering it from nothing, so formatting does not
  count and a key the project added does. Otherwise reconciliation refuses before
  writing anything and names the file.
- **Preflight.** `lint`, `fix`, `check` and the language server refuse to run a
  tool whose ejectable config is missing, stale, or — for an internal entry —
  also present in the repository, where the tool would silently ignore it. Each
  message names the command that fixes it (`datamitsu init` or
  `datamitsu config reconcile --tools <tool>`).
- `expectChainHash` is verified only for entries in the repository.

### Pinning the upstream chain (`expectChainHash`)

Config files are generated by layering: a shared config (and any
`getRemoteConfigs()` / `getBeforeConfigs()` layers) runs first, and **your** root
config — the one at the git root, or an explicit `--config` — runs last on top.
When you override a generated config in your root layer, those overrides assume a
particular upstream baseline. If the shared config later changes that baseline, a
plain `datamitsu config reconcile` would re-derive the file and could silently drop your
overrides.

`expectChainHash` guards against exactly that. Set it on a root-layer entry to
pin the XXH3-128 hash of the **content entering your layer** — the output of the
whole upstream chain, _before_ your layer transforms it:

```javascript
const managedConfigs = {
  "eslint.config.mjs": {
    // Pin the upstream baseline this override was written against.
    expectChainHash: "xxh3:0a1b2c3d4e5f60718293a4b5c6d7e8f9",
    content: (context) => {
      /* your overrides on top of the shared config */
    },
  },
};
```

On every `datamitsu config reconcile` dry-run or normal run, the hash is
recomputed and compared. When it matches, reconciliation proceeds normally.
When the upstream chain has **drifted**, reconciliation aborts **before writing anything** and prints the new hash
plus the full incoming content, so you can review the change against your
overrides, update the pin, and re-run. Key properties:

- **Opt-in, per file.** Files without `expectChainHash` behave exactly as before.
  To attach a pin, the file must have an entry in your root config (an entry with
  only `expectChainHash` and no `content` is valid).
- **Root layer only.** A pin is honoured solely on the topmost (root) layer;
  pins on intermediate layers are ignored.
- **Byte-for-byte.** The incoming content is hashed verbatim with no
  normalization — any change (upstream _or_ a handler that folds in your on-disk
  file) moves the hash. Format: `"xxh3:<32 lowercase hex>"` — the only accepted
  form; a bare 32-hex value is rejected at config load.
- **Bypass.** Pass `datamitsu config reconcile --no-verify-hash` to skip the check and write
  regardless of drift.

To obtain the value the first time, declare the entry with a placeholder pin and
read the real hash with [`datamitsu config chain-hash <file>`](./cli-commands.md#config-chain-hash)
(it prints exactly what the gate checks, no error needed):

```bash
pin=$(datamitsu config chain-hash eslint.config.mjs)  # -> xxh3:…
```

The `content` function receives a context object:

```typescript
interface ConfigContext {
  cwdPath: string; // Current working directory
  rootPath: string; // Selected repository root
  datamitsuDir: string; // Relative path from cwdPath to .datamitsu/
  datamitsuDirFromOutput?: string; // Relative path from outputDir to .datamitsu/
  outputPath?: string; // Absolute path the result is written to
  outputDir?: string; // Directory of outputPath
  placement: "repo" | "internal"; // Repository file, or .datamitsu/configs/ render
  isRoot: boolean; // Is cwdPath the selected repository root?
  projectTypes: string[]; // Detected project types
  projectLocations: Array<{ type: string; path: string }>; // Selected-root-relative markers
  existingContent?: string; // Previous layer's generated content (if any)
  existingPath?: string; // Current file path (if exists)
  originalContent?: string; // Unmodified content from disk
}
```

**Example:**

```javascript
const managedConfigs = {
  "eslint.config.js": {
    projectTypes: ["typescript", "javascript"],
    tools: ["eslint"], // scope `config reconcile --tools eslint` to this file
    content: (context) => {
      const configPath = tools.Path.forImport(
        tools.Path.join(context.datamitsuDir, "eslint.config.js"),
      );
      return `import config from "${configPath}";\nexport default config;\n`;
    },
    otherFileNameList: [".eslintrc", ".eslintrc.json", ".eslintrc.yml"],
  },
};
```

## AI artifacts (`ai`)

`datamitsu init` installs project-local skills and agent profiles. If `ai` is absent, it leaves them untouched. An explicit empty block removes previously owned artifacts that are no longer requested.

```js
ai: {
  skills: {
    "dm-example": {
      source: { bundle: "ai-content", path: "skills/dm-example" },
      targets: { agents: {}, claude: { disableModelInvocation: true } },
    },
  },
  agents: {
    "dm-reviewer": {
      description: "Review code changes.",
      instructions: "Report confirmed findings with file references.",
      targets: { codex: {}, omp: {} },
    },
  },
},
```

Names start with `dm-`. A skill source is a directory inside an installed bundle and must contain a matching `SKILL.md`. Use a bundle archive for binary resources and executable scripts. Targets select installation paths, not which clients may discover the content. The `agents` skill target writes under `.agents/skills/`; `claude` writes under `.claude/skills/`. Agent targets are `antigravity`, `claude`, `codex`, `omp`, and `opencode`.

An empty target object enables it. Set `enabled: false` on an entry or target to disable it without discarding inherited settings. A missing required bundle blocks AI installation and cleanup, including under `--skip-download`.

{/* cspell:words hgrc */}

A configured destination is reserved for Datamitsu. Init protects tracked paths even when their capitalization differs, and does not follow symlinks. In Git and Mercurial it can replace untracked content at a configured destination. In Jujutsu it replaces an existing profile only if its neighboring ownership marker matches the current bytes. An ignore rule alone does not grant ownership. Init checks the last JJ snapshot without creating a new one, so it can restore a missing exclude file without tracking its own output.

In Jujutsu the skill directory marker does not identify which files Datamitsu generated. Init leaves a matching skill in place. If its files differ from the requested skill, move the directory aside before running init again. Init also leaves the directory in place if you remove the skill from the configuration.

For destinations no longer configured, init removes only entries it can identify as owned. A stale profile with changed bytes is preserved. Git excludes generated artifacts through `info/exclude`; Git-backed Jujutsu uses its backend's `info/exclude`. Mercurial uses a local `.hg/hgrc-not-shared` `ui.ignore.datamitsu` entry that points to `.hg/datamitsu-ai.ignore`; shared working copies do not inherit this machine-generated setting. These excludes do not affect tracked files.

If an existing profile, skill directory, or ownership marker differs from a requested path only in capitalization, init stops before writing AI artifacts. Rename the existing entry to resolve the conflict.

## Init Commands (`initCommands`)

Init commands run shell commands during `datamitsu init`.

```typescript
interface InitCommand {
  command: string; // App name from apps
  args: string[]; // Command arguments
  projectTypes?: string[]; // Restrict to project types
  description?: string; // Human-readable description
  when?: string; // Run only if this root-relative file or directory exists
}
```

`when` is resolved from the git root. A missing path skips the command; any
other stat result leaves it eligible to run. Commands are filtered by
`projectTypes`, then executed in stable name order.

**Example:**

```javascript
const initCommands = {
  lefthook: {
    command: "lefthook",
    args: ["install"],
  },
};
```

## Archives

Apps can bundle directory trees via inline or external archives.

```typescript
interface ArchiveSpec {
  inline?: string; // Brotli-compressed tar: "tar.br:..." prefix
  url?: string; // External archive URL
  format?: string; // Required for external: "tar", "tar.gz", etc.
  hash?: string; // Canonical SHA-256 digest "sha256:<64 lowercase hex>" — required for external archives
}
```

**Extraction order:** Archives extracted first (sorted alphabetically), then `files` written (files overwrite archive contents). Package manager runs after both.

Archives are supported on UV apps, node apps, Go apps (the [source-blob form](#go-apps)), and bundles.

## Ignore Rules

The `ignoreRules` field accepts `.datamitsuignore`-syntax rules:

```javascript
const config = {
  ignoreRules: ["vendor/**/*: *", "**/*.generated.go: golangci-lint"],
};
```

See [Ignore Rules](./ignore-rules.md) for the full syntax reference.

## Shared Storage (`sharedStorage`)

A `map[string]string` field that flows through the config chain as ordinary JS input. Use it to pass arbitrary data between config layers that doesn't fit the typed config structure.

```javascript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

// Setting values in a config layer
function getConfig(input) {
  return {
    ...input,
    sharedStorage: {
      ...input.sharedStorage,
      "llms-txt": "# Project documentation...",
      "feature-flag": "true",
    },
  };
}
globalThis.getConfig = getConfig;

// Reading values in a downstream config layer
function getConfig(input) {
  const llmsTxt = input.sharedStorage?.["llms-txt"];
  // Use the value...
  return { ...input };
}
globalThis.getConfig = getConfig;
```

See [Managed Content - Shared Storage](../guides/managed-content.md#shared-storage) for usage examples.

The default configuration publishes these keys:

| Key                              | Value                                                                                                                                                                      |
| -------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `datamitsu-agent-prompt`         | Markdown guide for agents in a repository that uses datamitsu ([Agent Prompts](../contributing/creating-wrappers.md#agent-prompts))                                        |
| `datamitsu-config-author-prompt` | Markdown guide for agents writing a datamitsu configuration; opt-in ([Agent Prompts](../contributing/creating-wrappers.md#agent-prompts))                                  |
| `pnpm-workspace-defaults`        | YAML of the recommended pnpm workspace security settings ([Supply Chain Security](../guides/supply-chain-security.md#reusing-defaults-in-project-repos-via-sharedstorage)) |

## OCI Bundle (`oci`)

Pins the [OCI bundle](/docs/guides/oci-bundles) that seeds the tool store: the registry repository plus the mandatory SHA-256 digest.

```typescript
interface OCIReference {
  ref: string; // full reference incl. registry host, e.g. "ghcr.io/owner/tool-store"
  digest: string; // "sha256:" + 64 lowercase hex characters — mandatory
  signer?: {
    identity: string; // sigstore certificate identity (e.g. a workflow ref)
    issuer: string; // OIDC issuer URL
  }; // rejected at config load — see below
}
```

```javascript
function getConfig(input) {
  return {
    ...input,
    oci: {
      ref: "ghcr.io/owner/tool-store",
      digest: "sha256:6c3c624b58dbbcd3c0dd82b4c53f04194d1247c6eebdaab7c610cf7d66709b3b",
    },
  };
}
```

Rules:

- `ref` must include the registry host as its first segment — there is no default host and no docker.io shorthand. Tags and digests inside `ref` are rejected; content is pinned exclusively by `digest`.
- `oci` chains through the layers **as a scalar**: the last layer that set or spread it wins, and the effective config holds at most one declaration. A layer that rebuilds its output without `{...input}` silently drops the inherited value (a debug log flags this); reset explicitly with `oci: undefined` or `oci: null`.
- `signer` is **rejected at config load**: `oci: signer is set but signature verification is not implemented in this build; remove signer (the pinned digest still verifies the bundle bytes)`. This build has no sigstore dependency and verifies no signatures at all, so a config that pins a signer would assert a guarantee the binary does not deliver. The field is reserved so the eventual implementation reuses one vocabulary across bundles and [parsers](#registry-source-oci). Previously a set `signer` loaded and failed later, at seed time; it now fails at load.

See the [OCI Bundles guide](/docs/guides/oci-bundles) for the trust model and the seeding lifecycle.

## Output Parsers (`parsers`)

Parsers are Rust→WASM modules that extract structured results from a tool's raw
text output. A `parsers` entry is a **hash-pinned data artifact** — modeled on
`ArchiveSpec`/`Bundle`, _not_ on an app: there is no runtime and no lockfile,
because it is data, not a process. It is fetched, SHA-256 verified,
content-addressed in the store, and loaded into a sandboxed WASM runtime
(wazero).

```typescript
interface Parser {
  hash: string; // Canonical SHA-256 digest "sha256:<64 lowercase hex>" — mandatory for every source
  url?: string; // URL of the .wasm module
  oci?: ParserOCI; // registry-sourced module
  // Exactly one of `url` or `oci`. No `version` field — see note below.
}
```

| Field  | Type        | Description                                                                            |
| ------ | ----------- | -------------------------------------------------------------------------------------- |
| `hash` | `string`    | Canonical SHA-256 digest, `sha256:<64 lowercase hex>` — **mandatory** for every source |
| `url`  | `string`    | URL of the `.wasm` module. Exactly one of `url` or `oci`                               |
| `oci`  | `ParserOCI` | Module pulled from an OCI registry. Exactly one of `url` or `oci`                      |

The entity is intentionally **source + hash only**. A module reports its own
build-injected version (and the tools it parses) through its WASM `describe`
export, surfaced by [`datamitsu devtools parsers list`](./cli-commands.md#devtools-parsers).
The module is the single source of truth, so there is no `version` field to drift
from reality.

A tool opts into a parser via [`tool.outputParser`](#output-parser-outputparser).
The same parser referenced by several tools is downloaded once.

```javascript
function getConfig(input) {
  return {
    ...input,
    parsers: {
      echo: {
        url: "https://github.com/owner/repo/releases/download/v1.2.3/datamitsu_parsers_1.2.3.wasm",
        hash: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      },
    },
  };
}
```

The SHA-256 `hash` is **mandatory** for every source per the
[security policy](#security-requirements) — an empty or malformed hash is a
config error, not a warning (`parser "echo": hash is required (SHA-256)` and
`parser "echo": hash must be a canonical SHA-256 digest (sha256:<64 lowercase hex>)`).

The module is delivered through two channels. As a versioned asset on the GitHub
Release (`datamitsu_parsers_<version>.wasm`): take the `url` from that release
asset and the `hash` from the release's signed `checksums.txt`. Or as an OCI
artifact in a registry: take `oci.ref` and `oci.digest` from the published
artifact, with the same `hash` — see [Registry source (`oci`)](#registry-source-oci)
below. See [WASM Output Parsers](../guides/architecture/parsers.md) for the trust
model.

```javascript
// BAD: missing hash — refused at config load
parsers: {
  echo: { url: "https://example.com/datamitsu_parsers.wasm" },
}

// GOOD: mandatory SHA-256 hash from the release's signed checksums.txt
parsers: {
  echo: {
    url: "https://example.com/datamitsu_parsers.wasm",
    hash: "sha256:0123…cdef", // sha256:<64 lowercase hex>
  },
}
```

### One source per entry (`url` or `oci`)

An entry declares **exactly one** source. Both, or neither, is a config error at
load:

- neither — `parser "echo": exactly one of url or oci is required`
- both — `parser "echo": url and oci are mutually exclusive (declare one source; use a config layer to override)`

This is deliberately not a fallback chain. An air-gapped organization has to be
able to prove there is no `github.com` egress left, which a "try the registry,
then the URL" declaration would quietly undo. Switching an entry to a registry is
what config layers are for: a downstream layer replaces the entry with the `oci`
form instead of adding a second source to it.

```javascript
// BAD: two sources in one entry — refused at config load
parsers: {
  echo: {
    url: "https://example.com/datamitsu_parsers.wasm",
    oci: { ref: "ghcr.io/datamitsu/datamitsu-parsers", digest: "sha256:89ab…4567" },
    hash: "sha256:0123…cdef",
  },
}

// GOOD: a downstream layer replaces the entry, keeping the same hash
function getConfig(input) {
  return {
    ...input,
    parsers: {
      ...input.parsers,
      echo: {
        oci: { ref: "ghcr.io/datamitsu/datamitsu-parsers", digest: "sha256:89ab…4567" },
        hash: input.parsers.echo.hash,
      },
    },
  };
}
```

### Registry source (`oci`)

`oci` pulls the module from an OCI registry instead of over HTTPS, so an
organization that mirrors one registry gets diagnostics parsing along with
everything else. It mirrors the [OCI bundle](#oci-bundle-oci) reference
vocabulary — same grammar, same digest form, same `signer` rejection.

```typescript
interface ParserOCI {
  ref: string; // full reference incl. registry host, e.g. "ghcr.io/datamitsu/datamitsu-parsers"
  digest: string; // "sha256:" + 64 lowercase hex characters — mandatory
  signer?: {
    identity: string; // sigstore certificate identity (e.g. a workflow ref)
    issuer: string; // OIDC issuer URL
  }; // rejected at config load — see below
}
```

| Field    | Type        | Description                                                                                                         |
| -------- | ----------- | ------------------------------------------------------------------------------------------------------------------- |
| `ref`    | `string`    | Full repository reference including the registry host. Tags and digests inside the ref are rejected — **mandatory** |
| `digest` | `string`    | Artifact manifest digest, `"sha256:"` + 64 lowercase hex — **mandatory**                                            |
| `signer` | `OCISigner` | **Rejected at config load** — this build verifies no signatures                                                     |

```javascript
function getConfig(input) {
  return {
    ...input,
    parsers: {
      echo: {
        oci: {
          ref: "ghcr.io/datamitsu/datamitsu-parsers",
          digest: "sha256:89abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567",
        },
        hash: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      },
    },
  };
}
```

Rules:

- `ref` must include the registry host as its first segment — there is no default
  host and no docker.io shorthand. A ref without a host is rejected with
  `oci.ref … must include the registry host as its first segment (e.g. ghcr.io/owner/repo)`,
  and a tag or a digest inside the ref with
  `oci.ref … is not a valid repository reference (expected host[:port]/path, lowercase, no tag and no digest)`.
- Content is pinned exclusively by `digest`, which is mandatory:
  `oci.digest is required (sha256:<64 hex>)`, or
  `oci.digest … must be "sha256:" followed by 64 lowercase hex characters` when it
  is malformed.
- `hash` stays mandatory and does double duty: it is **also** the expected layer
  blob digest — the layer's digest is the same `sha256:`-prefixed value, so the
  registry digest chain and the config hash are the same number. A manifest
  that points at other content is rejected before one payload byte is requested,
  and the same `hash` is checked again on the downloaded stream and once more on
  the file on disk.
- `signer` is rejected at load, on this surface and on the bundle's:
  `oci.signer is set but signature verification is not implemented in this build`.
  datamitsu verifies no signatures at all; the mandatory `hash` is what guarantees
  the bytes.

Because the store key under `{store}/.parsers/{name}/` is derived from `hash`
alone, an entry resolves to **one** store directory however the module arrived — a release URL, a registry, or a
layer of an OCI bundle — which is what makes a bundle-seeded and a registry-pulled
module interchangeable. A module already on disk is re-hashed against the declared
`hash` before use and discarded when it does not match, whatever put it there.

[`--no-oci` / `DATAMITSU_NO_OCI`](./cli-commands.md#environment-variables) disables OCI
_bundle_ seeding, an accelerator; it does **not** disable a declared parser `oci`
source, which is the only route to those bytes. `DATAMITSU_OFFLINE` is the single
hard network gate. [`datamitsu store refs`](./cli-commands.md#store-refs) lists
every artifact the effective config pins, so a mirror can be filled without
guessing.

## LSP Servers (`lsp`) — reserved

:::info Reserved surface
`lsp` is a **declaration-only** entity reserved for a later phase. The types load
and are structurally validated today, but there is **no runtime behavior** in
this release. Declaring `lsp` entries does nothing yet.
:::

Each entry is one of two discriminated shapes:

```typescript
// Wrap a standalone language-server app, scoped by project types.
interface LspProxy {
  type: "proxy";
  app: string; // app name (in `apps`) providing the server
  projectTypes: string[]; // must be non-empty
  order?: number; // precedence; ties break alphabetically by entry name
}

// Reuse an existing tool's projectTypes/globs and its outputParser.
interface LspDerived {
  type: "derived";
  tool: string; // tool name (in `tools`) — must exist
  order?: number; // precedence; ties break alphabetically by entry name
}
```

Structural validation today: `type` must be `"proxy"` or `"derived"`; a `proxy`
requires `app` plus a non-empty `projectTypes`; a `derived` requires a `tool`
that exists in `tools`. The optional `order` controls precedence, with **ties
broken alphabetically by entry name** (the same `sort.Strings`-by-name convention
the planner uses).

```javascript
function getConfig(input) {
  return {
    ...input,
    lsp: {
      "go-lsp": { type: "proxy", app: "gopls", projectTypes: ["golang"] },
      hadolint: { type: "derived", tool: "hadolint" },
    },
  };
}
```

## JavaScript APIs

The following APIs are available in configuration files.

### Engine Globals

Two frozen plain-object globals are injected by the Go engine:

```javascript
// Recommended pnpm workspace security settings. These are publication
// defaults, not inputs that vary with the current invocation.
const workspacePolicy = pnpmWorkspaceDefaults;

// The deliberately small set of runtime values config JS may branch on.
const minimumAge = datamitsuConfigInputs.minimumReleaseAgeMinutes;
```

`datamitsuConfigInputs` currently exposes only `minimumReleaseAgeMinutes`. The
full `datamitsu config runtime` snapshot is intentionally CLI-only and is not
injected into the VM. Keeping this allowlist small makes every observable input
explicit in config-evaluation cache keys.

### Format Utilities

Pass a named options object to set the style for one call. Keep a shared style
object in your config and spread its options to override them for one file.
For managed files, call the serializer inside the file's `content` callback.

| Serializer | Formatting options                                                                                                                                               |
| ---------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| YAML       | Numeric `indent` (1–16 spaces), `indentSequence`, `quoteStyle` (single or double preference), `flow`, `literalStyleIfMultiline` (cannot be combined with `flow`) |
| TOML       | `indent` (spaces or tabs), `indentTables`, `multilineArrays`, `inlineTables`, `quoteStyle` for string values                                                     |
| INI        | `indent` (spaces or tabs), `delimiter`, `spaceAroundDelimiter`, `align`, `blankLinesBetweenSections`, `defaultHeader`, `lineEnding` (lf or crlf)                 |
| JSON       | `indent` (number or a string of spaces and tabs); quotes are always double                                                                                       |
| Ignore     | `groupOrder`, `blankLinesBetweenGroups`, `lineEnding` (lf or crlf)                                                                                               |

In flow style, a multiline mapping key is escaped and all strings in the document are quoted.

```javascript
const style = { yaml: { indent: 4 }, json: { indent: "\t" } };
const yaml = YAML.stringify({ server: { port: 8080 } }, style.yaml);
const json = JSON.stringify({ server: { port: 8080 } }, style.json);
```

```javascript
// YAML
YAML.parse(text);
YAML.stringify(value);

// TOML
TOML.parse(text);
TOML.stringify(value);

// INI
INI.parse(text);
INI.stringify(sections);
INI.toRecord(sections);
```

`TOML.stringify()` writes root values before tables and arrays of tables,
regardless of JavaScript property order, so they retain their original scope.
Primitive arrays and empty arrays remain root values.

### Path Utilities

```javascript
// Join path segments
tools.Path.join("src", "components", "Button.tsx");

// Get absolute path
tools.Path.abs("relative/path");

// Get relative path (basePath defaults to git root)
tools.Path.rel(targetPath, basePath);

// Convert to ES module import path (ensures ./ or ../ prefix)
tools.Path.forImport(tools.Path.join(context.datamitsuDir, "eslint.config.js"));
// → "./.datamitsu/eslint.config.js"
```

### Config Link Utilities

```javascript
// Get relative path from a file to a managed config link
tools.Config.linkPath("eslint", "eslint-config", fromPath);
```

### Ignore Utilities

```javascript
// Parse .gitignore-style content
const groups = tools.Ignore.parse(content);

// Stringify back with optional group ordering
const output = tools.Ignore.stringify(groups, groupOrder);
```

### Platform Information

```javascript
const info = facts();
// info.os       → "linux", "darwin", "windows", etc.
// info.arch     → "amd64", "arm64"
// info.libc     → "glibc", "musl", "unknown" (Linux-only detection)
// info.isInGitRepo → true when the selected workspace is a Git worktree (including a colocated workspace)
// info.isMonorepo  → true when cwd is below the Git root
// info.env      → process environment, except observation-only datamitsu variables
// info.ci       → { vendor, isCI, isPR, sha, ref, baseRef, prNumber }
```

`isInGitRepo` remains Git-specific. It is false for a standalone Jujutsu or Mercurial workspace, even when that workspace is nested inside Git or uses a hidden Git backend. It is true when the selected workspace also has a Git working tree, including a colocated Jujutsu/Git workspace. `isMonorepo` remains relative to the resolved Git root.

`facts().env` omits `DATAMITSU_TRACE`, `DATAMITSU_TRACE_DIR`, and
`DATAMITSU_CONFIG_CACHE`: they only observe execution or control evaluation
caching and cannot change what config produces. The config-evaluation key hashes
the same remaining environment, so a result cannot be reused across distinct
values the config was allowed to observe.

`facts().ci` says which continuous-integration system runs the job, read from
the variables each vendor sets for its own jobs, and the identifiers of the
change it builds:

| Field      | Value                                                                                                                                               |
| ---------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `vendor`   | `github`, `gitlab`, `azure`, `teamcity`, `buildkite`, `bitbucket`, `jenkins`, `circleci`, `gitea`; `generic` when only `CI` is set; `""` outside CI |
| `isCI`     | `true` under any of them — a vendor's own marker, or `CI` set to anything but `false` or `0`                                                        |
| `isPR`     | `true` when the job builds a pull or merge request                                                                                                  |
| `sha`      | the commit the job builds — on a GitHub pull request, the merge commit                                                                              |
| `ref`      | the ref the job builds, as the vendor names it                                                                                                      |
| `baseRef`  | the branch a pull or merge request targets, when the vendor says                                                                                    |
| `prNumber` | the pull or merge request number, when the vendor says                                                                                              |

Gitea and Forgejo set `GITHUB_ACTIONS=true` as well, and read as `gitea`: they
support neither GitHub's annotations nor its step summary. `facts().ci` is read
from the same environment as `facts().env`, so the config-evaluation key already
tells two of its values apart. Prefer it to `facts().env.CI`, which misses
Azure Pipelines and TeamCity, whose jobs do not set `CI`:

```javascript
const toolsConfig = {
  trufflehog: {
    name: "trufflehog",
    skip: !facts().ci.isCI,
    skipReason: "runs in CI only",
    operations: { lint: { app: "trufflehog", scope: "repository" } },
  },
};
```

## Security Requirements

All content downloaded from the internet must have a SHA-256 hash specified, as a
canonical digest — `sha256:<64 lowercase hex>`; a bare 64-hex pin no longer loads:

- Binary apps: `hash` field on each platform entry
- Managed Bun, Node, pnpm, UV/Python, JVM, and Go runtimes: `hash` on every downloaded platform entry
- JVM apps: `jarHash` field
- External archives: `hash` field
- Remote configs: `hash` on every `getRemoteConfigs()` entry — the one lenient pin: a bare or uppercase-hex value is accepted there and normalized to canonical, because it is copied from a release page or checksum file
- Output parsers: `hash` field on each `parsers` entry, whichever source it declares
- OCI-sourced parsers: `oci.digest` on the entry, **plus** the same mandatory `hash` — which the artifact's single layer must carry as its blob digest
- OCI store bundles: mandatory `oci.digest`; unpacked artifacts are re-verified against their individual SHA-256 pins

Bun, Node, UV, and Go apps also require lock files. These locks pin transitive package
content and are installed in frozen/read-only modes. Missing or empty hashes and
missing lock files are configuration errors, never warnings or hash-less
fallbacks.

### Authenticated binary downloads

A binary platform entry may carry `auth` with `tokenEnv`, `origin`, `header`
(`Authorization` or `PRIVATE-TOKEN`), optional `scheme` (`Bearer` or `token`
for Authorization) and optional `accept: "application/octet-stream"`.
`origin` contains only scheme and host. Credentials are read through the named
environment variable at download time, never serialized, and stripped when a
redirect changes origin. SHA-256 remains mandatory. `pull-releases` generates
these references from source profiles; public downloads need no `auth`.
