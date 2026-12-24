import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { basename, delimiter, dirname, join, relative, resolve } from "node:path";
import process from "node:process";

const [pnpm, core, platform, tinyexec] = process.argv.slice(2).map((path) => resolve(path));
if (process.argv.length !== 6 || basename(pnpm) !== "pnpm") {
  throw new Error(
    "Usage: node scripts/test-pnpm-launcher.mjs /path/to/pnpm CORE.tgz PLATFORM.tgz TINYEXEC.tgz",
  );
}

const fixture = realpathSync(mkdtempSync(join(tmpdir(), "datamitsu-pnpm-")));
const cache = join(fixture, "cache");
const env = {
  DATAMITSU_CACHE_DIR: cache,
  DATAMITSU_NO_OCI: "1",
  DATAMITSU_OFFLINE: "1",
  GIT_CONFIG_NOSYSTEM: "1", // cspell:ignore NOSYSTEM
  HOME: join(fixture, "home"),
  PATH: [dirname(pnpm), dirname(process.execPath), "/usr/bin", "/bin"].join(delimiter),
  XDG_CONFIG_HOME: join(fixture, "settings"),
};
const flags = ["--no-auto-config", "--config", "launcher.config.js"];
const run = (file, args, childEnv = env) =>
  execFileSync(file, args, {
    cwd: fixture,
    encoding: "utf8",
    env: childEnv,
    stdio: ["ignore", "pipe", "inherit"],
    timeout: 30_000,
  });

try {
  mkdirSync(env.HOME);
  run("git", ["init", "-q"]);
  writeFileSync(join(fixture, "package.json"), '{"name":"launcher-consumer","private":true}\n');
  copyFileSync(tinyexec, join(fixture, "tinyexec.tgz"));
  writeFileSync(
    join(fixture, "pnpm-workspace.yaml"),
    "overrides:\n  tinyexec: file:./tinyexec.tgz\n",
  );
  run(pnpm, [
    "add",
    "--offline",
    "--ignore-scripts",
    "--no-optional",
    "--store-dir",
    join(fixture, "store"),
    core,
    platform,
  ]);
  writeFileSync(
    join(fixture, "launcher.config.js"),
    `globalThis.getMinVersion = () => "0.0.0";
const { binaryCommand, binaryPath } = facts();
globalThis.getConfig = input => ({
  ...input,
  sharedStorage: { ...input.sharedStorage, "launcher-probe-binary": binaryPath },
  managedConfigs: { "launcher.txt": { scope: "git-root", content: () => binaryCommand } },
});\n`,
  );
  run(pnpm, ["exec", "datamitsu", ...flags, "init"]);
  const marker = JSON.parse(readFileSync(join(fixture, ".datamitsu", "launcher.json"), "utf8"));
  assert.equal(marker.command, "pnpm exec datamitsu");
  const binary = realpathSync(
    join(
      fixture,
      "node_modules",
      "@datamitsu",
      `datamitsu-${process.platform}-${process.arch}`,
      "datamitsu",
    ),
  );
  assert.equal(realpathSync(marker.binaryPath), binary);
  const [launcher, ...args] = marker.command.split(" ");
  const output = join(fixture, "launcher.txt");
  const reconcile = (childEnv) => {
    run(binary, [...flags, "config", "reconcile", "--skip-fix"], childEnv);
    assert.equal(readFileSync(output, "utf8"), marker.command);
  };
  reconcile(env);
  const version = run(launcher, [...args, "version"]);
  assert.match(version, /^datamitsu version /);

  // A machine shim binds its own cache; bake the consumer farm with the installed binary.
  const activation = run(binary, [
    "--no-auto-config",
    "source",
    "bash",
    "--config",
    "launcher.config.js",
  ]);
  const active = JSON.parse(
    run("/bin/bash", [
      "-c",
      'eval "$1" && exec "$2" -p "JSON.stringify(process.env)"',
      "bash",
      activation,
      process.execPath,
    ]),
  );
  const farm = relative(cache, active.DATAMITSU_FARM);
  assert.match(farm, /^cache\/configs\/[^/]+\/bin$/);
  assert.equal(active.PATH.split(delimiter)[0], active.DATAMITSU_FARM);
  unlinkSync(output);
  reconcile(active);
  assert.equal(run(launcher, [...args, "version"], active), version);
  const activeConfig = JSON.parse(run(launcher, [...args, ...flags, "config", "show"], active));
  assert.equal(realpathSync(activeConfig.sharedStorage["launcher-probe-binary"]), binary);
  console.log(`Packed pnpm launcher passed before and after source: ${pnpm}`);
} finally {
  rmSync(fixture, { force: true, recursive: true });
}
