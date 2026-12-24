import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import {
  accessSync,
  chmodSync,
  constants,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { delimiter, dirname, isAbsolute, join, relative } from "node:path";
import { test, type TestContext } from "node:test";
import { pathToFileURL } from "node:url";

interface LauncherOptions {
  bin?: string;
  caller?: string | URL;
  cwd?: string;
  fallback?: string;
  mainScript?: string;
  path?: string;
  userAgent?: string;
}

type WithBinaryCommand = (args: string[], options?: LauncherOptions | string) => string[];

// Loaded through a computed specifier so the type checker does not need declarations for
// the plain JavaScript launcher.
const launcherModule = new URL("npm/datamitsu/get-exe.js", import.meta.url).href;

async function loadWithBinaryCommand(): Promise<WithBinaryCommand> {
  const loaded = (await import(launcherModule)) as { withBinaryCommand: WithBinaryCommand };
  return loaded.withBinaryCommand;
}

// User agents are always passed explicitly: an omitted one would fall back to the
// npm_config_user_agent of the process running these tests.
const npmAgent = "npm/10.9.0 node/v22.12.0 linux x64 workspaces/false";
const pnpmAgent = "pnpm/10.0.0 npm/? node/v22.12.0 linux x64";
const yarnAgent = "yarn/1.22.22 npm/? node/v22.12.0 linux x64";
const bunAgent = "bun/1.2.0 npm/? node/v22.12.0 linux x64";
const noAgent = "";

const npmLauncher = "npm exec --no -- datamitsu";
const pnpmLauncher = "pnpm exec datamitsu";

interface PackageSpec {
  bin: Record<string, string> | string;
  entry: string;
  name: string;
}

function binFile(name = "datamitsu"): string {
  return process.platform === "win32" ? `${name}.cmd` : name;
}

function recorded(command: string, ...args: string[]): string[] {
  return ["--binary-command", command, ...args];
}

const corePackage: PackageSpec = {
  bin: { datamitsu: "bin/index.js", dm: "bin/index.js" },
  entry: "bin/index.js",
  name: "@datamitsu/datamitsu",
};

const wrapperPackage: PackageSpec = {
  bin: { datamitsu: "bin/datamitsu.js", dm: "bin/datamitsu.js" },
  entry: "bin/datamitsu.js",
  name: "@company/config",
};

// A wrapper that also declares a bin name of its own. The shared names `datamitsu` and `dm`
// can be linked to either package; only the wrapper's own name is unambiguous.
const ownBinName = "datamitsu-config";
const ownBinWrapperPackage: PackageSpec = {
  bin: {
    datamitsu: "bin/datamitsu.js",
    dm: "bin/datamitsu.js",
    [ownBinName]: "bin/datamitsu.js",
  },
  entry: "bin/datamitsu.js",
  name: "@company/datamitsu-config",
};

interface Install {
  dir: string;
  entry: string;
}

interface ProjectOptions {
  // The package whose executable node_modules/.bin/datamitsu runs; null writes no bin.
  // Defaults to the wrapper when one is installed, otherwise the core.
  bin?: null | PackageSpec;
  manager?: "both" | "none" | "npm" | "pnpm";
  wrapper?: boolean | PackageSpec;
}

interface SplitShimTargets {
  // The target of the `$basedir_abs` exec branches.
  abs: string;
  // The `# cmd-shim-target=` comment; defaults to abs.
  comment?: string;
  // NODE_PATH entries; they name directories, not what runs.
  nodePath?: string[];
  // The target of the `$basedir_win` exec branches; defaults to abs.
  win?: string;
}

function fixtureRoot(t: TestContext): string {
  const root = mkdtempSync(join(tmpdir(), "datamitsu-launcher-"));
  t.after(() => rmSync(root, { force: true, recursive: true }));
  return root;
}

// installPackage lays out a copy of a package under nodeModules.
function installPackage(nodeModules: string, spec: PackageSpec): Install {
  const dir = join(nodeModules, ...spec.name.split("/"));
  writeFixture(join(dir, "package.json"), JSON.stringify({ bin: spec.bin, name: spec.name }));
  const entry = join(dir, ...spec.entry.split("/"));
  writeFixture(entry, "// fixture launcher\n");
  return { dir, entry };
}

// installPnpmPackage lays out spec as pnpm's isolated linker does: the files live in the
// virtual store, and node_modules/<name> is a relative symlink to them.
function installPnpmPackage(
  nodeModules: string,
  spec: PackageSpec,
  storeId = pnpmStoreId(spec),
): Install {
  const stored = installPackage(join(nodeModules, ".pnpm", storeId, "node_modules"), spec);
  const link = join(nodeModules, ...spec.name.split("/"));
  mkdirSync(dirname(link), { recursive: true });
  symlinkSync(relative(dirname(link), stored.dir), link);
  return stored;
}

// launchOf describes a launch of install's executable from cwd, with that executable as the
// script Node runs.
function launchOf(
  install: Install,
  cwd: string,
  userAgent: string,
  extra: LauncherOptions = {},
): LauncherOptions {
  return {
    caller: pathToFileURL(install.entry),
    cwd,
    mainScript: install.entry,
    userAgent,
    ...extra,
  };
}

// linkBin creates the relative symlink npm writes on POSIX systems.
function linkBin(nodeModules: string, spec: PackageSpec, name = "datamitsu"): string {
  const binDir = join(nodeModules, ".bin");
  mkdirSync(binDir, { recursive: true });
  const bin = join(binDir, binFile(name));
  symlinkSync(`../${spec.name}/${spec.entry}`, bin);
  return bin;
}

// makePnpmStoreProject lays out a pnpm project whose packages all live in the virtual store.
function makePnpmStoreProject(root: string, specs: PackageSpec[]) {
  const project = join(root, "project");
  writeFixture(join(project, "package.json"), JSON.stringify({ name: "fixture", private: true }));
  const nodeModules = join(project, "node_modules");
  writeManagerMetadata(nodeModules, "pnpm");
  const installs = specs.map((spec) => installPnpmPackage(nodeModules, spec));
  return { installs, nodeModules, project };
}

function makeProject(root: string, options: ProjectOptions = {}) {
  const project = join(root, "project");
  writeFixture(join(project, "package.json"), JSON.stringify({ name: "fixture", private: true }));
  const nodeModules = join(project, "node_modules");
  // A wrapper depends on the core, so the core is always installed next to it.
  const core = installPackage(nodeModules, corePackage);
  const wrapperSpec = options.wrapper === true ? wrapperPackage : options.wrapper || undefined;
  const wrapper = wrapperSpec ? installPackage(nodeModules, wrapperSpec) : undefined;
  const binOwner = options.bin === undefined ? (wrapperSpec ?? corePackage) : options.bin;
  if (binOwner !== null) {
    writeShim(nodeModules, binOwner);
  }
  writeManagerMetadata(nodeModules, options.manager ?? "npm");
  return { core, nodeModules, project, wrapper };
}

// The shims npm's generator (cmd-shim) writes for spec, in their shell and cmd forms.
function npmShims(spec: PackageSpec): Record<string, string> {
  const target = `../${spec.name}/${spec.entry}`;
  const windowsTarget = target.replaceAll("/", "\\");
  return {
    cmd: [
      "@ECHO off",
      "GOTO start",
      ":find_dp0",
      "SET dp0=%~dp0",
      "EXIT /b",
      ":start",
      "SETLOCAL",
      "CALL :find_dp0",
      "",
      `IF EXIST "%dp0%\\node.exe" (`,
      `  SET "_prog=%dp0%\\node.exe"`,
      ") ELSE (",
      `  SET "_prog=node"`,
      "  SET PATHEXT=%PATHEXT:;.JS;=;%",
      ")",
      "",
      `endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%"  "%dp0%\\${windowsTarget}" %*`,
      "",
    ].join("\r\n"),
    sh: [
      "#!/bin/sh",
      `basedir=$(dirname "$(echo "$0" | sed -e 's,\\\\,/,g')")`,
      "",
      "case `uname` in",
      "    *CYGWIN*|*MINGW*|*MSYS*)",
      "        if command -v cygpath > /dev/null 2>&1; then",
      '            basedir=`cygpath -w "$basedir"`',
      "        fi",
      "    ;;",
      "esac",
      "",
      `if [ -x "$basedir/node" ]; then`,
      `  exec "$basedir/node"  "$basedir/${target}" "$@"`,
      "else ",
      `  exec node  "$basedir/${target}" "$@"`,
      "fi",
      "",
    ].join("\n"),
  };
}

// The shims pnpm's generator writes for spec, in their shell and cmd forms.
function pnpmShims(spec: PackageSpec): Record<string, string> {
  const target = `../${spec.name}/${spec.entry}`;
  const windowsTarget = target.replaceAll("/", "\\");
  return {
    cmd: [
      "@SETLOCAL",
      "@IF NOT DEFINED NODE_PATH (",
      `  @SET "NODE_PATH=C:\\project\\node_modules\\.pnpm\\node_modules"`,
      ") ELSE (",
      `  @SET "NODE_PATH=C:\\project\\node_modules\\.pnpm\\node_modules;%NODE_PATH%"`,
      ")",
      `@IF EXIST "%~dp0\\node.exe" (`,
      `  "%~dp0\\node.exe"  "%~dp0\\${windowsTarget}" %*`,
      ") ELSE (",
      "  @SET PATHEXT=%PATHEXT:;.JS;=;%",
      `  node  "%~dp0\\${windowsTarget}" %*`,
      ")",
      "",
    ].join("\r\n"),
    sh: [
      "#!/bin/sh",
      `basedir=$(dirname "$(echo "$0" | sed -e 's,\\\\,/,g')")`,
      "",
      "case `uname` in",
      '    *CYGWIN*) basedir=`cygpath -w "$basedir"`;;',
      "esac",
      "",
      `if [ -z "$NODE_PATH" ]; then`,
      `  export NODE_PATH="/project/node_modules/.pnpm/node_modules"`,
      "else",
      `  export NODE_PATH="/project/node_modules/.pnpm/node_modules:$NODE_PATH"`,
      "fi",
      `if [ -x "$basedir/node" ]; then`,
      `  exec "$basedir/node"  "$basedir/${target}" "$@"`,
      "else",
      `  exec node  "$basedir/${target}" "$@"`,
      "fi",
      "",
    ].join("\n"),
  };
}

// A shell shim in the shape newer pnpm releases write: split POSIX quoting of each exec
// target, through the virtual store, with NODE_PATH and a trailing target comment.
function pnpmSplitShim(targets: SplitShimTargets): string {
  const win = targets.win ?? targets.abs;
  const comment = targets.comment ?? targets.abs;
  const nodePath = (targets.nodePath ?? ["../.pnpm/node_modules"])
    .map((path) => `"$basedir_abs"/'${path}'`)
    .join(":");
  return [
    "#!/bin/sh",
    `basedir=$(dirname "$(echo "$0" | sed -e 's,\\\\,/,g')")`,
    "exe=",
    "msys=",
    "case `uname` in",
    "    *CYGWIN*|*MINGW*|*MSYS*)",
    "        exe=1",
    "        msys=1",
    "        if command -v cygpath > /dev/null 2>&1; then",
    '            basedir_win=`cygpath -w "$basedir"`',
    "        fi",
    "    ;;",
    "esac",
    'basedir_abs=$(cd "$basedir" && pwd)',
    'if [ -z "$basedir_win" ]; then',
    '  basedir_win="$basedir_abs"',
    "fi",
    'if [ -z "$NODE_PATH" ]; then',
    `  export NODE_PATH=${nodePath}`,
    "else",
    `  export NODE_PATH=${nodePath}:"$NODE_PATH"`,
    "fi",
    `if [ -n "$exe" ] && [ -x "$basedir/node.exe" ]; then`,
    `  exec "$basedir/node.exe"  "$basedir_win"/'${win}' "$@"`,
    `elif [ -x "$basedir/node" ]; then`,
    `  exec "$basedir/node"  "$basedir_abs"/'${targets.abs}' "$@"`,
    `elif [ -n "$msys" ] && command -v node >/dev/null 2>&1; then`,
    `  exec node  "$basedir_win"/'${win}' "$@"`,
    "elif command -v node >/dev/null 2>&1; then",
    `  exec node  "$basedir_abs"/'${targets.abs}' "$@"`,
    `elif [ -n "$exe" ] && command -v node.exe >/dev/null 2>&1; then`,
    `  exec node.exe  "$basedir_win"/'${win}' "$@"`,
    "fi",
    `# cmd-shim-target=${comment}`,
    "",
  ].join("\n");
}

// pnpm's virtual store directory name for spec installed from a local tarball.
function pnpmStoreId(spec: PackageSpec): string {
  return `${spec.name.replace("/", "+")}@file+..+test-launcher.tgz`;
}

// spec's entry through pnpm's virtual store, relative to node_modules/.bin.
function pnpmStoreTarget(spec: PackageSpec, storeId = pnpmStoreId(spec)): string {
  return `../.pnpm/${storeId}/node_modules/${spec.name}/${spec.entry}`;
}

function present<T>(value: T | undefined): T {
  assert.ok(value !== undefined);
  return value;
}

// A package manager shim in the form npm's and pnpm's generators write.
function shimFor(spec: PackageSpec): string {
  return shimTo(`${spec.name}/${spec.entry}`);
}

// A minimal shell shim running target, a path below node_modules.
function shimTo(target: string): string {
  return `#!/bin/sh\nbasedir=$(dirname "$0")\nexec node "$basedir/../${target}" "$@"\n`;
}

function writeFixture(path: string, content: string): void {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
}

function writeManagerMetadata(
  nodeModules: string,
  manager: "both" | "none" | "npm" | "pnpm",
): void {
  if (manager === "npm" || manager === "both") {
    writeFixture(join(nodeModules, ".package-lock.json"), "{}\n");
  }
  if (manager === "pnpm" || manager === "both") {
    writeFixture(join(nodeModules, ".modules.yaml"), "layoutVersion: 5\n");
  }
}

function writeShim(nodeModules: string, spec: PackageSpec, name = "datamitsu"): void {
  writeFixture(join(nodeModules, ".bin", binFile(name)), shimFor(spec));
}

test("withBinaryCommand: an explicit --binary-command value is kept as given", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "pnpm", wrapper: true });
  const args = ["--binary-command", "custom launcher", "init"];
  assert.deepEqual(withBinaryCommand(args, launchOf(present(wrapper), project, pnpmAgent)), args);
});

test("withBinaryCommand: an explicit --binary-command=value is kept as given", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "pnpm", wrapper: true });
  const args = ["--binary-command=custom launcher", "init"];
  assert.deepEqual(withBinaryCommand(args, launchOf(present(wrapper), project, pnpmAgent)), args);
});

test("withBinaryCommand: arguments after -- are tool arguments and stay untouched", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { core, project } = makeProject(fixtureRoot(t), { manager: "npm" });
  const args = ["exec", "tool", "--", "--binary-command", "x", "--binary-command=y", "a b"];
  const copy = [...args];
  const result = withBinaryCommand(args, launchOf(core, project, npmAgent));
  assert.deepEqual(result, recorded(npmLauncher, ...copy));
  assert.deepEqual(args, copy, "input arguments are not mutated");
});

test("withBinaryCommand: a caller that does not identify itself gets its fallback", async () => {
  const withBinaryCommand = await loadWithBinaryCommand();
  // Without `caller`, only the core's own bin could be verified, and it is not the script
  // running these tests.
  assert.deepEqual(
    withBinaryCommand(["init"], "company-datamitsu"),
    recorded("company-datamitsu", "init"),
  );
  assert.deepEqual(
    withBinaryCommand(["init"], { userAgent: npmAgent }),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: a verified npm install of the core records npm exec --no", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { core, project } = makeProject(fixtureRoot(t), { manager: "npm" });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(core, project, npmAgent)),
    recorded(npmLauncher, "init"),
  );
});

test("withBinaryCommand: a verified pnpm install of the core records pnpm exec", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { core, project } = makeProject(fixtureRoot(t), { manager: "pnpm" });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(core, project, pnpmAgent)),
    recorded(pnpmLauncher, "init"),
  );
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(core, project, noAgent)),
    recorded(pnpmLauncher, "init"),
    "a verified install needs no user agent",
  );
});

test("withBinaryCommand: a pnpm workspace package can use the root executable shim", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const workspace = join(root, "workspace");
  const project = join(workspace, "packages", "app");
  writeFixture(
    join(workspace, "package.json"),
    JSON.stringify({ name: "workspace", private: true }),
  );
  writeFixture(join(workspace, "pnpm-workspace.yaml"), "packages:\n  - packages/*\n");
  writeFixture(join(project, "package.json"), JSON.stringify({ name: "app", private: true }));

  const nodeModules = join(workspace, "node_modules");
  writeManagerMetadata(nodeModules, "pnpm");
  const wrapper = installPnpmPackage(nodeModules, wrapperPackage);
  const binDir = join(nodeModules, ".bin");
  mkdirSync(binDir, { recursive: true });
  writeFixture(join(binDir, binFile()), pnpmSplitShim({ abs: pnpmStoreTarget(wrapperPackage) }));
  const workspacePath = join(nodeModules, ".bin");
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(wrapper, project, pnpmAgent)),
    recorded("datamitsu", "init"),
    "the workspace root is not inferred when pnpm did not place it on PATH",
  );

  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(wrapper, project, pnpmAgent, { path: workspacePath })),
    recorded(pnpmLauncher, "init"),
  );
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(wrapper, project, npmAgent, { path: workspacePath })),
    recorded("datamitsu", "init"),
    "an npm user agent still vetoes pnpm installation evidence",
  );
  const leafNodeModules = join(project, "node_modules");
  installPackage(leafNodeModules, corePackage);
  writeShim(leafNodeModules, corePackage);
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(wrapper, project, pnpmAgent, { path: workspacePath })),
    recorded("datamitsu", "init"),
    "a leaf bin shadows the workspace-root executable",
  );
});

test("withBinaryCommand: a nested pnpm workspace is a hard boundary", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const outer = join(root, "outer");
  const nested = join(outer, "packages", "nested");
  const project = join(nested, "apps", "app");
  writeFixture(join(outer, "package.json"), JSON.stringify({ name: "outer", private: true }));
  writeFixture(join(outer, "pnpm-workspace.yaml"), "packages:\n  - packages/*\n");
  writeFixture(join(nested, "package.json"), JSON.stringify({ name: "nested", private: true }));
  writeFixture(join(nested, "pnpm-workspace.yaml"), "packages:\n  - apps/*\n");
  writeFixture(join(project, "package.json"), JSON.stringify({ name: "app", private: true }));

  const outerNodeModules = join(outer, "node_modules");
  writeManagerMetadata(outerNodeModules, "pnpm");
  const wrapper = installPnpmPackage(outerNodeModules, wrapperPackage);
  const binDir = join(outerNodeModules, ".bin");
  mkdirSync(binDir, { recursive: true });
  writeFixture(join(binDir, binFile()), pnpmSplitShim({ abs: pnpmStoreTarget(wrapperPackage) }));

  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(wrapper, project, pnpmAgent)),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: generated npm and pnpm shims verify the caller", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const cases = [
    { agent: npmAgent, launcher: npmLauncher, manager: "npm", shims: npmShims },
    { agent: pnpmAgent, launcher: pnpmLauncher, manager: "pnpm", shims: pnpmShims },
  ] as const;
  for (const { agent, launcher, manager, shims } of cases) {
    for (const [form, shim] of Object.entries(shims(wrapperPackage))) {
      const { nodeModules, project, wrapper } = makeProject(join(root, manager, form), {
        bin: null,
        manager,
        wrapper: true,
      });
      writeFixture(join(nodeModules, ".bin", binFile()), shim);
      assert.deepEqual(
        withBinaryCommand(["init"], launchOf(present(wrapper), project, agent)),
        recorded(launcher, "init"),
        `${manager} ${form}`,
      );
    }
  }
});

test("withBinaryCommand: only a shim's dispatch can verify the target", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const target = `../${wrapperPackage.name}/${wrapperPackage.entry}`;
  const windowsTarget = target.replaceAll("/", "\\");
  const shims = [
    {
      dispatch: 'node "../other.js" "$@"',
      form: "shell",
      mentions: [`# "$basedir/${target}"`, `saved="$basedir/${target}"`],
      verified: npmShims(wrapperPackage).sh,
    },
    {
      dispatch: 'node "..\\other.js" %*',
      form: "cmd",
      mentions: [`@REM "%dp0%\\${windowsTarget}"`, `@SET saved="%dp0%\\${windowsTarget}"`],
      verified: npmShims(wrapperPackage).cmd,
    },
  ];
  for (const { dispatch, form, mentions, verified } of shims) {
    const { nodeModules, project, wrapper } = makeProject(join(root, form), {
      bin: null,
      manager: "npm",
      wrapper: true,
    });
    const bin = join(nodeModules, ".bin", binFile());
    const launch = launchOf(present(wrapper), project, npmAgent);
    writeFixture(bin, [...mentions, dispatch, ""].join("\n"));
    assert.deepEqual(withBinaryCommand(["init"], launch), recorded("datamitsu", "init"), form);

    const unrelated = mentions.map((line) => line.replace("datamitsu.js", "other.js"));
    writeFixture(bin, [...unrelated, verified].join("\n"));
    assert.deepEqual(withBinaryCommand(["init"], launch), recorded(npmLauncher, "init"), form);
  }
});

test("withBinaryCommand: a shim for a package sharing the path suffix records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  // The unscoped `config` shares the trailing path `config/bin/datamitsu.js` with
  // `@company/config`; both are installed in each project.
  const unscoped: PackageSpec = { ...wrapperPackage, name: "config" };
  const suffix = `${unscoped.name}/${unscoped.entry}`;
  const cases = [
    {
      agent: npmAgent,
      form: "npm sh of the scoped package",
      manager: "npm",
      scopedRuns: true,
      shim: npmShims(wrapperPackage).sh,
    },
    {
      agent: npmAgent,
      form: "npm cmd of the scoped package",
      manager: "npm",
      scopedRuns: true,
      shim: npmShims(wrapperPackage).cmd,
    },
    {
      agent: pnpmAgent,
      form: "pnpm sh of the scoped package",
      manager: "pnpm",
      scopedRuns: true,
      shim: pnpmShims(wrapperPackage).sh,
    },
    {
      agent: pnpmAgent,
      form: "pnpm cmd of the scoped package",
      manager: "pnpm",
      scopedRuns: true,
      shim: pnpmShims(wrapperPackage).cmd,
    },
    {
      agent: npmAgent,
      form: "nested copy",
      manager: "npm",
      scopedRuns: false,
      shim: shimTo(`${wrapperPackage.name}/node_modules/${suffix}`),
    },
    {
      agent: npmAgent,
      form: "longer file name",
      manager: "npm",
      scopedRuns: false,
      shim: shimTo(`${suffix}x`),
    },
  ] as const;
  for (const [index, { agent, form, manager, scopedRuns, shim }] of cases.entries()) {
    const { nodeModules, project, wrapper } = makeProject(join(root, String(index)), {
      bin: null,
      manager,
      wrapper: unscoped,
    });
    const scoped = installPackage(nodeModules, wrapperPackage);
    writeFixture(join(nodeModules, ".bin", binFile()), shim);
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(present(wrapper), project, agent)),
      recorded("datamitsu", "init"),
      form,
    );
    if (scopedRuns) {
      // The same shim is a verified launcher for the package it actually runs.
      assert.deepEqual(
        withBinaryCommand(["init"], launchOf(scoped, project, agent)),
        recorded(manager === "npm" ? npmLauncher : pnpmLauncher, "init"),
        form,
      );
    }
  }

  // The unscoped package's own shim still verifies it next to the scoped one.
  const own = makeProject(join(root, "own"), { bin: unscoped, manager: "npm", wrapper: unscoped });
  installPackage(own.nodeModules, wrapperPackage);
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(present(own.wrapper), own.project, npmAgent)),
    recorded(npmLauncher, "init"),
  );
});

test(
  "withBinaryCommand: pnpm's split-quoted shims through .pnpm verify the package they run",
  { skip: process.platform === "win32" },
  async (t) => {
    const withBinaryCommand = await loadWithBinaryCommand();
    const root = fixtureRoot(t);
    // `config` and `@company/config` share the name `config` and the path inside the package.
    const unscoped: PackageSpec = { ...wrapperPackage, name: "config" };

    for (const [runs, other] of [
      [wrapperPackage, unscoped],
      [unscoped, wrapperPackage],
    ] as const) {
      const dir = join(root, runs.name.replace("/", "+"));
      const { installs, nodeModules, project } = makePnpmStoreProject(dir, [
        corePackage,
        runs,
        other,
      ]);
      const [core, running, notRunning] = installs as [Install, Install, Install];
      writeFixture(
        join(nodeModules, ".bin", "datamitsu"),
        pnpmSplitShim({
          abs: pnpmStoreTarget(runs),
          nodePath: [`../.pnpm/${pnpmStoreId(runs)}/node_modules`, "../.pnpm/node_modules"],
        }),
      );

      for (const agent of [pnpmAgent, noAgent]) {
        assert.deepEqual(
          withBinaryCommand(["init"], launchOf(running, project, agent)),
          recorded(pnpmLauncher, "init"),
          `${runs.name} runs (${agent || "no agent"})`,
        );
      }
      assert.deepEqual(
        withBinaryCommand(["init"], launchOf(notRunning, project, pnpmAgent)),
        recorded("datamitsu", "init"),
        `${other.name} is not what the bin runs`,
      );
      assert.deepEqual(
        withBinaryCommand(["init"], launchOf(core, project, pnpmAgent)),
        recorded("datamitsu", "init"),
        "the core is not what the bin runs",
      );
      // The caller must still be the running script, and an inherited npm agent vetoes.
      assert.deepEqual(
        withBinaryCommand(
          ["init"],
          launchOf(running, project, pnpmAgent, { mainScript: notRunning.entry }),
        ),
        recorded("datamitsu", "init"),
      );
      assert.deepEqual(
        withBinaryCommand(["init"], launchOf(running, project, npmAgent)),
        recorded("datamitsu", "init"),
      );
      // An explicit flag is still kept as given.
      const explicit = ["--binary-command=custom launcher", "init"];
      assert.deepEqual(
        withBinaryCommand(explicit, launchOf(running, project, pnpmAgent)),
        explicit,
      );
    }
  },
);

test(
  "withBinaryCommand: pnpm split-quoted shims that do not run exactly the caller record the fallback",
  { skip: process.platform === "win32" },
  async (t) => {
    const withBinaryCommand = await loadWithBinaryCommand();
    const root = fixtureRoot(t);
    const lookalike: PackageSpec = { ...wrapperPackage, name: "@company/config-x" };
    const exact = pnpmStoreTarget(wrapperPackage);
    const coreTarget = pnpmStoreTarget(corePackage);
    const otherStoreId = "@company+config@2.0.0";
    const nested = `../.pnpm/${pnpmStoreId(wrapperPackage)}/node_modules/${wrapperPackage.name}/node_modules/${wrapperPackage.name}/${wrapperPackage.entry}`;
    const dotted = `../.pnpm/${pnpmStoreId(wrapperPackage)}/node_modules/../node_modules/${wrapperPackage.name}/${wrapperPackage.entry}`;

    const cases: { coreRuns?: boolean; form: string; shim: string }[] = [
      { form: "lookalike package", shim: pnpmSplitShim({ abs: pnpmStoreTarget(lookalike) }) },
      { form: "longer file name", shim: pnpmSplitShim({ abs: `${exact}x` }) },
      { form: "same suffix below a nested node_modules", shim: pnpmSplitShim({ abs: nested }) },
      { form: "unnormalized path", shim: pnpmSplitShim({ abs: dotted }) },
      {
        form: "another store copy of the same package",
        shim: pnpmSplitShim({ abs: pnpmStoreTarget(wrapperPackage, otherStoreId) }),
      },
      { form: "one branch runs the core", shim: pnpmSplitShim({ abs: exact, win: coreTarget }) },
      {
        coreRuns: true,
        form: "only the comment and NODE_PATH name the wrapper",
        shim: pnpmSplitShim({
          abs: coreTarget,
          comment: exact,
          nodePath: [`../.pnpm/${pnpmStoreId(wrapperPackage)}/node_modules`],
        }),
      },
      {
        form: "unsupported quoting of the split target",
        shim: pnpmSplitShim({ abs: exact }).replaceAll(`'${exact}'`, `"${exact}"`),
      },
    ];

    // Control: the exact form verifies in the same layout.
    const control = makePnpmStoreProject(join(root, "control"), [corePackage, wrapperPackage]);
    writeFixture(join(control.nodeModules, ".bin", "datamitsu"), pnpmSplitShim({ abs: exact }));
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(present(control.installs[1]), control.project, pnpmAgent),
      ),
      recorded(pnpmLauncher, "init"),
    );

    for (const [index, { coreRuns, form, shim }] of cases.entries()) {
      const { installs, nodeModules, project } = makePnpmStoreProject(join(root, String(index)), [
        corePackage,
        wrapperPackage,
        lookalike,
      ]);
      const [core, wrapper] = installs as [Install, Install, Install];
      // Files that each lookalike target names, so only the target itself is wrong.
      writeFixture(`${wrapper.entry}x`, "// longer\n");
      installPackage(
        join(
          nodeModules,
          ".pnpm",
          pnpmStoreId(wrapperPackage),
          "node_modules",
          ...wrapperPackage.name.split("/"),
          "node_modules",
        ),
        wrapperPackage,
      );
      installPackage(join(nodeModules, ".pnpm", otherStoreId, "node_modules"), wrapperPackage);
      writeFixture(join(nodeModules, ".bin", "datamitsu"), shim);

      assert.deepEqual(
        withBinaryCommand(["init"], launchOf(wrapper, project, pnpmAgent)),
        recorded("datamitsu", "init"),
        form,
      );
      if (coreRuns) {
        // The shim does run the core, which is verified.
        assert.deepEqual(
          withBinaryCommand(["init"], launchOf(core, project, pnpmAgent)),
          recorded(pnpmLauncher, "init"),
          form,
        );
      }
    }
  },
);

test("withBinaryCommand: a working directory below the project root finds the project", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "npm", wrapper: true });
  const nested = join(project, "src", "deep");
  mkdirSync(nested, { recursive: true });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(present(wrapper), nested, npmAgent)),
    recorded(npmLauncher, "init"),
  );
});

test("withBinaryCommand: a wrapper's own npm-local bin records npm exec --no", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "npm", wrapper: true });
  const installed = present(wrapper);
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(installed, project, npmAgent)),
    recorded(npmLauncher, "init"),
  );
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(installed, project, noAgent, { caller: installed.entry })),
    recorded(npmLauncher, "init"),
    "a caller given as a path works like a file URL",
  );
});

test("withBinaryCommand: lifecycle scripts are replayed only for matching bins", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const cases = [
    { agent: pnpmAgent, event: "datamitsu", expected: "pnpm run datamitsu", manager: "pnpm" },
    { agent: pnpmAgent, event: "dm", expected: pnpmLauncher, manager: "pnpm" },
    { agent: npmAgent, event: "datamitsu", expected: "npm run datamitsu --", manager: "npm" },
    { agent: yarnAgent, event: "datamitsu", expected: "yarn run datamitsu", manager: "none" },
    { agent: bunAgent, event: "datamitsu", expected: "bun run datamitsu", manager: "none" },
  ] as const;

  for (const { agent, event, expected, manager } of cases) {
    const { project, wrapper } = makeProject(join(root, agent.split("/")[0], event), {
      manager,
      wrapper: true,
    });
    writeFixture(
      join(project, "package.json"),
      JSON.stringify({
        name: "fixture",
        private: true,
        scripts: { datamitsu: "datamitsu --before-config ./consumer.config.js" },
      }),
    );
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(present(wrapper), project, agent, { lifecycleEvent: event }),
      ),
      recorded(expected, "init"),
      `${manager} lifecycle ${event}`,
    );
  }
});

const requireReplay = process.env.DATAMITSU_TEST_REQUIRE_REPLAY === "1";
for (const manager of ["npm", "pnpm", "yarn", "bun"] as const) {
  const managerKey = `DATAMITSU_TEST_${manager.toUpperCase()}`;
  const managerPath = process.env[managerKey];
  const nativePath = process.env.DATAMITSU_TEST_NATIVE;
  test(
    `${manager}: hook launcher reloads the package script's configuration`,
    {
      skip: !requireReplay && (!managerPath || !nativePath || process.platform === "win32"),
    },
    (t) => {
      assert.notEqual(process.platform, "win32", "Launcher smoke requires a POSIX host");
      for (const [key, path] of [
        [managerKey, managerPath],
        ["DATAMITSU_TEST_NATIVE", nativePath],
      ]) {
        assert.ok(path && isAbsolute(path), `Set ${key} to an absolute executable path`);
        accessSync(path, constants.X_OK);
      }
      const root = fixtureRoot(t);
      const project = join(root, "project");
      const source = join(root, "package");
      const entry = join(source, wrapperPackage.entry);
      const archive = join(root, "wrapper.tgz");
      writeFixture(
        join(source, "package.json"),
        JSON.stringify({
          bin: wrapperPackage.bin,
          name: wrapperPackage.name,
          type: "module",
          version: "1.0.0",
        }),
      );
      writeFixture(
        entry,
        `#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { withBinaryCommand } from ${JSON.stringify(launcherModule)};
execFileSync(process.env.TEST_NATIVE, withBinaryCommand(process.argv.slice(2), { caller: import.meta.url }), { stdio: "inherit" });
`,
      );
      chmodSync(entry, 0o755);
      writeFixture(
        join(project, "package.json"),
        JSON.stringify({
          dependencies: { [wrapperPackage.name]: "file:../wrapper.tgz" },
          name: "launcher-fixture",
          private: true,
          scripts: { datamitsu: "datamitsu --before-config ./extra.js", dm: "pnpm datamitsu" },
        }),
      );
      writeFixture(
        join(project, "extra.js"),
        `globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = input => ({
  ...input,
  managedConfigs: { "hook.txt": { scope: "git-root", content: () => facts().binaryCommand } },
});
`,
      );
      const env = {
        COPYFILE_DISABLE: "1",
        DATAMITSU_CACHE_DIR: join(project, "cache"),
        DATAMITSU_NO_OCI: "1",
        HOME: project,
        PATH: [dirname(present(managerPath)), dirname(process.execPath), "/usr/bin", "/bin"].join(
          delimiter,
        ),
        TEST_NATIVE: present(nativePath),
        YARN_CACHE_FOLDER: join(root, "yarn-cache"),
      };
      const run = (file: string, args: string[]) =>
        execFileSync(file, args, {
          cwd: project,
          encoding: "utf8",
          env,
          timeout: 15_000,
        });
      run("tar", ["-czf", archive, "-C", root, "package"]);
      run("git", ["init", "-q"]);
      const offline = manager === "npm" || manager === "pnpm" ? ["--offline"] : [];
      run(present(managerPath), ["install", "--ignore-scripts", ...offline]);
      const separator = manager === "npm" ? ["--"] : [];
      const entryScript = manager === "pnpm" ? "dm" : "datamitsu";
      run(present(managerPath), [
        "run",
        entryScript,
        ...separator,
        "config",
        "reconcile",
        "--skip-fix",
      ]);
      const command = readFileSync(join(project, "hook.txt"), "utf8").trim();
      assert.equal(command, `${manager} run datamitsu${manager === "npm" ? " --" : ""}`);
      const output = join(project, "hook.txt");
      rmSync(output);
      run("sh", ["-c", `${command} config reconcile --skip-fix`]);
      assert.equal(readFileSync(output, "utf8").trim(), command);
      if (manager === "pnpm") {
        run(present(managerPath), [
          "dm",
          "--binary-command",
          "explicit launcher",
          "config",
          "reconcile",
          "--skip-fix",
        ]);
        assert.equal(readFileSync(output, "utf8").trim(), "explicit launcher");
      }
    },
  );
}

test("withBinaryCommand: a wrapper's own pnpm-local bin records pnpm exec", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "pnpm", wrapper: true });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(present(wrapper), project, pnpmAgent)),
    recorded(pnpmLauncher, "init"),
  );
});

test("withBinaryCommand: a core bin next to a wrapper does not vouch for the wrapper", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);

  // The project's bin runs the core, which the wrapper depends on; the running wrapper is
  // not what the recorded launcher would run.
  const coreBin = makeProject(join(root, "core-bin"), {
    bin: corePackage,
    manager: "npm",
    wrapper: true,
  });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(present(coreBin.wrapper), coreBin.project, npmAgent)),
    recorded("datamitsu", "init"),
  );

  // The reverse: the project's bin runs the wrapper, so the core's own bin does not record
  // a launcher that would run the wrapper instead.
  const wrapperBin = makeProject(join(root, "wrapper-bin"), { manager: "npm", wrapper: true });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(wrapperBin.core, wrapperBin.project, npmAgent)),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: a wrapper's own bin name is verified while the core owns datamitsu", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const cases = [
    {
      agent: npmAgent,
      coreLauncher: npmLauncher,
      manager: "npm",
      own: `npm exec --no -- ${ownBinName}`,
    },
    {
      agent: pnpmAgent,
      coreLauncher: pnpmLauncher,
      manager: "pnpm",
      own: `pnpm exec ${ownBinName}`,
    },
  ] as const;
  for (const { agent, coreLauncher, manager, own } of cases) {
    // The shared `datamitsu` name runs the core, as npm laid it out for a project whose only
    // direct dependency was the wrapper; the wrapper's own name runs the wrapper.
    const { core, nodeModules, project, wrapper } = makeProject(join(root, manager), {
      bin: corePackage,
      manager,
      wrapper: ownBinWrapperPackage,
    });
    writeShim(nodeModules, ownBinWrapperPackage, ownBinName);
    const installed = present(wrapper);
    const ownOptions = { bin: ownBinName, fallback: ownBinName };

    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(installed, project, agent, ownOptions)),
      recorded(own, "init"),
      manager,
    );
    // Asked for the shared name, the wrapper is not what that bin runs: its fallback is kept.
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(installed, project, agent, { fallback: ownBinName })),
      recorded(ownBinName, "init"),
      manager,
    );
    // The core keeps its own verified launcher in the same project.
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(core, project, agent)),
      recorded(coreLauncher, "init"),
      manager,
    );
  }
});

test(
  "withBinaryCommand: npm symlinks for a shared datamitsu and a wrapper's own bin name",
  { skip: process.platform === "win32" },
  async (t) => {
    const withBinaryCommand = await loadWithBinaryCommand();
    const { core, nodeModules, project, wrapper } = makeProject(fixtureRoot(t), {
      bin: null,
      manager: "npm",
      wrapper: ownBinWrapperPackage,
    });
    const coreBin = linkBin(nodeModules, corePackage);
    const ownBin = linkBin(nodeModules, ownBinWrapperPackage, ownBinName);
    const installed = present(wrapper);
    const ownOptions = { bin: ownBinName, fallback: ownBinName };
    const ownLauncher = `npm exec --no -- ${ownBinName}`;

    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(installed, project, npmAgent, { ...ownOptions, mainScript: ownBin }),
      ),
      recorded(ownLauncher, "init"),
    );
    // `npm exec -- datamitsu` started the core here, so the wrapper is not the running script.
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(installed, project, npmAgent, { ...ownOptions, mainScript: coreBin }),
      ),
      recorded(ownBinName, "init"),
    );
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(core, project, npmAgent, { mainScript: coreBin })),
      recorded(npmLauncher, "init"),
    );
    // An old alias linked to the wrapper still records the wrapper's own bin name.
    const dmBin = linkBin(nodeModules, ownBinWrapperPackage, "dm");
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(installed, project, npmAgent, { ...ownOptions, mainScript: dmBin }),
      ),
      recorded(ownLauncher, "init"),
    );
  },
);

test("withBinaryCommand: the caller's package must declare the bin for that entry", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);

  // The package maps `datamitsu` to another file, so this entry is not that bin.
  const otherFile: PackageSpec = {
    ...wrapperPackage,
    bin: { datamitsu: "bin/other.js", dm: "bin/datamitsu.js" },
  };
  const mismatched = makeProject(join(root, "other-file"), { manager: "npm", wrapper: otherFile });
  writeFixture(join(present(mismatched.wrapper).dir, "bin", "other.js"), "// other\n");
  assert.deepEqual(
    withBinaryCommand(
      ["init"],
      launchOf(present(mismatched.wrapper), mismatched.project, npmAgent),
    ),
    recorded("datamitsu", "init"),
  );

  // A package that only declares `dm` is not recorded as `datamitsu`, even when a bin by
  // that name happens to run it; a caller that asks for `dm` gets `dm`.
  const dmOnly: PackageSpec = { ...wrapperPackage, bin: { dm: "bin/datamitsu.js" } };
  const aliased = makeProject(join(root, "dm-only"), { manager: "npm", wrapper: dmOnly });
  writeShim(aliased.nodeModules, dmOnly, "dm");
  const aliasedWrapper = present(aliased.wrapper);
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(aliasedWrapper, aliased.project, npmAgent)),
    recorded("datamitsu", "init"),
  );
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(aliasedWrapper, aliased.project, npmAgent, { bin: "dm" })),
    recorded("npm exec --no -- dm", "init"),
  );

  // A string bin is installed under the unscoped package name.
  const stringBin: PackageSpec = {
    bin: "bin/cli.js",
    entry: "bin/cli.js",
    name: "@company/datamitsu",
  };
  const unscoped = makeProject(join(root, "string-bin"), { manager: "pnpm", wrapper: stringBin });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(present(unscoped.wrapper), unscoped.project, pnpmAgent)),
    recorded(pnpmLauncher, "init"),
  );
});

test("withBinaryCommand: a nested package.json without a name is not the package", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "npm", wrapper: true });
  const installed = present(wrapper);
  writeFixture(join(installed.dir, "bin", "package.json"), JSON.stringify({ type: "module" }));
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(installed, project, npmAgent)),
    recorded(npmLauncher, "init"),
  );
});

test("withBinaryCommand: a caller that is not the running script records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { core, project, wrapper } = makeProject(fixtureRoot(t), { manager: "npm", wrapper: true });
  assert.deepEqual(
    withBinaryCommand(
      ["init"],
      launchOf(present(wrapper), project, npmAgent, { mainScript: core.entry }),
    ),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: an unsafe bin name records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), { manager: "npm", wrapper: true });
  assert.deepEqual(
    withBinaryCommand(
      ["init"],
      launchOf(present(wrapper), project, npmAgent, { bin: "datamitsu; touch x" }),
    ),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: an inherited user agent naming another manager falls back", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const pnpmProject = makeProject(join(root, "pnpm"), { manager: "pnpm", wrapper: true });
  for (const agent of [npmAgent, yarnAgent, bunAgent]) {
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(present(pnpmProject.wrapper), pnpmProject.project, agent),
      ),
      recorded("datamitsu", "init"),
      agent,
    );
  }
  const npmProject = makeProject(join(root, "npm"), { manager: "npm", wrapper: true });
  assert.deepEqual(
    withBinaryCommand(
      ["init"],
      launchOf(present(npmProject.wrapper), npmProject.project, pnpmAgent),
    ),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: Yarn and Bun installs do not infer a project launcher", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const cases = [
    { agent: yarnAgent, name: "yarn" },
    { agent: bunAgent, name: "bun" },
  ];
  for (const { agent, name } of cases) {
    const { project, wrapper } = makeProject(join(root, name), {
      manager: "none",
      wrapper: true,
    });
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(present(wrapper), project, agent)),
      recorded("datamitsu", "init"),
      name,
    );
  }
});

test("withBinaryCommand: a global wrapper run inside a project records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  // The project depends on the wrapper too, but the running copy is the global one.
  const { project } = makeProject(root, { manager: "pnpm", wrapper: true });
  const globalModules = join(root, "global", "lib", "node_modules");
  const globalWrapper = installPackage(globalModules, wrapperPackage);
  writeShim(globalModules, wrapperPackage);
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(globalWrapper, project, pnpmAgent)),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: a temporary npx copy records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const root = fixtureRoot(t);
  const project = join(root, "project");
  writeFixture(join(project, "package.json"), JSON.stringify({ name: "fixture", private: true }));
  const cacheModules = join(root, "npm-cache", "_npx", "0123abcd", "node_modules");
  installPackage(cacheModules, corePackage);
  const temporary = installPackage(cacheModules, wrapperPackage);
  writeManagerMetadata(cacheModules, "npm");
  writeShim(cacheModules, wrapperPackage);
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(temporary, project, npmAgent)),
    recorded("datamitsu", "init"),
  );
  // Run from the temporary directory itself: npx's own package root is still not the
  // project the working directory belongs to.
  const outside = join(root, "outside");
  mkdirSync(outside, { recursive: true });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(temporary, outside, npmAgent)),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: a stale install without its bin records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  const { project, wrapper } = makeProject(fixtureRoot(t), {
    bin: null,
    manager: "pnpm",
    wrapper: true,
  });
  assert.deepEqual(
    withBinaryCommand(["init"], launchOf(present(wrapper), project, pnpmAgent)),
    recorded("datamitsu", "init"),
  );
});

test("withBinaryCommand: missing or conflicting install metadata records the fallback", async (t) => {
  const withBinaryCommand = await loadWithBinaryCommand();
  for (const manager of ["none", "both"] as const) {
    const root = join(fixtureRoot(t), manager);
    const { project, wrapper } = makeProject(root, { manager, wrapper: true });
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(present(wrapper), project, noAgent)),
      recorded("datamitsu", "init"),
      manager,
    );
  }
});

test(
  "withBinaryCommand: a symlinked npm bin must resolve to the caller",
  { skip: process.platform === "win32" },
  async (t) => {
    const withBinaryCommand = await loadWithBinaryCommand();
    const root = fixtureRoot(t);

    const own = makeProject(join(root, "own"), { bin: null, manager: "npm", wrapper: true });
    const ownBin = linkBin(own.nodeModules, wrapperPackage);
    // npm runs the symlink itself, so the main script is the bin path.
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(present(own.wrapper), own.project, npmAgent, { mainScript: ownBin }),
      ),
      recorded(npmLauncher, "init"),
    );

    const core = makeProject(join(root, "core"), { bin: null, manager: "npm" });
    const coreBin = linkBin(core.nodeModules, corePackage);
    assert.deepEqual(
      withBinaryCommand(
        ["init"],
        launchOf(core.core, core.project, npmAgent, { mainScript: coreBin }),
      ),
      recorded(npmLauncher, "init"),
    );

    const other = makeProject(join(root, "other"), { bin: null, manager: "npm", wrapper: true });
    linkBin(other.nodeModules, corePackage);
    assert.deepEqual(
      withBinaryCommand(["init"], launchOf(present(other.wrapper), other.project, npmAgent)),
      recorded("datamitsu", "init"),
    );
  },
);

// A real consumer project, prepared outside this repository: both packages installed from
// their packed artifacts into a private npm project. Set DATAMITSU_LAUNCHER_CONSUMER to its
// root and DATAMITSU_LAUNCHER_WRAPPER to the wrapper's package name. DATAMITSU_LAUNCHER_CORE
// can select a source module, and DATAMITSU_LAUNCHER_EVENT simulates a matching package script.
// DATAMITSU_LAUNCHER_BIN names the wrapper's bin to check (default: datamitsu); a wrapper with
// a bin name of its own should be checked under that name, because the core's `datamitsu` can
// own node_modules/.bin/datamitsu. DATAMITSU_LAUNCHER_EXPECTED overrides the expected launcher
// (default: the npm one for that bin).
const consumer = process.env.DATAMITSU_LAUNCHER_CONSUMER;
const consumerWrapper = process.env.DATAMITSU_LAUNCHER_WRAPPER;
const consumerBin = process.env.DATAMITSU_LAUNCHER_BIN || "datamitsu";

test(
  "withBinaryCommand: an installed wrapper in a consumer project records its local launcher",
  {
    skip:
      consumer && consumerWrapper
        ? false
        : "set DATAMITSU_LAUNCHER_CONSUMER and DATAMITSU_LAUNCHER_WRAPPER to run",
  },
  async () => {
    const project = present(consumer);
    const wrapperName = present(consumerWrapper);
    const nodeModules = join(project, "node_modules");
    const wrapperDir = join(nodeModules, ...wrapperName.split("/"));
    const manifest = JSON.parse(readFileSync(join(wrapperDir, "package.json"), "utf8")) as {
      bin?: Record<string, string> | string;
    };
    const unscopedName = wrapperName.slice(wrapperName.lastIndexOf("/") + 1);
    const target =
      typeof manifest.bin === "string"
        ? unscopedName === consumerBin
          ? manifest.bin
          : undefined
        : manifest.bin?.[consumerBin];
    assert.ok(target, `${wrapperName} declares no ${consumerBin} bin`);
    const entry = realpathSync(join(wrapperDir, target));
    // The module path varies between the installed consumer and a source checkout.
    const launcherModule =
      process.env.DATAMITSU_LAUNCHER_CORE ??
      createRequire(pathToFileURL(entry)).resolve("@datamitsu/datamitsu/get-exe.js");
    const installed = (await import(pathToFileURL(launcherModule).href)) as {
      withBinaryCommand: WithBinaryCommand;
    };

    // npm runs a symlinked bin as the main script; a shim runs the entry itself.
    const bin = join(nodeModules, ".bin", binFile(consumerBin));
    const mainScript = lstatSync(bin).isSymbolicLink() ? bin : entry;
    const expected = process.env.DATAMITSU_LAUNCHER_EXPECTED ?? `npm exec --no -- ${consumerBin}`;
    assert.deepEqual(
      installed.withBinaryCommand(["init"], {
        bin: consumerBin,
        caller: pathToFileURL(entry),
        cwd: project,
        lifecycleEvent: process.env.DATAMITSU_LAUNCHER_EVENT,
        mainScript,
        userAgent: process.env.DATAMITSU_LAUNCHER_EVENT ? pnpmAgent : noAgent,
      }),
      recorded(expected, "init"),
    );
  },
);
