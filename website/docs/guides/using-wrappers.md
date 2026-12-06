---
title: Using Wrapper Packages
description: How to install and use datamitsu wrapper packages in your projects
---

import ConfigEmbed from "@site/src/components/ConfigEmbed";

# Using Wrapper Packages

Wrapper packages are pre-configured bundles of tools and configurations distributed via package managers (npm, gem, pypi). They allow teams to standardize development tooling across all projects with a single dependency.

## What are Wrapper Packages?

Instead of configuring linters, formatters, and other tools separately in each project, you install a wrapper package that brings everything pre-configured:

```bash
# Traditional approach (manual per project)
npm install eslint prettier @typescript-eslint/parser @typescript-eslint/eslint-plugin
# Then create .eslintrc.js, .prettierrc, etc.

# With datamitsu wrapper
npm install @company/datamitsu-config
datamitsu config reconcile
# Everything configured automatically
```

Wrapper packages contain:

- Tool definitions (versions, download URLs, hashes)
- Pre-configured settings (ESLint rules, Prettier options, etc.)
- Managed project files (configs, ignore files, git hooks)
- Project-specific customization logic

## Installing a Wrapper Package

### Step 1: Install datamitsu

First, ensure you have the datamitsu binary installed. See [Installation](../getting-started/installation/index.md).

### Step 2: Install the Wrapper Package

Install your team's wrapper package as a dev dependency:

import Tabs from "@theme/Tabs";
import TabItem from "@theme/TabItem";

<Tabs>
  <TabItem value="pnpm" label="pnpm" default>

    ```bash
    pnpm add -D @company/datamitsu-config
    ```

  </TabItem>
  <TabItem value="npm" label="npm">

    ```bash
    npm install --save-dev @company/datamitsu-config
    ```

  </TabItem>
  <TabItem value="yarn" label="yarn">

    ```bash
    yarn add -D @company/datamitsu-config
    ```

  </TabItem>
  <TabItem value="bun" label="bun">

    ```bash
    bun add -D @company/datamitsu-config
    ```

  </TabItem>
  <TabItem value="deno" label="deno">

    ```bash
    deno add npm:@company/datamitsu-config
    ```

  </TabItem>
</Tabs>

The wrapper package typically includes a bin in its bin/ folder that wraps the core binary with `--before-config`.

The core package `@datamitsu/datamitsu`, which a wrapper depends on, also declares the bin
names `datamitsu` and `dm`. When a wrapper reuses those names, a package manager can link
`node_modules/.bin/datamitsu` to the core instead of the wrapper: npm 11 did so in a project
whose only direct dependency was the wrapper. The core then runs without the wrapper's base
configuration. A wrapper should therefore also declare a bin name of its own (the reference
wrapper uses `datamitsu-config`). Use that name whenever a command must run the wrapper; the
shared names stay convenient aliases where they do run it.

### Step 3: Initialize Tools

Download all configured tools:

```bash
# Using the wrapper's binary
npx datamitsu init

# Or if datamitsu is globally installed
datamitsu --before-config node_modules/@company/datamitsu-config/config/datamitsu.config.js init
```

This downloads and stores all binaries defined in the wrapper package.

If the wrapper declares a bin name of its own, run `init` through that name, for example
`npm exec --no -- datamitsu-config init` or `pnpm exec datamitsu-config init`, so that the
launcher `init` records is the wrapper and not the core.

### Step 4: Reconcile Managed Configs

Reconciliation writes managed files and then runs `datamitsu fix`. Preview the
changes without either action first:

```bash
npx datamitsu config reconcile --dry-run
```

Then reconcile the managed files:

```bash
npx datamitsu config reconcile
```

This creates config files (`.eslintrc.js`, `.prettierrc`, `.golangci.yml`, etc.)
in your project based on the wrapper's `managedConfigs` entries. It is separate
from `init`, which provisions the toolchain and `.datamitsu` links.

#### How hooks invoke datamitsu

Git hooks that the wrapper's managed `lefthook.yaml` writes invoke datamitsu
through `facts().binaryCommand`. That value resolves, in order:

1. the `--binary-command` flag (the wrapper shim injects it);
2. the `DATAMITSU_BINARY_COMMAND` environment variable;
3. the launcher marker `datamitsu init` wrote to `.datamitsu/launcher.json` —
   a per-machine record (git-ignored) of the command that ran init;
4. the binary's absolute path.

So a repository initialized through a wrapper renders hook commands through
the command that wrapper recorded, even when a later `datamitsu` runs directly,
and a native install records its own path. Re-run `init` through the wrapper's
own bin name after changing how datamitsu is invoked in a repository, and after
upgrading to a wrapper release that adds such a name; the marker refreshes on
every init. A marker written earlier can hold `npm exec --no -- datamitsu`, which
in an npm project may run the core.

Node wrappers should use `withBinaryCommand` from `@datamitsu/datamitsu/get-exe.js`,
identify their own executable with `caller`, and name a bin only they declare:

```js
const { getExePath, withBinaryCommand } = await import("@datamitsu/datamitsu/get-exe.js");

const args = withBinaryCommand(process.argv.slice(2), {
  bin: "company-datamitsu",
  caller: import.meta.url,
  fallback: "company-datamitsu",
});
// Spawn getExePath() with the wrapper's own flags (such as an absolute
// --before-config path) first, followed by args.
```

The options are:

- `caller` — the wrapper's bin module, as `import.meta.url` or a path;
- `bin` — the bin name a recorded launcher runs, `datamitsu` by default. The
  caller's `package.json` must map it to the caller. A wrapper should pass a name
  the core does not also declare;
- `fallback` — what is recorded when nothing is verified, `datamitsu` by
  default. A wrapper should pass its own bin name.

An explicit `--binary-command` (as `--binary-command <value>` or
`--binary-command=<value>`) before `--` is kept as given. Arguments after `--`
belong to the tool and are never read or changed.

Without an explicit flag, `pnpm exec <bin>` or `npm exec --no -- <bin>` is
recorded only when the files on disk show that the caller is the project's local
launcher:

- the caller is the script the Node process runs;
- the nearest `package.json` with a `name` above the caller is the caller's
  package, and its `bin` maps `<bin>` to the caller itself;
- the nearest directory with a `package.json`, at or above the working
  directory, has `node_modules/<package name>` resolving to that package;
- for pnpm, the nearest workspace root may supply `node_modules/.bin/<bin>` when
  pnpm places that directory on `PATH` and the leaf has no same-named bin. Its
  package link, shim and pnpm install metadata must pass the same checks. A nested
  `pnpm-workspace.yaml` is a boundary; npm still uses only the nearest package's
  `node_modules`.
- that project's `node_modules/.bin/<bin>` runs the caller: a symlink
  resolves to it, or every target a generated npm or pnpm shim runs resolves
  from `node_modules/.bin` to the caller and is named exactly
  `../<package name>/<path to the bin>`. In pnpm's split-quoted shell form
  (`exec … "$basedir_abs"/'<path>' "$@"`, and the same with `$basedir_win`),
  the path may instead be
  `../.pnpm/<store directory>/node_modules/<package name>/<path to the bin>`.
  Only supported shell `exec` and Windows cmd launch lines count as evidence.
  Comments and assignments, including `NODE_PATH`, do not. Windows cmd shims
  are recognized only with the `../<package name>/…` target; unsupported
  dispatch forms record the fallback;
- exactly one of pnpm's or npm's install metadata is present in that
  `node_modules`.

The recorded bin is the one the caller names, whichever of its package's bin
names started it, so a wrapper started through an alias such as `dm` still
records its own name. A project bin that runs a different package never counts:
the core installed next to a wrapper does not vouch for the wrapper, and the
reverse. The recorded forms run the installed binary: neither runs a package
script of the same name, and neither installs a package when the binary is
missing. The `npm_config_user_agent` variable is inherited by nested processes,
so it never selects a package manager on its own; when it names a different
manager than the install on disk, nothing is inferred. A global install, a
temporary `npx` or `pnpm dlx` copy, a Yarn or Bun project, and anything else that
cannot be verified record the fallback.

Keep the fallback a command that works wherever the wrapper is installed and
that runs the wrapper: a global install of a wrapper puts its own bin names on
`PATH`, so the wrapper's own bin name fits. A bare `datamitsu` can run a
separately installed core instead, and a package-manager command such as
`pnpm datamitsu` does not work outside the project.

A string in place of the options object is the fallback of a caller that does
not identify itself; such a wrapper always gets that fallback back. Cores that
accept `caller` export `binaryCommandApiVersion` (2 or later). Older published
cores do not necessarily export `withBinaryCommand` at all, so a wrapper cannot
reliably detect its way around them. Depend on a core version that provides this
API instead.

#### Verifying a wrapper's recorded launcher

Wrapper maintainers can check the whole chain against packed artifacts instead
of a development checkout:

1. Build and pack the core npm package (with the platform package for the
   host) and the wrapper, and install them into a new, private npm project with
   only the wrapper as a direct dependency, as a consumer would.
2. Check which package each bin runs: `node_modules/.bin/datamitsu` can run the
   core, while the wrapper's own bin name must run the wrapper.
3. From that project's root, run the wrapper's own bin directly, for example
   `./node_modules/.bin/datamitsu-config init`.
4. Read the `command` field of `.datamitsu/launcher.json`. For this npm
   project it is `npm exec --no -- <wrapper bin>`.
5. Run that command followed by `config show`. It goes through the same
   wrapper bin, which passes its absolute `--before-config` file, so the
   output contains the wrapper's base configuration.

In the datamitsu repository, `packaging/npm-launcher.test.ts` also checks such a
project on disk when `DATAMITSU_LAUNCHER_CONSUMER` is its root and
`DATAMITSU_LAUNCHER_WRAPPER` is the wrapper's package name.
`DATAMITSU_LAUNCHER_BIN` names the wrapper bin to check (default `datamitsu`;
set it to the wrapper's own bin name), and `DATAMITSU_LAUNCHER_EXPECTED`
overrides the expected launcher. Without them the test is skipped.

#### How reusable agent skills invoke datamitsu

Use the literal `{{datamitsu}} exec <app> -- <app-args>` in reusable skill
instructions. Before running it, replace only `{{datamitsu}}` with the verified
launcher for the project. Keep the tool arguments and their quoting unchanged.
This is an instruction for agents, not shell syntax or a config placeholder.

Use project instructions and package scripts to identify the launcher.
`.datamitsu/launcher.json` records a machine-local `command` hint from `init`.
When the wrapper could not verify a project-local install, the marker holds its
fallback, so record the full launcher explicitly with `--binary-command` if
needed. Run `init` and name the launcher through the wrapper's own bin, never
through the shared `datamitsu` bin: in a project that also installs the core,
`pnpm exec datamitsu` can run the core and skip the wrapper's base
configuration. For the reference wrapper, whose own bin is `datamitsu-config`:

```bash
pnpm exec datamitsu-config --binary-command "pnpm exec datamitsu-config" init
```

Another wrapper uses its own verified bin name in both places.

Verify that the launcher is already installed. Do not execute arbitrary text
from the marker or install a package just to resolve the placeholder.

### Step 5: Run Checks

Run linters and fixers:

```bash
# Fix automatically fixable issues
npx datamitsu fix

# Run lint checks
npx datamitsu lint

# Run both (fix first, then lint)
npx datamitsu check
```

## Using the Wrapper Package

Once installed, the wrapper package becomes your team's standard toolchain.

### Running Commands

Use the wrapper's `datamitsu` binary:

```bash
# All commands automatically use the wrapper config
npx datamitsu init
npx datamitsu config reconcile
npx datamitsu check
npx datamitsu exec golangci-lint run
```

### Integrating with npm Scripts

Add datamitsu commands to your `package.json`:

```json
{
  "scripts": {
    "lint": "datamitsu lint",
    "fix": "datamitsu fix",
    "check": "datamitsu check",
    "reconcile-config": "datamitsu config reconcile"
  }
}
```

Then run via your package manager:

```bash
npm run lint
npm run fix
npm run check
```

### Integrating with CI/CD

Pre-cache tools in Docker for fast CI builds:

```dockerfile
FROM node:20-alpine

# Install wrapper package globally
RUN npm install -g @company/datamitsu-config

# Download ALL tools to global cache
RUN datamitsu init --all

# This layer is cached - only re-runs when tools change

# Copy project files
COPY . /app
WORKDIR /app

# Run checks (tools already cached)
RUN datamitsu check
```

Only changed tools re-download on updates, dramatically speeding up CI builds.

:::tip
If you maintain the wrapper package itself (rather than just consuming it), you can publish a pre-built image instead of running `datamitsu init --all` at build time. `datamitsu devtools dockerfile` generates an optimized multi-stage Dockerfile with a digest-pinned base and one cacheable layer per tool. See [Generating a Docker image](/docs/how-to/maintain-wrapper#generating-a-docker-image-devtools-dockerfile).
:::

## Customizing Wrapper Configs

Wrapper packages provide opinionated defaults, but you can override them in your project.

### Project-Level Config

Create `datamitsu.config.ts` at your git root:

```typescript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

function getConfig(prev) {
  return {
    ...prev,
    apps: {
      ...prev.apps,
      // Disable a tool from the wrapper
      unwantedTool: undefined,

      // Override tool settings
      "golangci-lint": {
        ...prev.apps["golangci-lint"],
        operations: {
          lint: {
            args: ["run", "--timeout=10m"], // Longer timeout for this project
          },
        },
      },
    },
  };
}

globalThis.getConfig = getConfig;
globalThis.getMinVersion = () => "0.0.1";
```

### Replace Managed Config Files

Override the wrapper's managed config files by providing your own:

```typescript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

function getConfig(prev) {
  return {
    ...prev,
    managedConfigs: {
      ...prev.managedConfigs,
      ".eslintrc.js": {
        content: () => `
export default {
  // Your custom ESLint config
  rules: {
    "no-console": "error",
  },
};
`,
      },
    },
  };
}
globalThis.getConfig = getConfig;
```

### Add Project-Specific Tools

Extend the wrapper with tools unique to your project:

```typescript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

function getConfig(prev) {
  return {
    ...prev,
    apps: {
      ...prev.apps,
      "custom-linter": {
        binary: {
          binaries: {
            linux: {
              amd64: {
                glibc: {
                  url: "https://example.com/custom-linter-linux-amd64.tar.gz",
                  hash: "sha256:<digest>",
                  contentType: "tar.gz",
                  binaryPath: "custom-linter",
                },
              },
            },
          },
        },
      },
    },
    tools: {
      ...prev.tools,
      "custom-linter": {
        name: "custom-linter",
        operations: {
          lint: {
            app: "custom-linter",
            args: ["check"],
            scope: "repository",
          },
        },
      },
    },
  };
}
globalThis.getConfig = getConfig;
globalThis.getMinVersion = () => "0.0.1";
```

## Migration-Free Updates

One of datamitsu's key features is migration-free updates. Update your wrapper package without breaking your project customizations.

### How It Works

The patching mechanism merges new defaults with your project-specific changes:

1. **Wrapper provides base config** — Tool versions, default settings
2. **Your project customizes** — Overrides specific settings
3. **Wrapper updates** — New tool versions, new defaults
4. **Re-run reconciliation** — Customizations preserved, new defaults applied

### Example Workflow

```bash
# Initial install
npm install @company/datamitsu-config@1.0.0
datamitsu config reconcile

# Customize .eslintrc.js manually
# ... make changes ...

# Months later: wrapper updates
npm update @company/datamitsu-config  # Now 2.0.0

# Reconcile managed config changes, then run fix
datamitsu config reconcile

# Your customizations preserved
# New defaults from wrapper applied
```

### What Gets Updated

- **Tool versions** — Automatically updated to wrapper's versions
- **New tools** — Added to your project if configured in wrapper
- **Default configs** — Merged with your customizations
- **Ignore patterns** — Merged with existing patterns

### What Gets Preserved

- **Manual customizations** — Changes you made to generated files
- **Project-specific overrides** — Settings in `datamitsu.config.ts`
- **Custom tools** — Tools you added locally

## Finding Wrapper Packages

### Official Wrappers

- **[@shibanet0/datamitsu-config](https://github.com/shibanet0/datamitsu-config)** — Reference implementation with Go, TypeScript, Rust, Docker tooling

### Company Wrappers

Your company may provide internal wrapper packages:

- `@company/dev-standards` — Company-wide tool standards
- `@team/frontend-config` — Team-specific configurations
- `@project/shared-config` — Project template configurations

### Community Wrappers

Search on npm, rubygems, or pypi for third-party wrappers:

```bash
npm search datamitsu
```

## Example: Using shibanet0/datamitsu-config

Install the reference wrapper:

```bash
npm install --save-dev shibanet0/datamitsu-config
```

Initialize tools, optionally preview managed config changes, then reconcile them:

```bash
npx datamitsu init
npx datamitsu config reconcile --dry-run
npx datamitsu config reconcile
```

This installs and configures:

- **Go tools** — golangci-lint
- **TypeScript tools** — eslint, prettier, tsc
- **Docker tools** — hadolint
- **Shell tools** — shellcheck
- **Git hooks** — lefthook

All pre-configured with opinionated defaults.

Customize for your project:

```typescript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

// datamitsu.config.ts
function getConfig(prev) {
  return {
    ...prev,
    apps: {
      ...prev.apps,
      // Use stricter golangci-lint timeout
      "golangci-lint": {
        ...prev.apps["golangci-lint"],
        operations: {
          lint: {
            args: ["run", "--timeout=5m"],
          },
        },
      },
    },
  };
}

globalThis.getConfig = getConfig;
globalThis.getMinVersion = () => "0.0.1";
```

## Docker Optimization

Wrapper packages enable powerful Docker caching strategies.

### Pre-Cache All Tools

In your Dockerfile:

```dockerfile
FROM node:20-alpine

# Install wrapper globally
RUN npm install -g @company/datamitsu-config

# Download all tools (--all flag)
RUN datamitsu init --all

# This layer is cached until wrapper version changes
# Tools are stored in global cache, available to all projects

# Later: copy your project
COPY . /app
WORKDIR /app

# Install project dependencies
RUN npm install

# Run checks (tools already cached)
RUN datamitsu check
```

### Incremental Updates

When the wrapper updates:

- Only changed tools re-download
- Unchanged tools remain cached in the layer
- No full re-download on every build

This can reduce CI build times from minutes to seconds.

## Troubleshooting

### Wrapper Binary Not Found

If `npx datamitsu` doesn't work after installing the wrapper:

```bash
# Check if wrapper installed correctly
ls node_modules/@company/datamitsu-config/bin/datamitsu

# Use explicit path
./node_modules/.bin/datamitsu init

# Or install datamitsu globally
npm install -g @datamitsu/datamitsu
datamitsu --before-config node_modules/@company/datamitsu-config/config/datamitsu.config.js init
```

### Tool Versions Conflict

If the wrapper provides tool versions that conflict with your needs:

```typescript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

// Override specific tool version in datamitsu.config.ts
function getConfig(prev) {
  return {
    ...prev,
    apps: {
      ...prev.apps,
      "golangci-lint": {
        ...prev.apps["golangci-lint"],
        binary: {
          binaries: {
            linux: {
              amd64: {
                glibc: {
                  url: "https://github.com/golangci/golangci-lint/releases/download/v1.60.0/...",
                  hash: "sha256:<new-digest>",
                  contentType: "tar.gz",
                  binaryPath: "...",
                },
              },
            },
          },
        },
      },
    },
  };
}

globalThis.getConfig = getConfig;
globalThis.getMinVersion = () => "0.0.1";
```

### Managed Config Files Not Generated

If `datamitsu config reconcile` doesn't create expected files:

1. Check that the wrapper defines files under `managedConfigs`
2. Verify you're in a git repository (reconciliation only runs in git repos)
3. Check project type detection (managed config entries may be conditional)

### Cache Issues

Clear cache if tools behave unexpectedly:

```bash
# Clear project cache
datamitsu cache clear

# Clear all project caches
datamitsu cache clear --all

# Clear global store (binaries, runtimes)
datamitsu store clear
```

## Next Steps

- [Maintaining Wrapper Packages](../how-to/maintain-wrapper.md) — If you're maintaining a wrapper, learn about version update workflows
- [Creating Wrappers](../contributing/creating-wrappers.md) — Build your own wrapper package
- [Configuration API](../reference/configuration-api.md) — Full config reference for customization
- [CLI Commands](../reference/cli-commands.md) — Complete command reference
- [Core Concepts](../getting-started/core-concepts.md) — Understand datamitsu architecture

Wrapper packages are the key to datamitsu's value: install once, get everything configured. Build your team's wrapper to set the toolchain up once, for every repository that inherits it.

## Explore the reference wrapper

The reference wrapper `@shibanet0/datamitsu-config`, `0.6.3`,
captured on 2026-10-26: 117 apps across seven runtime families - native binary 78,
Node.js 15, Python 10, Bun 6, Go 4, JVM 3 and Shell 1. These are one maintainer's choices.
The orbit is illustrative; colors represent runtime membership.

<ConfigEmbed view="universe" />

[Open the full atlas](https://datamitsu.com/atlas.html).
See the [Config Inspector guide](config-inspector.md) to inspect or embed your own configuration.
