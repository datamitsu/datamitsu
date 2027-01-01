import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const repositoryRoot = process.cwd();
const root = mkdtempSync(join(tmpdir(), "datamitsu-demo-publish-test-"));
const fixtureRoot = join(root, "fixture");
const fixtureScripts = join(fixtureRoot, "scripts");
const fixtureWebsite = join(fixtureRoot, "website");
const fixtureStatic = join(fixtureWebsite, "static");
const fixtureData = join(fixtureWebsite, "src", "data");
const publisher = resolve(fixtureScripts, "publish-demo.ts");
const capture = resolve(repositoryRoot, "scripts/capture-demo.ts");
const sourcePinPath = resolve(repositoryRoot, "scripts/demo-source.json");
const sourcePin = JSON.parse(readFileSync(sourcePinPath, "utf8"));
const revision = sourcePin.revision;

function currentManifest() {
  return readFileSync(join(fixtureData, "recordings.json"), "utf8");
}

function expectRejected(script, args, pattern, options = {}) {
  const result = runNode(script, args, options);
  assert.notEqual(result.status, 0, `expected command to reject: ${args.join(" ")}`);
  assert.match(`${result.stdout}\n${result.stderr}`, pattern);
}

function runNode(script, args = [], options = {}) {
  return spawnSync(process.execPath, [script, ...args], {
    cwd: repositoryRoot,
    encoding: "utf8",
    ...options,
  });
}

function writeStage(
  name,
  coldEvents = [
    [0, "o", "visible"],
    [1, "o", "complete"],
    [1, "x", "0"],
  ],
) {
  const stage = join(root, name);
  mkdirSync(stage);
  const metadata = {};
  for (const recording of ["cold", "warm", "scope"]) {
    const plan = sourcePin.recordings[recording];
    metadata[recording] = {
      cols: 112,
      command: plan.command,
      cwd: plan.cwd,
      poster: "npt:1.50",
      recordedAt: "1970-01-01",
      revision,
      rows: 24,
    };
    const events =
      recording === "cold"
        ? coldEvents
        : [
            [0, "o", "visible"],
            [1, "o", "complete"],
            [1, "x", "0"],
          ];
    const title =
      recording === "cold"
        ? "datamitsu check — cold start"
        : recording === "warm"
          ? "datamitsu check — cached"
          : "datamitsu lint — narrowed plan";
    const command = plan.cwd ? `cd ${plan.cwd} && ${plan.command}` : plan.command;
    const headerCommand = `(${command}); status=$?; printf '%s${String.fromCharCode(92)}n' "$status" > "$DATAMITSU_DEMO_STATUS"; exit "$status"`;
    const header = {
      command: headerCommand,
      height: 24,
      timestamp: 0,
      title,
      version: 2,
      width: 112,
    };
    writeFileSync(
      join(stage, `${recording}.cast`),
      [JSON.stringify(header), ...events.map((event) => JSON.stringify(event)), ""].join("\n"),
    );
  }
  writeFileSync(join(stage, "recordings.json"), JSON.stringify(metadata));
  return stage;
}

try {
  mkdirSync(fixtureScripts, { recursive: true });
  mkdirSync(fixtureStatic, { recursive: true });
  mkdirSync(fixtureData, { recursive: true });
  writeFileSync(join(fixtureRoot, "package.json"), JSON.stringify({ type: "module" }));
  for (const file of ["publish-demo.ts", "terminal-width.ts", "demo-source.json"]) {
    copyFileSync(resolve(repositoryRoot, "scripts", file), join(fixtureScripts, file));
  }

  const invalidType = writeStage("invalid-type", [
    [0, "o", "visible"],
    [0.5, "invalid", "payload"],
  ]);
  expectRejected(publisher, [invalidType], /invalid event/);

  const negativeTimestamp = writeStage("negative-time", [[-0.5, "o", "bad"]]);
  expectRejected(publisher, [negativeTimestamp], /invalid event/);

  const inputOnly = writeStage("input-only", [[0, "i", "typed input"]]);
  expectRejected(publisher, [inputOnly], /no visible output/);

  const noExit = writeStage("no-exit", [[0, "o", "visible"]]);
  expectRejected(publisher, [noExit], /no successful exit event/);

  const failedExit = writeStage("failed-exit", [
    [0, "o", "visible"],
    [1, "x", "1"],
  ]);
  expectRejected(publisher, [failedExit], /invalid event/);

  const invalidResize = writeStage("invalid-resize", [
    [0, "r", "80x24"],
    [1, "o", "visible"],
  ]);
  expectRejected(publisher, [invalidResize], /invalid event/);

  const wideOutput = writeStage("wide-output", [
    [0, "o", "a".repeat(113)],
    [1, "x", "0"],
  ]);
  expectRejected(publisher, [wideOutput], /wraps at 113 columns/);

  const ansiOnly = writeStage("ansi-only", [
    [0, "o", String.fromCharCode(27) + "[0m"],
    [1, "x", "0"],
  ]);
  expectRejected(publisher, [ansiOnly], /no visible output/);

  const cursorOnly = writeStage("cursor-only", [
    [0, "o", String.fromCharCode(27) + "[10C"],
    [1, "x", "0"],
  ]);
  expectRejected(publisher, [cursorOnly], /no visible output/);

  const tabOnly = writeStage("tab-only", [
    [0, "o", String.fromCharCode(9)],
    [1, "x", "0"],
  ]);
  expectRejected(publisher, [tabOnly], /no visible output/);

  const spacedEvent = writeStage("spaced-event");
  const spacedCast = join(spacedEvent, "cold.cast");
  writeFileSync(spacedCast, readFileSync(spacedCast, "utf8").replace("\n[", "\n ["));
  expectRejected(publisher, [spacedEvent], /invalid event/);

  const symlinkedMetadata = join(root, "symlinked-metadata");
  mkdirSync(symlinkedMetadata);
  const validMetadata = join(root, "valid-metadata.json");
  writeFileSync(validMetadata, JSON.stringify({ cold: {}, scope: {}, warm: {} }));
  let symlinkAvailable = true;
  try {
    symlinkSync(validMetadata, join(symlinkedMetadata, "recordings.json"));
  } catch (error) {
    if (process.platform !== "win32") throw error;
    symlinkAvailable = false;
  }
  if (symlinkAvailable) expectRejected(publisher, [symlinkedMetadata], /regular file/);

  expectRejected(capture, [], /Usage: node scripts\/capture-demo\.ts/);
  expectRejected(
    capture,
    [fixtureRoot, "--output-dir", "website/static"],
    /output task staging mount/,
  );
  expectRejected(capture, [fixtureRoot, "--output-dir", root], /output task staging mount/);
  let captureAliasAvailable = true;
  try {
    symlinkSync(resolve(repositoryRoot, "website/static"), join(root, "static-alias"));
  } catch (error) {
    if (process.platform !== "win32") throw error;
    captureAliasAvailable = false;
  }
  if (captureAliasAvailable) {
    expectRejected(
      capture,
      [fixtureRoot, "--output-dir", join(root, "static-alias")],
      /real staging directory/,
    );
  }
  expectRejected(
    capture,
    [fixtureRoot, "--output-dir", root, "--metadata", join(fixtureData, "recordings.json")],
    /metadata must stay beside/,
  );

  writeFileSync(join(fixtureData, "recordings.json"), JSON.stringify({ prior: true }));
  const validStage = writeStage("valid-stage");
  const outside = join(root, "outside.txt");
  writeFileSync(outside, "keep this file");
  let backupLinkAvailable = true;
  try {
    symlinkSync(outside, join(validStage, ".backup-cold.cast"));
  } catch (error) {
    if (process.platform !== "win32") throw error;
    backupLinkAvailable = false;
  }
  const validMetadataPath = join(validStage, "recordings.json");
  const metadataWithExtra = JSON.parse(readFileSync(validMetadataPath, "utf8"));
  metadataWithExtra.cold.unvalidated = "must not be published";
  writeFileSync(validMetadataPath, JSON.stringify(metadataWithExtra));
  const success = runNode(publisher, [validStage]);
  assert.equal(success.status, 0, `${success.stdout}\n${success.stderr}`);
  if (backupLinkAvailable) assert.equal(readFileSync(outside, "utf8"), "keep this file");
  const published = JSON.parse(currentManifest());
  assert.equal(Object.hasOwn(published.cold, "unvalidated"), false);
  for (const recording of ["cold", "warm", "scope"]) {
    const assetPath = published[recording].path;
    assert.match(assetPath, /^\/demo\/[a-f0-9-]+\/(cold|warm|scope)\.cast$/);
    assert.equal(
      readFileSync(join(fixtureStatic, assetPath.slice(1)), "utf8"),
      readFileSync(join(validStage, `${recording}.cast`), "utf8"),
    );
  }
  const previousManifest = currentManifest();
  const failureStage = writeStage("manifest-failure", [
    [0, "o", "replacement"],
    [1, "o", "new"],
    [1, "x", "0"],
  ]);
  const preload = join(root, "fail-manifest-rename.mjs");
  writeFileSync(
    preload,
    `import fs from "node:fs";\nimport { syncBuiltinESMExports } from "node:module";\n` +
      `const original = fs.renameSync;\nlet failed = false;\n` +
      `fs.renameSync = (source, target, ...args) => {\n` +
      `  if (!failed && String(target).endsWith("recordings.json")) { failed = true; throw new Error("Injected manifest rename failure"); }\n` +
      `  return original(source, target, ...args);\n};\nsyncBuiltinESMExports();\n`,
  );
  const failedPublication = spawnSync(
    process.execPath,
    ["--import", preload, publisher, failureStage],
    {
      cwd: repositoryRoot,
      encoding: "utf8",
    },
  );
  assert.notEqual(failedPublication.status, 0);
  assert.match(
    `${failedPublication.stdout}\\n${failedPublication.stderr}`,
    /Injected manifest rename failure/,
  );
  assert.equal(currentManifest(), previousManifest);
  assert.equal(readdirSync(join(fixtureStatic, "demo")).length, 1);
} finally {
  rmSync(root, { force: true, recursive: true });
}
