import assert from "node:assert/strict";
import { test } from "node:test";

import {
  createSplitStatement,
  GITHUB_WORKFLOW_BUILD_TYPE,
  purlFor,
  SLSA_V1,
  statementFromBundle,
  validateStatement,
} from "./npm-provenance.mjs";

const context = {
  controlRef: "refs/heads/main",
  eventName: "workflow_dispatch",
  mode: "split",
  productRef: "refs/heads/feature/product",
  productSha: "b".repeat(40),
  repository: "datamitsu/datamitsu",
  runAttempt: "1",
  runId: "12345",
  runnerEnvironment: "github-hosted",
  serverUrl: "https://github.com",
  workflowPath: ".github/workflows/release.yml",
  workflowRef: "datamitsu/datamitsu/.github/workflows/release.yml@refs/heads/main",
  workflowSha: "a".repeat(40),
};
const packageInfo = {
  packageName: "@datamitsu/datamitsu-linux-arm64",
  sha512: "c".repeat(128),
  version: "0.0.0-unstable.202612030719.12345.1",
};

function expected(mode = "split", changes = {}) {
  return {
    ...packageInfo,
    context: { ...context, mode, ...changes.context },
    mode,
  };
}

function statementFor(changes = {}) {
  const contextWithChanges = { ...context, ...changes.context };
  return createSplitStatement({
    ...packageInfo,
    ...changes.package,
    context: contextWithChanges,
  });
}

test("split SLSA provenance binds the package digest, product source and trusted workflow", () => {
  const statement = statementFor();
  assert.equal(statement.subject[0].name, purlFor(packageInfo.packageName, packageInfo.version));
  assert.deepEqual(statement.subject[0].digest, { sha512: packageInfo.sha512 });
  assert.equal(statement.predicateType, SLSA_V1);
  assert.equal(statement.predicate.buildDefinition.buildType, GITHUB_WORKFLOW_BUILD_TYPE);
  assert.equal(
    statement.predicate.buildDefinition.externalParameters.product.sha,
    context.productSha,
  );
  assert.equal(
    statement.predicate.buildDefinition.externalParameters.workflow.ref,
    context.controlRef,
  );
  assert.equal(
    statement.predicate.runDetails.metadata.invocationId,
    `https://github.com/${context.repository}/actions/runs/${context.runId}/attempts/${context.runAttempt}`,
  );
  assert.equal(validateStatement(statement, expected()), true);
});

test("automatic provenance is only valid when product and workflow SHAs match", () => {
  const automaticContext = {
    ...context,
    mode: "automatic",
    productRef: context.controlRef,
    productSha: context.workflowSha,
  };
  const statement = {
    _type: "https://in-toto.io/Statement/v1",
    predicate: {
      buildDefinition: {
        buildType: GITHUB_WORKFLOW_BUILD_TYPE,
        externalParameters: {
          workflow: {
            path: automaticContext.workflowPath,
            ref: automaticContext.controlRef,
            repository: `${automaticContext.serverUrl}/${automaticContext.repository}`,
          },
        },
        internalParameters: { github: { event_name: automaticContext.eventName } },
        resolvedDependencies: [
          {
            digest: { gitCommit: automaticContext.workflowSha },
            uri: `git+${automaticContext.serverUrl}/${automaticContext.repository}@${automaticContext.controlRef}`,
          },
        ],
      },
      runDetails: {
        builder: { id: "https://github.com/actions/runner/github-hosted" },
        metadata: {
          invocationId: `${automaticContext.serverUrl}/${automaticContext.repository}/actions/runs/${automaticContext.runId}/attempts/${automaticContext.runAttempt}`,
        },
      },
    },
    predicateType: SLSA_V1,
    subject: [
      {
        digest: { sha512: packageInfo.sha512 },
        name: purlFor(packageInfo.packageName, packageInfo.version),
      },
    ],
  };
  assert.equal(
    validateStatement(statement, {
      ...packageInfo,
      context: automaticContext,
      mode: "automatic",
    }),
    true,
  );
  assert.throws(
    () => validateStatement(statement, expected("automatic")),
    /cannot describe a split product SHA/,
  );
});

test("rejects missing and mismatched attested subjects", () => {
  const valid = statementFor();
  assert.throws(() => validateStatement({ ...valid, subject: [] }, expected()), /one subject/);
  assert.throws(
    () =>
      validateStatement(
        { ...valid, subject: [{ ...valid.subject[0], name: "pkg:npm/%40datamitsu/other@1.0.0" }] },
        expected(),
      ),
    /PURL mismatch/,
  );
  assert.throws(
    () =>
      validateStatement(
        { ...valid, subject: [{ ...valid.subject[0], digest: { sha512: "d".repeat(128) } }] },
        expected(),
      ),
    /SHA-512 mismatch/,
  );
});

test("rejects wrong product SHA/ref and wrong trusted workflow identity", () => {
  const valid = statementFor();
  const wrongProduct = structuredClone(valid);
  wrongProduct.predicate.buildDefinition.externalParameters.product.sha = "d".repeat(40);
  assert.throws(() => validateStatement(wrongProduct, expected()), /product source/);

  const wrongProductRef = structuredClone(valid);
  wrongProductRef.predicate.buildDefinition.resolvedDependencies[0].uri = `git+https://github.com/${context.repository}@refs/heads/other`;
  assert.throws(() => validateStatement(wrongProductRef, expected()), /resolved product commit/);

  const wrongWorkflow = structuredClone(valid);
  wrongWorkflow.predicate.buildDefinition.externalParameters.workflow.ref = "refs/heads/other";
  assert.throws(() => validateStatement(wrongWorkflow, expected()), /trusted control identity/);
  const wrongEvent = structuredClone(valid);
  wrongEvent.predicate.buildDefinition.internalParameters.github.event_name = "pull_request";
  assert.throws(() => validateStatement(wrongEvent, expected()), /event/);

  assert.throws(
    () => statementFor({ context: { workflowSha: "not-a-sha" } }),
    /invalid workflow SHA/,
  );
});

test("extracts an in-toto statement from the Sigstore signed envelope payload", () => {
  const statement = statementFor();
  const bundle = {
    // cspell:ignore dsse
    dsseEnvelope: {
      payload: Buffer.from(JSON.stringify(statement)).toString("base64"),
      payloadType: "application/vnd.in-toto+json",
    },
  };
  assert.deepEqual(statementFromBundle(bundle), statement);
  assert.throws(
    () => statementFromBundle({ dsseEnvelope: { payload: "e30=", payloadType: "text/plain" } }),
    /payload type/,
  );
});
