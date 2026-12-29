import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";

import {
  preparationOrder,
  promoteNonstableChannel,
  promoteStableChannel,
} from "./push-parsers-oci.mjs";

const SCRIPT = resolve(".github/scripts/push-parsers-oci.mjs");
const REGISTRY = process.env.PARSERS_REGISTRY || "ghcr.io";
const STABLE_REPO = "datamitsu/datamitsu-parsers";
const UNSTABLE_REPO = "datamitsu/datamitsu-parsers-unstable";
const PRE_CHANGE_MODULE = Buffer.from([0, 97, 115, 109, 1, 0, 0, 0]);
const PRE_CHANGE_MANIFEST = Buffer.from(
  '{"annotations":{"com.datamitsu.parsers-version":"0.0.0-unstable.45589539579.1","com.datamitsu.preparation-attempt":"1","com.datamitsu.preparation-run":"45589539579","org.opencontainers.image.description":"datamitsu WASM output-parser module","org.opencontainers.image.revision":"8f7f850fbed7d9beda1b15051d96a16561a20d79","org.opencontainers.image.source":"https://github.com/datamitsu/datamitsu"},"artifactType":"application/vnd.datamitsu.parsers.v1+wasm","config":{"digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","mediaType":"application/vnd.oci.empty.v1+json","size":2},"layers":[{"digest":"sha256:93a44bbb96c751218e4c00d479e4c14358122a389acca16205b1e4d0dc5f9476","mediaType":"application/wasm","size":8,"annotations":{"com.datamitsu.kind":"parser","com.datamitsu.parsers-version":"0.0.0-unstable.45589539579.1","org.opencontainers.image.title":"datamitsu_parsers_0.0.0-unstable.45589539579.1.wasm"}}],"mediaType":"application/vnd.oci.image.manifest.v1+json","schemaVersion":2}',
);

test("check-prepared accepts frozen pre-change preparation bytes", () => {
  const directory = mkdtempSync(join(tmpdir(), "parser-prepared-"));
  try {
    mkdirSync(join(directory, "dist"));
    const moduleName = "datamitsu_parsers_0.0.0-unstable.45589539579.1.wasm";
    writeFileSync(join(directory, "dist", moduleName), PRE_CHANGE_MODULE);
    const moduleHash = createHash("sha256").update(PRE_CHANGE_MODULE).digest("hex");
    writeFileSync(join(directory, "dist", "checksums.txt"), `${moduleHash}  ${moduleName}\n`);
    writeFileSync(join(directory, "dist", "parsers-oci-manifest.json"), PRE_CHANGE_MANIFEST);
    writeFileSync(
      join(directory, "dist", "parsers-oci.json"),
      `${JSON.stringify(
        {
          digest: `sha256:${createHash("sha256").update(PRE_CHANGE_MANIFEST).digest("hex")}`,
          module: "core",
          ref: `${REGISTRY}/${UNSTABLE_REPO}`,
          sha256: `sha256:${moduleHash}`,
          tag: "unstable-45589539579-1",
          version: "0.0.0-unstable.45589539579.1",
        },
        null,
        2,
      )}\n`,
    );
    const parserEnvironment = {
      ...process.env,
      IS_STABLE: "false",
      PARSER_VERSION: "0.0.0-unstable.45589539579.1",
      PREPARATION_ATTEMPT: "1",
      PREPARATION_RUN_ID: "45589539579",
      PREPARATION_SHA: "8f7f850fbed7d9beda1b15051d96a16561a20d79",
      UNSTABLE_TAG: "unstable-45589539579-1",
    };
    const result = spawnSync(process.execPath, [SCRIPT, "check-prepared"], {
      cwd: directory,
      encoding: "utf8",
      env: {
        ...parserEnvironment,
        GITHUB_RUN_NUMBER: "999",
        PREPARATION_RUN_NUMBER: "",
        PREPARATION_WORKFLOW_ID: "",
      },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      readFileSync(join(directory, "dist", "parsers-oci-manifest.json")),
      PRE_CHANGE_MANIFEST,
    );
    const run = (verb, ambientNumber, runNumber, workflowId) =>
      spawnSync(process.execPath, [SCRIPT, verb], {
        cwd: directory,
        encoding: "utf8",
        env: {
          ...parserEnvironment,
          GITHUB_RUN_NUMBER: ambientNumber,
          PREPARATION_RUN_NUMBER: runNumber,
          PREPARATION_WORKFLOW_ID: workflowId,
        },
      });
    const partial = run("prepare", "42", "42", "");
    assert.notEqual(partial.status, 0);
    assert.match(partial.stderr, /must be supplied together/);
    const producer = run("prepare", "42", "42", "17");
    assert.equal(producer.status, 0, producer.stderr);
    const receiver = run("check-prepared", "999", "42", "17");
    assert.equal(receiver.status, 0, receiver.stderr);
    const differentProducer = run("check-prepared", "999", "42", "18");
    assert.notEqual(differentProducer.status, 0);
    assert.match(differentProducer.stderr, /does not match the checked inputs/);
  } finally {
    rmSync(directory, { force: true, recursive: true });
  }
});
function artifact(version, run, attempt = 1, runNumber = run, workflowId = 1) {
  return Buffer.from(
    JSON.stringify({
      annotations: {
        "com.datamitsu.parsers-version": version,
        "com.datamitsu.preparation-attempt": String(attempt),
        "com.datamitsu.preparation-run": String(run),
        ...(runNumber === null
          ? {}
          : { "com.datamitsu.preparation-run-number": String(runNumber) }),
        ...(workflowId === null
          ? {}
          : { "com.datamitsu.preparation-workflow-id": String(workflowId) }),
      },
    }),
  );
}

function record(
  version,
  tag,
  run,
  { attempt = 1, runNumber = run, unstable = false, workflowId = 1 } = {},
) {
  const bytes = artifact(version, run, attempt, runNumber, workflowId);
  return {
    bytes,
    digest: `sha256:${createHash("sha256").update(bytes).digest("hex")}`,
    ref: `${REGISTRY}/${unstable ? UNSTABLE_REPO : STABLE_REPO}`,
    tag,
    version,
  };
}

function setup({ candidate, current, denied = false, missing = false } = {}) {
  const writes = [];
  const reads = [];
  const manifests = new Map();
  if (candidate) manifests.set(candidate.tag, candidate.bytes);
  if (current) {
    manifests.set(current.tag, current.bytes);
    manifests.set(current.channel, current.bytes);
  }
  const registry = {
    async getManifest(reference, options = {}) {
      reads.push(reference);
      if (denied && reference === (current?.channel ?? "preview")) {
        throw new Error("GET manifest denied: 403");
      }
      const bytes = manifests.get(reference);
      if (bytes) return bytes;
      if (options.allowMissing) return null;
      throw new Error(`GET manifest ${reference}: 404`);
    },
    async putManifest(reference, bytes) {
      writes.push(reference);
      manifests.set(reference, bytes);
      return `sha256:${createHash("sha256").update(bytes).digest("hex")}`;
    },
  };
  if (missing && candidate) manifests.delete(candidate.tag);
  return { reads, registry, writes };
}

test("stable promotion accepts a verified legacy latest without a v prefix", async () => {
  const candidate = record("v0.7.5", "0.7.5", 261);
  for (const version of ["0.6.2", "v0.6.2"]) {
    const current = { ...record(version, "0.6.2", 240), channel: "latest" };
    const { registry, writes } = setup({ candidate, current });
    await promoteStableChannel(registry, candidate.bytes, candidate);
    assert.deepEqual(writes, ["latest"]);
    assert.deepEqual(await registry.getManifest("latest"), candidate.bytes);
  }
});

test("stable promotion refuses an incumbent that differs from its versioned manifest", async () => {
  const candidate = record("v0.7.5", "0.7.5", 261);
  const current = { ...record("0.6.2", "0.6.2", 240), channel: "latest" };
  const { registry, writes } = setup({ candidate, current });
  const read = registry.getManifest.bind(registry);
  registry.getManifest = (tag, options) =>
    tag === current.tag ? Promise.resolve(artifact("0.6.2", 239)) : read(tag, options);
  await assert.rejects(
    promoteStableChannel(registry, candidate.bytes, candidate),
    /cannot verify the current parser latest pointer/,
  );
  assert.deepEqual(writes, []);
});

test("preview tags promote in the ordinary parser repository", async () => {
  const candidate = record("0.0.0-preview.202611251830.12.1", "preview-202611251830-12-1", 12);
  const { registry, writes } = setup({ candidate });
  await promoteNonstableChannel(registry, candidate.bytes, candidate);
  assert.deepEqual(writes, ["preview"]);
});

test("unstable promotion is confined to its sibling parser package", async () => {
  const candidate = record("0.0.0-unstable.202611251830.12.1", "unstable-202611251830-12-1", 12, {
    unstable: true,
  });
  const { registry, writes } = setup({ candidate });
  await promoteNonstableChannel(registry, candidate.bytes, candidate);
  assert.deepEqual(writes, ["unstable"]);
});

test("older preparation publishes no alias and equal verified identity is a no-op", async () => {
  const candidate = record("0.0.0-preview.202611251830.10.1", "preview-202611251830-10-1", 10);
  const currentVersion = "0.0.0-preview.202611251830.11.1";
  const currentTag = "preview-202611251830-11-1";
  const current = {
    bytes: artifact(currentVersion, 11),
    channel: "preview",
    tag: currentTag,
  };
  const older = setup({ candidate, current });
  await promoteNonstableChannel(older.registry, candidate.bytes, candidate);
  assert.deepEqual(older.writes, []);

  const same = record(currentVersion, currentTag, 11);
  const equal = setup({ candidate: same, current });
  await promoteNonstableChannel(equal.registry, same.bytes, same);
  assert.deepEqual(equal.writes, []);
});

test("preparation attempt breaks ties within one run", async () => {
  const candidate = record("0.0.0-preview.202611251830.12.2", "preview-202611251830-12-2", 12, {
    attempt: 2,
  });
  const currentVersion = "0.0.0-preview.202611251830.12.1";
  const currentTag = "preview-202611251830-12-1";
  const current = {
    bytes: artifact(currentVersion, 12, 1),
    channel: "preview",
    tag: currentTag,
  };
  const { registry, writes } = setup({ candidate, current });
  await promoteNonstableChannel(registry, candidate.bytes, candidate);
  assert.deepEqual(writes, ["preview"]);
});
test("run_number orders only within a workflow and precedes run_id/attempt", async () => {
  const candidate = record("0.0.0-preview.202611251830.900.9", "preview-202611251830-900-9", 900, {
    attempt: 9,
    runNumber: 42,
    workflowId: 77,
  });
  const current = {
    bytes: artifact("0.0.0-preview.202611251830.801.1", 801, 1, 43, 77),
    channel: "preview",
    tag: "preview-202611251830-801-1",
  };
  const { registry, writes } = setup({ candidate, current });
  await promoteNonstableChannel(registry, candidate.bytes, candidate);
  assert.deepEqual(writes, []);

  const otherWorkflow = setup({
    candidate,
    current: { ...current, bytes: artifact("0.0.0-preview.202611251830.801.1", 801, 1, 1, 78) },
  });
  await assert.rejects(
    promoteNonstableChannel(otherWorkflow.registry, candidate.bytes, candidate),
    /different workflows/,
  );
  assert.deepEqual(otherWorkflow.writes, []);
});

test("legacy incumbent maps run_id to workflow_id and run_number or fails closed", async () => {
  const candidate = record("0.0.0-preview.202611251830.12.1", "preview-202611251830-12-1", 12, {
    runNumber: 91,
    workflowId: 77,
  });
  const current = {
    bytes: artifact("0.0.0-preview.202611251830.11.1", 11, 1, null, null),
    channel: "preview",
    tag: "preview-202611251830-11-1",
  };
  const mapped = setup({ candidate, current });
  await promoteNonstableChannel(mapped.registry, candidate.bytes, candidate, async (runId) => {
    assert.equal(runId, 11n);
    return { runNumber: 90, workflowId: 77 };
  });
  assert.deepEqual(mapped.writes, ["preview"]);

  const unavailable = setup({ candidate, current });
  await assert.rejects(
    promoteNonstableChannel(unavailable.registry, candidate.bytes, candidate, async () => {
      throw new Error("ambiguous Actions run metadata");
    }),
    /ambiguous Actions run metadata/,
  );
  assert.deepEqual(unavailable.writes, []);
});

test("legacy run mapping accepts only successful canonical workflow runs", async () => {
  const originalFetch = globalThis.fetch;
  const originalToken = process.env.GITHUB_TOKEN;
  const originalRepository = process.env.GITHUB_REPOSITORY;
  const annotations = {
    "com.datamitsu.parsers-version": "0.0.0-preview.202611251830.11.1",
    "com.datamitsu.preparation-attempt": "1",
    "com.datamitsu.preparation-run": "11",
  };
  const response = (override = {}) =>
    new Response(
      JSON.stringify({
        conclusion: "success",
        head_repository: { full_name: "datamitsu/datamitsu" },
        id: 11,
        path: ".github/workflows/release.yml",
        repository: { full_name: "datamitsu/datamitsu" },
        run_number: 42,
        status: "completed",
        workflow_id: 77,
        ...override,
      }),
      { status: 200 },
    );
  try {
    process.env.GITHUB_TOKEN = "test-token";
    process.env.GITHUB_REPOSITORY = "datamitsu/datamitsu";
    globalThis.fetch = async (url, init) => {
      assert.match(url, /actions\/runs\/11$/);
      assert.equal(init.headers.Authorization, "Bearer test-token");
      return response();
    };
    assert.deepEqual(await preparationOrder(annotations), {
      attempt: 1n,
      runNumber: 42n,
      workflowId: 77n,
    });

    globalThis.fetch = async () => response({ path: ".github/workflows/untrusted.yml" });
    await assert.rejects(preparationOrder(annotations), /not a successful canonical release run/);
  } finally {
    globalThis.fetch = originalFetch;
    if (originalToken === undefined) delete process.env.GITHUB_TOKEN;
    else process.env.GITHUB_TOKEN = originalToken;
    if (originalRepository === undefined) delete process.env.GITHUB_REPOSITORY;
    else process.env.GITHUB_REPOSITORY = originalRepository;
  }
});

test("parser version must agree with immutable run identity", async () => {
  const candidate = record("0.0.0-preview.202611251830.12.1", "preview-202611251830-12-1", 13);
  const { registry, writes } = setup({ candidate });
  await assert.rejects(
    promoteNonstableChannel(registry, candidate.bytes, candidate),
    /version and preparation identity disagree/,
  );
  assert.deepEqual(writes, []);
});

test("equal preparation identity with different bytes fails closed", async () => {
  const version = "0.0.0-preview.202611251830.11.1";
  const tag = "preview-202611251830-11-1";
  const candidate = record(version, tag, 11, { workflowId: 77 });
  const current = {
    bytes: Buffer.from(
      JSON.stringify({
        annotations: {
          "com.datamitsu.parsers-version": "0.0.0-preview.202611251829.11.1",
          "com.datamitsu.preparation-attempt": "1",
          "com.datamitsu.preparation-run": "11",
          "com.datamitsu.preparation-run-number": "11",
          "com.datamitsu.preparation-workflow-id": "77",
        },
        changed: true,
      }),
    ),
    channel: "preview",
    tag: "preview-202611251829-11-1",
  };
  const { registry, writes } = setup({ candidate, current });

  await assert.rejects(
    promoteNonstableChannel(registry, candidate.bytes, candidate),
    /same parser preparation identity/,
  );
  assert.deepEqual(writes, []);
});

test("missing immutable candidate and denied current alias are not treated as absence", async () => {
  const candidate = record("0.0.0-preview.202611251830.12.1", "preview-202611251830-12-1", 12);
  const missing = setup({ candidate, missing: true });
  await assert.rejects(
    promoteNonstableChannel(missing.registry, candidate.bytes, candidate),
    /immutable parser tag .* is absent/,
  );
  assert.deepEqual(missing.writes, []);

  const prior = {
    bytes: artifact("0.0.0-preview.202611251830.11.1", 11),
    channel: "preview",
    tag: "preview-202611251830-11-1",
  };
  const denied = setup({ candidate, current: prior, denied: true });
  await assert.rejects(promoteNonstableChannel(denied.registry, candidate.bytes, candidate), /403/);
  assert.deepEqual(denied.writes, []);
});

test("mismatched immutable content and unverified pointer provenance block promotion", async () => {
  const candidate = record("0.0.0-preview.202611251830.12.1", "preview-202611251830-12-1", 12);
  const mismatched = setup({ candidate: { ...candidate, bytes: Buffer.from("different") } });
  await assert.rejects(
    promoteNonstableChannel(mismatched.registry, candidate.bytes, candidate),
    /does not match the prepared bytes/,
  );
  assert.deepEqual(mismatched.writes, []);

  const current = {
    bytes: Buffer.from("not-json"),
    channel: "preview",
    tag: "preview-202611251830-11-1",
  };
  const unknown = setup({ candidate, current });
  await assert.rejects(promoteNonstableChannel(unknown.registry, candidate.bytes, candidate));
  assert.deepEqual(unknown.writes, []);
});
