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
  repositoryId: "1208393154",
  repositoryOwnerId: "249633469",
  runAttempt: "1",
  runId: "12345",
  runnerEnvironment: "github-hosted",
  serverUrl: "https://github.com",
  workflowInputs: { mode: "unstable", product_ref: "feature/product" },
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

test("split SLSA provenance binds supported inputs and both full source commits", () => {
  const statement = statementFor();
  const definition = statement.predicate.buildDefinition;
  assert.equal(statement.subject[0].name, purlFor(packageInfo.packageName, packageInfo.version));
  assert.deepEqual(statement.subject[0].digest, { sha512: packageInfo.sha512 });
  assert.equal(statement.predicateType, SLSA_V1);
  assert.equal(definition.buildType, GITHUB_WORKFLOW_BUILD_TYPE);
  assert.deepEqual(definition.externalParameters, {
    inputs: { mode: "unstable", product_ref: "feature/product" },
    workflow: {
      path: context.workflowPath,
      ref: context.controlRef,
      repository: `https://github.com/${context.repository}`,
    },
  });
  assert.deepEqual(definition.internalParameters.github, {
    event_name: context.eventName,
    repository_id: context.repositoryId,
    repository_owner_id: context.repositoryOwnerId,
  });
  assert.deepEqual(definition.resolvedDependencies, [
    {
      digest: { gitCommit: context.workflowSha },
      uri: `git+https://github.com/${context.repository}@${context.controlRef}`,
    },
    {
      digest: { gitCommit: context.productSha },
      uri: `git+https://github.com/${context.repository}@${context.productRef}`,
    },
  ]);
  assert.equal(
    statement.predicate.runDetails.metadata.invocationId,
    `https://github.com/${context.repository}/actions/runs/${context.runId}/attempts/${context.runAttempt}`,
  );
  assert.equal(validateStatement(statement, expected()), true);
});

test("split statement matches the incident sources and native npm GitHub fields", () => {
  const incidentContext = {
    ...context,
    productRef: "refs/heads/feat/config-stringify-options",
    productSha: "08330009d7d497d44a0b22ec6c14bfce99deaa45",
    runId: "47167539046",
    workflowInputs: { mode: "unstable", product_ref: "feat/config-stringify-options" },
    workflowSha: "528d1949aa366ccff46d7965eed28d86def0f571",
  };
  const statement = createSplitStatement({ ...packageInfo, context: incidentContext });
  const definition = statement.predicate.buildDefinition;
  assert.deepEqual(definition.internalParameters.github, {
    event_name: "workflow_dispatch",
    repository_id: "1208393154",
    repository_owner_id: "249633469",
  });
  assert.deepEqual(definition.resolvedDependencies, [
    {
      digest: { gitCommit: incidentContext.workflowSha },
      uri: "git+https://github.com/datamitsu/datamitsu@refs/heads/main",
    },
    {
      digest: { gitCommit: incidentContext.productSha },
      uri: "git+https://github.com/datamitsu/datamitsu@refs/heads/feat/config-stringify-options",
    },
  ]);
  assert.equal(
    validateStatement(statement, {
      ...packageInfo,
      context: incidentContext,
      mode: "split",
    }),
    true,
  );
});

test("automatic provenance matches npm CLI's native GitHub workflow statement shape", () => {
  const automaticContext = {
    ...context,
    mode: "automatic",
    productRef: context.controlRef,
    productSha: context.workflowSha,
    workflowInputs: { mode: "unstable", product_ref: "main" },
  };
  // Mirrors the workflow/v1 statement emitted by pinned npm CLI 12.2.3.
  const statement = {
    _type: "https://in-toto.io/Statement/v1",
    predicate: {
      buildDefinition: {
        buildType: GITHUB_WORKFLOW_BUILD_TYPE,
        externalParameters: {
          inputs: { mode: "unstable", product_ref: "main" },
          workflow: {
            path: automaticContext.workflowPath,
            ref: automaticContext.controlRef,
            repository: `${automaticContext.serverUrl}/${automaticContext.repository}`,
          },
        },
        internalParameters: {
          github: {
            event_name: automaticContext.eventName,
            repository_id: automaticContext.repositoryId,
            repository_owner_id: automaticContext.repositoryOwnerId,
          },
        },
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
  assert.deepEqual(statement.predicate.buildDefinition.internalParameters.github, {
    event_name: automaticContext.eventName,
    repository_id: automaticContext.repositoryId,
    repository_owner_id: automaticContext.repositoryOwnerId,
  });
  const historicStatement = structuredClone(statement);
  delete historicStatement.predicate.buildDefinition.internalParameters.github.repository_id;
  delete historicStatement.predicate.buildDefinition.internalParameters.github.repository_owner_id;
  assert.equal(
    validateStatement(historicStatement, {
      ...packageInfo,
      context: automaticContext,
      mode: "automatic",
    }),
    true,
  );
  assert.equal(
    validateStatement(statement, {
      ...packageInfo,
      context: automaticContext,
      mode: "automatic",
    }),
    true,
  );
  const tagRef = "refs/tags/v1.2.3";
  const tagContext = {
    ...automaticContext,
    controlRef: tagRef,
    eventName: "push",
    productRef: tagRef,
    workflowInputs: undefined,
    workflowRef: `${automaticContext.repository}/${automaticContext.workflowPath}@${tagRef}`,
  };
  const tagStatement = structuredClone(statement);
  const tagBuild = tagStatement.predicate.buildDefinition;
  delete tagBuild.externalParameters.inputs;
  tagBuild.externalParameters.workflow.ref = tagRef;
  tagBuild.resolvedDependencies[0].uri = `git+${automaticContext.serverUrl}/${automaticContext.repository}@${tagRef}`;
  tagStatement.predicate.buildDefinition.internalParameters.github.event_name = "push";
  assert.equal(
    validateStatement(tagStatement, {
      ...packageInfo,
      context: tagContext,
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

test("rejects unknown and altered split external inputs", () => {
  const valid = statementFor();
  const legacyProduct = structuredClone(valid);
  legacyProduct.predicate.buildDefinition.externalParameters.product = {
    ref: context.productRef,
    repository: `https://github.com/${context.repository}`,
    sha: context.productSha,
  };
  assert.throws(() => validateStatement(legacyProduct, expected()), /external parameters/);

  const unknownExternal = structuredClone(valid);
  unknownExternal.predicate.buildDefinition.externalParameters.vars = { MODE: "unstable" };
  assert.throws(() => validateStatement(unknownExternal, expected()), /external parameters/);

  const unknownWorkflow = structuredClone(valid);
  unknownWorkflow.predicate.buildDefinition.externalParameters.workflow.sha = context.workflowSha;
  assert.throws(() => validateStatement(unknownWorkflow, expected()), /workflow fields/);

  const missingInput = structuredClone(valid);
  delete missingInput.predicate.buildDefinition.externalParameters.inputs.product_ref;
  assert.throws(() => validateStatement(missingInput, expected()), /workflow input fields/);

  const unknownInput = structuredClone(valid);
  unknownInput.predicate.buildDefinition.externalParameters.inputs.provenance_mode = "split";
  assert.throws(() => validateStatement(unknownInput, expected()), /workflow input fields/);

  const alteredMode = structuredClone(valid);
  alteredMode.predicate.buildDefinition.externalParameters.inputs.mode = "split";
  assert.throws(() => validateStatement(alteredMode, expected()), /workflow inputs/);

  const normalizedProductRef = structuredClone(valid);
  normalizedProductRef.predicate.buildDefinition.externalParameters.inputs.product_ref =
    context.productRef;
  assert.throws(() => validateStatement(normalizedProductRef, expected()), /workflow inputs/);
});

test("rejects changed or ambiguous source dependencies", () => {
  const valid = statementFor();

  const wrongProductRef = structuredClone(valid);
  wrongProductRef.predicate.buildDefinition.resolvedDependencies[1].uri = `git+https://github.com/${context.repository}@refs/heads/other`;
  assert.throws(() => validateStatement(wrongProductRef, expected()), /resolved product commit/);

  const wrongProductSha = structuredClone(valid);
  wrongProductSha.predicate.buildDefinition.resolvedDependencies[1].digest.gitCommit = "d".repeat(
    40,
  );
  assert.throws(() => validateStatement(wrongProductSha, expected()), /resolved product commit/);

  const wrongControlSha = structuredClone(valid);
  wrongControlSha.predicate.buildDefinition.resolvedDependencies[0].digest.gitCommit = "d".repeat(
    40,
  );
  assert.throws(
    () => validateStatement(wrongControlSha, expected()),
    /trusted workflow source SHA/,
  );
  const swappedDependencies = structuredClone(valid);
  swappedDependencies.predicate.buildDefinition.resolvedDependencies.reverse();
  assert.throws(
    () => validateStatement(swappedDependencies, expected()),
    /workflow source before the product source/,
  );

  const extraDependency = structuredClone(valid);
  extraDependency.predicate.buildDefinition.resolvedDependencies.push(
    structuredClone(extraDependency.predicate.buildDefinition.resolvedDependencies[0]),
  );
  assert.throws(
    () => validateStatement(extraDependency, expected()),
    /workflow source before the product source/,
  );

  const unknownDependencyField = structuredClone(valid);
  unknownDependencyField.predicate.buildDefinition.resolvedDependencies[0].name = "ambiguous";
  assert.throws(
    () => validateStatement(unknownDependencyField, expected()),
    /workflow source before the product source/,
  );
});

test("rejects wrong trusted workflow identity and event", () => {
  const valid = statementFor();
  const wrongWorkflow = structuredClone(valid);
  wrongWorkflow.predicate.buildDefinition.externalParameters.workflow.ref = "refs/heads/other";
  assert.throws(() => validateStatement(wrongWorkflow, expected()), /trusted control identity/);

  const wrongEvent = structuredClone(valid);
  wrongEvent.predicate.buildDefinition.internalParameters.github.event_name = "pull_request";
  assert.throws(() => validateStatement(wrongEvent, expected()), /event/);
  const wrongRepositoryId = structuredClone(valid);
  wrongRepositoryId.predicate.buildDefinition.internalParameters.github.repository_id = "1";
  assert.throws(
    () => validateStatement(wrongRepositoryId, expected()),
    /repository IDs do not match/,
  );

  const missingOwnerId = structuredClone(valid);
  delete missingOwnerId.predicate.buildDefinition.internalParameters.github.repository_owner_id;
  assert.throws(() => validateStatement(missingOwnerId, expected()), /GitHub context fields/);
  const missingRepositoryId = structuredClone(valid);
  delete missingRepositoryId.predicate.buildDefinition.internalParameters.github.repository_id;
  assert.throws(() => validateStatement(missingRepositoryId, expected()), /GitHub context fields/);

  const wrongOwnerId = structuredClone(valid);
  wrongOwnerId.predicate.buildDefinition.internalParameters.github.repository_owner_id = "1";
  assert.throws(() => validateStatement(wrongOwnerId, expected()), /repository IDs do not match/);

  assert.throws(
    () => statementFor({ context: { repositoryOwnerId: "0" } }),
    /invalid GitHub repository owner ID/,
  );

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
