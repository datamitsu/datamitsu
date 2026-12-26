import { existsSync, lstatSync, readFileSync, realpathSync } from "node:fs";
import { createRequire } from "node:module";
import { basename, delimiter, dirname, join, posix, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

// The root of this package: get-exe.js sits next to package.json.
const packageRoot = dirname(fileURLToPath(import.meta.url));

// This package's own executable: the caller assumed when none is named.
const ownEntry = join(packageRoot, "bin", "index.js");

export function getExePath() {
  const extension = process.platform === "win32" ? ".exe" : "";
  const packageName = `@datamitsu/datamitsu-${process.platform}-${process.arch}`;
  const exeName = `datamitsu${extension}`;

  try {
    const require = createRequire(import.meta.url);
    const packageJson = require.resolve(`${packageName}/package.json`);
    const exePath = join(dirname(packageJson), exeName);

    if (existsSync(exePath)) {
      return exePath;
    }
  } catch {
    // Package not found
  }

  throw new Error(
    `datamitsu binary not found for platform ${process.platform}-${process.arch}.\n` +
      `Please make sure the package "${packageName}" is installed.\n` +
      `If you're seeing this error, try reinstalling: npm install @datamitsu/datamitsu`,
  );
}

/**
 * The calling convention of withBinaryCommand. Version 2 accepts an options object whose `caller`
 * names the calling executable. A wrapper that must also run with an older core reads this export
 * through a namespace import and passes only a string fallback when it is missing.
 */
export const binaryCommandApiVersion = 2;

/**
 * Launchers recorded for a verified project-local install. Normally these invoke the project's own
 * node_modules/.bin/<bin>; a verified lifecycle script is replayed to preserve its arguments.
 * Neither launcher installs a package when the bin is missing.
 */
const localLaunchers = new Map([
  [
    "npm",
    (
      /**
       * @type {string}
       */ bin,
    ) => `npm exec --no -- ${bin}`,
  ],
  [
    "pnpm",
    (
      /**
       * @type {string}
       */ bin,
    ) => `pnpm exec ${bin}`,
  ],
]);

// Package manager bin shims are a few hundred bytes; anything larger is not one.
const maxShimBytes = 64 * 1024;

// Match the complete launch line, not a quoted path in a comment or assignment.
const execLinePattern = /^exec\s/;

const shellExecPattern =
  /^exec\s+(?:"\$basedir\/node(?:\.exe)?"|node(?:\.exe)?)\s+"\$basedir\/([^"\\\r\n]+)"\s+"\$@"$/;
const splitExecPattern =
  /^exec\s+(?:"\$basedir\/node(?:\.exe)?"|node(?:\.exe)?)\s+"\$basedir_(?:abs|win)"\/'([^'"\\\r\n]+)'\s+"\$@"$/;
const quotedPnpmExecPattern =
  /^exec\s+(?:"\$basedir\/node(?:\.exe)?"|node(?:\.exe)?)\s+"\$basedir_(?:abs|win)\/([^"\\$`\r\n]+)"\s+"\$@"$/;
const npmCmdDispatchPrefix =
  /^endlocal\s*&\s*goto #_undefined_# 2>nul \|\| title %comspec%\s*&\s*/i;
const cmdDispatchPattern =
  /^(?:"%_prog%"|"%(?:dp0%|~dp0)\/?node(?:\.exe)?"|node(?:\.exe)?)\s+"%(?:dp0%|~dp0)\/?([^"%\r\n]+)"\s+%\*$/i;
const cmdForwardPattern = /\s%\*$/;
const cmdNonDispatchPattern = /^@?(?:rem(?:\s|$)|set\s|::)/i;

// pnpm's virtual store directory, relative to node_modules/.bin.
const pnpmStorePrefix = "../.pnpm/";

// A recorded bin name is later run as a command: plain characters only.
const binNamePattern = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;

// A package name becomes a path below node_modules: no traversal, no separators beyond a scope.
const packageNamePattern = /^(?:@[a-z0-9~-][a-z0-9._~-]*\/)?[a-z0-9~-][a-z0-9._~-]*$/;

/**
 * @typedef {object} BinaryCommandOptions
 * @property {string | URL} [caller] The calling executable, usually `import.meta.url` of the bin
 *   module. Defaults to this package's own `bin/index.js`.
 * @property {string} [bin] The bin name the project-local launcher runs. Defaults to `datamitsu`;
 *   the caller's package.json must map it to the caller.
 * @property {string} [fallback] Recorded when no project-local launcher is verified. Defaults to
 *   `datamitsu`.
 * @property {string | undefined} [userAgent] Defaults to `npm_config_user_agent`.
 * @property {string} [cwd] Test override for the working directory.
 * @property {string} [mainScript] Test override for the script Node runs (`process.argv[1]`).
 * @property {string} [lifecycleEvent] Test override for `npm_lifecycle_event`.
 */

/**
 * Preserve explicit core flags without confusing tool arguments with core flags.
 *
 * An explicit `--binary-command` (either form) before `--` wins, and the arguments are returned
 * unchanged. Arguments after `--` belong to the tool and are never read or changed.
 *
 * Otherwise the launcher is `pnpm exec <bin>` or `npm exec --no -- <bin>` only when the files on
 * disk show that the caller is the executable the project's own `node_modules/.bin/<bin>` runs:
 *
 * - The caller is the script this Node process runs;
 * - The nearest package.json with a name above the caller is the caller's package, and its `bin` maps
 *   `<bin>` to the caller;
 * - The nearest project at or above the working directory has that package, under its name, in
 *   node_modules, resolving to the running copy;
 * - That project's `node_modules/.bin/<bin>` runs the caller;
 * - The project's node_modules metadata names exactly one of npm and pnpm.
 *
 * Every other case records the fallback: a global install, a temporary npx or dlx copy, a Yarn or
 * Bun project, a project bin that runs another package, or anything else that cannot be verified.
 *
 * `userAgent` is never enough on its own: nested processes inherit it, so it only vetoes a manager
 * that disagrees with the install on disk.
 *
 * A string in place of `options` is the fallback of a caller that does not identify itself; only
 * this package's own bin can then be verified.
 *
 * @param {string[]} args
 * @param {BinaryCommandOptions | string} [options]
 * @returns {string[]}
 */
export function withBinaryCommand(args, options = {}) {
  const settings = typeof options === "string" ? { fallback: options } : (options ?? {});

  const separator = args.indexOf("--");
  const coreArgs = separator === -1 ? args : args.slice(0, separator);
  if (coreArgs.some((arg) => arg === "--binary-command" || arg.startsWith("--binary-command="))) {
    return args;
  }

  const fallback = settings.fallback ?? "datamitsu";
  const userAgent = Object.hasOwn(settings, "userAgent")
    ? settings.userAgent
    : process.env.npm_config_user_agent;
  return ["--binary-command", verifiedLocalLauncher(settings, userAgent) ?? fallback, ...args];
}

/**
 * Whether the project's bin entry runs the caller: a symlink must resolve to it, and a generated
 * shim must run it from every exec target it has (see shimRunsTarget), each target resolving from
 * node_modules/.bin to the caller itself.
 *
 * @param {string} bin
 * @param {string} entry
 * @param {string} shimTarget The caller's path relative to node_modules/.bin, with slashes.
 * @returns {boolean}
 */
function binRunsEntry(bin, entry, shimTarget) {
  let info;
  try {
    info = lstatSync(bin);
  } catch {
    return false;
  }
  if (info.isSymbolicLink()) {
    return realpathOrUndefined(bin) === entry;
  }
  if (!info.isFile() || info.size > maxShimBytes) {
    return false;
  }
  try {
    return shimRunsTarget(
      readFileSync(bin, "utf8"),
      dirname(bin),
      posix.normalize(shimTarget),
      entry,
    );
  } catch {
    return false;
  }
}

/**
 * @param {Record<string, unknown>} manifest
 * @param {string} dir
 * @param {string} binName
 * @param {string} entry
 * @returns {{ dir: string; name: string; entryPath: string } | undefined}
 */
function declaredBin(manifest, dir, binName, entry) {
  const name =
    /**
     * @type {string}
     */ (manifest.name);
  if (!packageNamePattern.test(name)) {
    return undefined;
  }
  const bin = manifest.bin;
  let target;
  if (typeof bin === "string") {
    // A string bin is installed under the package name without its scope.
    target = name.slice(name.lastIndexOf("/") + 1) === binName ? bin : undefined;
  } else if (bin !== null && typeof bin === "object" && Object.hasOwn(bin, binName)) {
    target =
      /**
       * @type {Record<string, unknown>}
       */ (bin)[binName];
  }
  if (typeof target !== "string" || realpathOrUndefined(resolve(dir, target)) !== entry) {
    return undefined;
  }
  return { dir, entryPath: relative(dir, entry).split(sep).join("/"), name };
}

/**
 * The package manager that laid out the project's node_modules, from the metadata each one writes
 * there. Missing or conflicting evidence names no manager.
 *
 * @param {string} nodeModules
 * @param {string} packageDir
 * @returns {"npm" | "pnpm" | undefined}
 */
function installingManager(nodeModules, packageDir) {
  const pnpm =
    existsSync(join(nodeModules, ".modules.yaml")) ||
    packageDir.includes(`${sep}node_modules${sep}.pnpm${sep}`);
  const npm = existsSync(join(nodeModules, ".package-lock.json"));
  if (pnpm === npm) {
    return undefined;
  }
  return pnpm ? "pnpm" : "npm";
}

/**
 * The nearest directory at or above cwd holding a package.json: the project whose node_modules/.bin
 * `npm exec` and `pnpm exec` run from.
 *
 * @param {string} cwd
 * @returns {string | undefined}
 */
function nearestPackageRoot(cwd) {
  let dir = resolve(cwd);
  while (!existsSync(join(dir, "package.json"))) {
    const parent = dirname(dir);
    if (parent === dir) {
      return undefined;
    }
    dir = parent;
  }
  return dir;
}

/**
 * The package that ships the caller: the nearest package.json with a name above the (resolved)
 * entry, never crossing a node_modules directory. A nested package.json without a name, such as
 * `{"type": "module"}`, is not a package boundary. The package must declare the bin under `binName`
 * and point it at the entry itself; another bin or another file of the same package does not
 * count.
 *
 * @param {string} entry Real path of the caller.
 * @param {string} binName
 * @returns {{ dir: string; name: string; entryPath: string } | undefined}
 */
function owningPackage(entry, binName) {
  let dir = dirname(entry);
  for (;;) {
    if (basename(dir) === "node_modules") {
      return undefined;
    }
    const manifest = readManifest(join(dir, "package.json"));
    if (manifest === null) {
      return undefined;
    }
    if (manifest !== undefined && typeof manifest.name === "string") {
      return declaredBin(manifest, dir, binName, entry);
    }
    const parent = dirname(dir);
    if (parent === dir) {
      return undefined;
    }
    dir = parent;
  }
}

/**
 * A file URL or path as an absolute path; undefined for anything else.
 *
 * @param {unknown} value
 * @returns {string | undefined}
 */
function pathOf(value) {
  try {
    if (value instanceof URL) {
      return fileURLToPath(value);
    }
    if (typeof value !== "string" || value === "") {
      return undefined;
    }
    return value.startsWith("file:") ? fileURLToPath(value) : resolve(value);
  } catch {
    return undefined;
  }
}

function pnpmWorkspaceRoot(project) {
  let dir = project;
  for (;;) {
    if (existsSync(join(dir, "pnpm-workspace.yaml"))) {
      return dir;
    }
    const parent = dirname(dir);
    if (parent === dir) {
      return undefined;
    }
    dir = parent;
  }
}

/**
 * @param {string} path
 * @returns {Record<string, unknown> | null | undefined} Undefined when absent, null when
 *   unreadable.
 */
function readManifest(path) {
  if (!existsSync(path)) {
    return undefined;
  }
  try {
    const parsed = JSON.parse(readFileSync(path, "utf8"));
    return parsed !== null && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

/**
 * @param {string | undefined} path
 * @returns {string | undefined}
 */
function realpathOrUndefined(path) {
  if (!path) {
    return undefined;
  }
  try {
    return realpathSync(path);
  } catch {
    return undefined;
  }
}

/**
 * Read only the target operand of a supported shell `exec` or cmd launch line. Unrecognized
 * dispatches fail closed, and all recognized branches must run the same file.
 *
 * @param {string} text
 * @param {string} binDir The directory holding the shim.
 * @param {string} target Normalized path relative to node_modules/.bin.
 * @param {string} entry Real path of the caller.
 * @returns {boolean}
 */
function shimRunsTarget(text, binDir, target, entry) {
  const runsEntry = (
    /**
     * @type {string}
     */ path,
  ) => realpathOrUndefined(join(binDir, path)) === entry;
  let matched = false;
  for (const line of text.split(/\r?\n/)) {
    const command = line.trim();
    const shell = execLinePattern.test(command);
    if (!shell && (!cmdForwardPattern.test(command) || cmdNonDispatchPattern.test(command))) {
      continue;
    }
    const pnpm = shell
      ? (splitExecPattern.exec(command) ?? quotedPnpmExecPattern.exec(command))
      : null;
    const path =
      pnpm?.[1] ??
      (shell
        ? shellExecPattern.exec(command)?.[1]
        : cmdDispatchPattern.exec(
            command.replace(/^@/, "").replace(npmCmdDispatchPrefix, "").replaceAll("\\", "/"),
          )?.[1]);
    if (path === undefined || !runsEntry(path)) {
      return false;
    }
    if (pnpm ? !splitTargetMatches(path, target) : path !== target) {
      return false;
    }
    matched = true;
  }
  return matched;
}

/**
 * Whether the literal path of a split-quoted pnpm exec target names the caller's package file:
 * target itself, or the same package path inside a single pnpm virtual store directory. The path
 * must already be normalized and relative.
 *
 * @param {string} path
 * @param {string} target Normalized `../<package name>/<path inside the package>`.
 * @returns {boolean}
 */
function splitTargetMatches(path, target) {
  if (path.startsWith("/") || posix.normalize(path) !== path) {
    return false;
  }
  if (path === target) {
    return true;
  }
  if (!target.startsWith("../")) {
    return false;
  }
  const suffix = `/node_modules/${target.slice("../".length)}`;
  if (!path.startsWith(pnpmStorePrefix) || !path.endsWith(suffix)) {
    return false;
  }
  const storeDir = path.slice(pnpmStorePrefix.length, path.length - suffix.length);
  return storeDir !== "" && storeDir !== "." && storeDir !== ".." && !storeDir.includes("/");
}

/**
 * @param {BinaryCommandOptions} settings
 * @param {string | undefined} userAgent
 * @returns {string | undefined}
 */
function verifiedLocalLauncher(settings, userAgent) {
  const binName = settings.bin ?? "datamitsu";
  if (typeof binName !== "string" || !binNamePattern.test(binName)) {
    return undefined;
  }

  const callerPath = settings.caller === undefined ? ownEntry : pathOf(settings.caller);
  const entry = realpathOrUndefined(callerPath);
  if (!entry) {
    return undefined;
  }
  // Only the program this process runs can vouch for where it is installed.
  if (realpathOrUndefined(settings.mainScript ?? process.argv[1]) !== entry) {
    return undefined;
  }

  const owner = owningPackage(entry, binName);
  if (!owner) {
    return undefined;
  }

  const project = nearestPackageRoot(settings.cwd ?? process.cwd());
  if (!project) {
    return undefined;
  }
  const candidates = [{ nodeModules: join(project, "node_modules"), workspaceRoot: false }];
  const workspace = pnpmWorkspaceRoot(project);
  if (workspace && workspace !== project) {
    candidates.push({ nodeModules: join(workspace, "node_modules"), workspaceRoot: true });
  }

  const lifecycleEvent = settings.lifecycleEvent ?? process.env.npm_lifecycle_event;
  const scripts = readManifest(join(project, "package.json"))?.scripts;
  const script =
    scripts && typeof scripts === "object" && Object.hasOwn(scripts, binName)
      ? Object.getOwnPropertyDescriptor(scripts, binName)?.value
      : undefined;
  const binPath = (nodeModules) =>
    join(nodeModules, ".bin", process.platform === "win32" ? `${binName}.cmd` : binName);
  let leafBinExists = false;
  try {
    lstatSync(binPath(candidates[0].nodeModules));
    leafBinExists = true;
  } catch (error) {
    if (error?.code !== "ENOENT" && error?.code !== "ENOTDIR") {
      return undefined;
    }
  }

  const agent = userAgent ? userAgent.split("/", 1)[0] : "";
  const pathEntries = (settings.path ?? process.env.PATH ?? "").split(delimiter);
  const workspaceCandidate = candidates.find((candidate) => candidate.workspaceRoot);
  const workspaceBin = workspaceCandidate
    ? realpathOrUndefined(join(workspaceCandidate.nodeModules, ".bin"))
    : undefined;
  const workspaceBinOnPath =
    workspaceBin !== undefined &&
    pathEntries.some((pathEntry) => {
      const pathRealpath = realpathOrUndefined(resolve(pathEntry || "."));
      return pathRealpath !== undefined && pathRealpath === workspaceBin;
    });
  for (const candidate of candidates) {
    if (candidate.workspaceRoot && leafBinExists) {
      return undefined;
    }
    const { nodeModules, workspaceRoot } = candidate;
    if (workspaceRoot && !workspaceBinOnPath) {
      continue;
    }
    if (realpathOrUndefined(join(nodeModules, ...owner.name.split("/"))) !== owner.dir) {
      continue;
    }
    if (!binRunsEntry(binPath(nodeModules), entry, `../${owner.name}/${owner.entryPath}`)) {
      continue;
    }

    const manager = installingManager(nodeModules, owner.dir);
    if (workspaceRoot && manager !== "pnpm") {
      continue;
    }
    if (
      lifecycleEvent === binName &&
      typeof script === "string" &&
      script.trimStart().split(/\s+/, 1)[0] === binName &&
      (manager ? agent === manager : agent === "yarn" || agent === "bun")
    ) {
      return `${agent} run ${binName}${agent === "npm" ? " --" : ""}`;
    }
    if (!manager || (agent !== "" && agent !== manager)) {
      continue;
    }
    const launcher = localLaunchers.get(manager)?.(binName);
    if (launcher) {
      return launcher;
    }
  }
  return undefined;
}
