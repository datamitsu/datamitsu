import { lstat, mkdir, readFile, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { join } from "node:path";

export const SLSA_V1 = "https://slsa.dev/provenance/v1";
export const GITHUB_WORKFLOW_BUILD_TYPE =
  "https://slsa-framework.github.io/github-actions-buildtypes/workflow/v1";
export const GITHUB_OIDC_ISSUER = "https://token.actions.githubusercontent.com";
export const REPOSITORY = "datamitsu/datamitsu";
export const WORKFLOW_PATH = ".github/workflows/release.yml";
const STATEMENT_TYPE = "https://in-toto.io/Statement/v1";
const PAYLOAD_TYPE = "application/vnd.in-toto+json";
const ARCHIVES = [
  ...["darwin", "freebsd", "linux", "win32"].flatMap((platform) =>
    ["arm64", "x64"].map((arch) => `datamitsu-${platform}-${arch}.tgz`),
  ),
  "datamitsu.tgz",
];

const requireValue = (condition, message) => {
  if (!condition) throw new Error(message);
};
const hasExactKeys = (value, keys) =>
  value !== null &&
  typeof value === "object" &&
  !Array.isArray(value) &&
  Object.keys(value).length === keys.length &&
  keys.every((key) => Object.hasOwn(value, key));

function splitInputsFromContext(context) {
  const inputs = context.workflowInputs;
  requireValue(
    hasExactKeys(inputs, ["mode", "product_ref"]),
    "split provenance requires only the mode and product_ref workflow inputs",
  );
  requireValue(inputs.mode === "unstable", "split provenance requires unstable mode");
  requireValue(
    typeof inputs.product_ref === "string" &&
      inputs.product_ref.length > 0 &&
      context.productRef === `refs/heads/${inputs.product_ref}`,
    "raw product_ref input does not match the resolved product ref",
  );
  return inputs;
}

const isSha = (value) => typeof value === "string" && /^[0-9a-f]{40}$/.test(value);
const isSha512 = (value) => typeof value === "string" && /^[0-9a-f]{128}$/.test(value);
const isRunId = (value) => typeof value === "string" && /^[1-9]\d*$/.test(value);
const isGitHubId = (value) => typeof value === "string" && /^[1-9]\d*$/.test(value);
const validateSplitRepositoryIds = (context) => {
  requireValue(isGitHubId(context.repositoryId), "invalid GitHub repository ID");
  requireValue(isGitHubId(context.repositoryOwnerId), "invalid GitHub repository owner ID");
};
const isGitRef = (value) =>
  typeof value === "string" && /^refs\/(heads|tags)\/[A-Za-z0-9._/-]+$/.test(value);

export function createSplitStatement({ context, packageName, sha512, version }) {
  validateContext(context);
  validateSplitRepositoryIds(context);
  requireValue(
    context.eventName === "workflow_dispatch",
    "split provenance requires workflow_dispatch",
  );
  requireValue(
    context.productSha !== context.workflowSha,
    "split provenance requires a distinct product SHA",
  );
  requireValue(isSha512(sha512), "invalid npm archive SHA-512");
  const inputs = splitInputsFromContext(context);

  const repositoryUrl = `${context.serverUrl}/${context.repository}`;
  const invocationId = `${repositoryUrl}/actions/runs/${context.runId}/attempts/${context.runAttempt}`;
  return {
    _type: STATEMENT_TYPE,
    predicate: {
      buildDefinition: {
        buildType: GITHUB_WORKFLOW_BUILD_TYPE,
        externalParameters: {
          inputs: { mode: inputs.mode, product_ref: inputs.product_ref },
          workflow: {
            path: context.workflowPath,
            ref: context.controlRef,
            repository: repositoryUrl,
          },
        },
        internalParameters: {
          github: {
            event_name: context.eventName,
            repository_id: context.repositoryId,
            repository_owner_id: context.repositoryOwnerId,
          },
        },
        resolvedDependencies: [
          {
            digest: { gitCommit: context.workflowSha },
            uri: `git+${repositoryUrl}@${context.controlRef}`,
          },
          {
            digest: { gitCommit: context.productSha },
            uri: `git+${repositoryUrl}@${context.productRef}`,
          },
        ],
      },
      runDetails: {
        builder: { id: `${context.serverUrl}/actions/runner/${context.runnerEnvironment}` },
        metadata: { invocationId },
      },
    },
    predicateType: SLSA_V1,
    subject: [{ digest: { sha512 }, name: purlFor(packageName, version) }],
  };
}

export function purlFor(packageName, version) {
  const match = /^@datamitsu\/([a-z0-9][a-z0-9._-]*)$/.exec(packageName);
  requireValue(match, `invalid npm package name: ${packageName}`);
  requireValue(typeof version === "string" && version.length > 0, "invalid npm version");
  return `pkg:npm/%40datamitsu/${match[1]}@${version}`;
}

export function statementFromBundle(bundle) {
  // cspell:ignore dsse
  const envelope = bundle?.dsseEnvelope;
  requireValue(
    envelope?.payloadType === PAYLOAD_TYPE,
    "provenance bundle has an invalid envelope payload type",
  );
  requireValue(typeof envelope.payload === "string", "provenance bundle has no envelope payload");
  try {
    return JSON.parse(Buffer.from(envelope.payload, "base64").toString("utf8"));
  } catch (error) {
    throw new Error(`cannot decode provenance envelope payload: ${error.message}`, {
      cause: error,
    });
  }
}

export function validateContext(context) {
  requireValue(context?.repository === REPOSITORY, "unapproved provenance repository");
  requireValue(isSha(context.productSha), "invalid product SHA");
  requireValue(isSha(context.workflowSha), "invalid workflow SHA");
  requireValue(isGitRef(context.productRef), "invalid product ref");
  requireValue(isGitRef(context.controlRef), "invalid control ref");
  requireValue(isRunId(context.runId), "invalid workflow run ID");
  requireValue(isRunId(context.runAttempt), "invalid workflow attempt");
  requireValue(context.workflowPath === WORKFLOW_PATH, "unexpected trusted workflow path");
  requireValue(
    context.workflowRef === `${REPOSITORY}/${WORKFLOW_PATH}@${context.controlRef}`,
    "workflow ref does not match the trusted control ref",
  );
  requireValue(context.serverUrl === "https://github.com", "unexpected GitHub server URL");
  requireValue(
    context.runnerEnvironment === "github-hosted",
    "provenance requires a GitHub-hosted runner",
  );
  requireValue(
    context.eventName === "workflow_dispatch" || context.eventName === "push",
    "unsupported provenance event",
  );
  return context;
}

export function validateStatement(statement, { context, mode, packageName, sha512, version }) {
  validateContext(context);
  requireValue(statement?._type === STATEMENT_TYPE, "invalid in-toto statement type");
  requireValue(statement?.predicateType === SLSA_V1, "missing SLSA v1 provenance");
  requireValue(
    Array.isArray(statement.subject) && statement.subject.length === 1,
    "provenance must have one subject",
  );
  requireValue(
    statement.subject[0]?.name === purlFor(packageName, version),
    "provenance subject PURL mismatch",
  );
  requireValue(
    statement.subject[0]?.digest?.sha512 === sha512,
    "provenance subject SHA-512 mismatch",
  );

  const repositoryUrl = `${context.serverUrl}/${context.repository}`;
  const predicate = statement.predicate;
  const definition = predicate?.buildDefinition;
  const parameters = definition?.externalParameters;
  const workflow = parameters?.workflow;
  requireValue(definition?.buildType === GITHUB_WORKFLOW_BUILD_TYPE, "unexpected SLSA build type");
  requireValue(
    workflow?.ref === context.controlRef &&
      workflow?.repository === repositoryUrl &&
      workflow?.path === context.workflowPath,
    "SLSA workflow does not match trusted control identity",
  );
  requireValue(
    predicate?.runDetails?.builder?.id ===
      `${context.serverUrl}/actions/runner/${context.runnerEnvironment}`,
    "SLSA builder is not the expected GitHub-hosted runner",
  );
  const invocationId = `${repositoryUrl}/actions/runs/${context.runId}/attempts/${context.runAttempt}`;
  requireValue(
    predicate?.runDetails?.metadata?.invocationId === invocationId,
    "SLSA invocation does not match this workflow run",
  );
  requireValue(
    definition?.internalParameters?.github?.event_name === context.eventName,
    "SLSA event does not match this workflow run",
  );

  const dependencies = definition.resolvedDependencies;
  requireValue(Array.isArray(dependencies), "SLSA resolved dependencies are missing");
  const hasDependency = (ref, sha) =>
    dependencies.some(
      (dependency) =>
        dependency?.uri === `git+${repositoryUrl}@${ref}` && dependency?.digest?.gitCommit === sha,
    );
  requireValue(
    hasDependency(context.controlRef, context.workflowSha),
    "SLSA does not identify the trusted workflow source SHA",
  );

  if (mode === "automatic") {
    requireValue(
      dependencies.length === 1,
      "automatic provenance must have one workflow source dependency",
    );
    requireValue(
      context.productSha === context.workflowSha,
      "automatic provenance cannot describe a split product SHA",
    );
    requireValue(
      hasDependency(context.controlRef, context.productSha),
      "automatic SLSA provenance does not match the product SHA",
    );
    return true;
  }
  requireValue(mode === "split", "unknown provenance mode");
  validateSplitRepositoryIds(context);
  const internalParameters = definition?.internalParameters;
  requireValue(hasExactKeys(internalParameters, ["github"]), "unexpected SLSA internal parameters");
  const github = internalParameters.github;
  requireValue(
    hasExactKeys(github, ["event_name", "repository_id", "repository_owner_id"]),
    "unexpected SLSA GitHub context fields",
  );
  requireValue(
    github.repository_id === context.repositoryId &&
      github.repository_owner_id === context.repositoryOwnerId,
    "SLSA repository IDs do not match trusted GitHub context",
  );
  const expectedInputs = splitInputsFromContext(context);
  requireValue(
    hasExactKeys(parameters, ["inputs", "workflow"]),
    "unexpected SLSA external parameters",
  );
  requireValue(
    hasExactKeys(workflow, ["path", "ref", "repository"]),
    "unexpected SLSA workflow fields",
  );
  requireValue(
    hasExactKeys(parameters.inputs, ["mode", "product_ref"]),
    "unexpected SLSA workflow input fields",
  );
  requireValue(
    parameters.inputs.mode === expectedInputs.mode &&
      parameters.inputs.product_ref === expectedInputs.product_ref,
    "SLSA workflow inputs do not match workflow_dispatch",
  );
  requireValue(
    context.productSha !== context.workflowSha,
    "split provenance requires a distinct product SHA",
  );
  requireValue(
    hasDependency(context.productRef, context.productSha),
    "SLSA does not identify the resolved product commit",
  );
  const expectedDependencies = [
    {
      digest: { gitCommit: context.workflowSha },
      uri: `git+${repositoryUrl}@${context.controlRef}`,
    },
    {
      digest: { gitCommit: context.productSha },
      uri: `git+${repositoryUrl}@${context.productRef}`,
    },
  ];
  const matchesDependency = (dependency, expected) =>
    hasExactKeys(dependency, ["digest", "uri"]) &&
    hasExactKeys(dependency.digest, ["gitCommit"]) &&
    dependency.uri === expected.uri &&
    dependency.digest.gitCommit === expected.digest.gitCommit;
  requireValue(
    dependencies.length === expectedDependencies.length &&
      matchesDependency(dependencies[0], expectedDependencies[0]) &&
      matchesDependency(dependencies[1], expectedDependencies[1]),
    "split provenance must identify the workflow source before the product source",
  );
  return true;
}

async function createBundles(npmCliRoot, outputDir, input) {
  await ensureTufCache(input);
  const { sigstore } = await npmModules(npmCliRoot);
  requireValue(
    typeof process.env.ACTIONS_ID_TOKEN_REQUEST_URL === "string",
    "GitHub OIDC request URL is unavailable",
  );
  requireValue(
    typeof process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN === "string",
    "GitHub OIDC request token is unavailable",
  );
  requireValue(
    input.context?.mode === "split",
    "custom SLSA bundles are only for split product commits",
  );
  requireValue(
    Array.isArray(input.packages) && input.packages.length > 0,
    "no npm archives selected for provenance",
  );
  const filenames = input.packages.map((pkg) => pkg.filename);
  requireValue(
    new Set(filenames).size === filenames.length &&
      filenames.every((name) => ARCHIVES.includes(name)),
    "invalid npm provenance package inventory",
  );
  const dirStat = await lstat(outputDir);
  requireValue(
    dirStat.isDirectory() && (dirStat.mode & 0o077) === 0,
    "provenance output directory must be private and not a symlink",
  );

  for (const pkg of input.packages) {
    const statement = createSplitStatement({ ...pkg, context: input.context });
    const bundle = await sigstore.attest(Buffer.from(JSON.stringify(statement)), PAYLOAD_TYPE);
    await sigstore.verify(bundle, {
      certificateIdentityURI: `${input.context.serverUrl}/${input.context.workflowRef}`,
      certificateIssuer: GITHUB_OIDC_ISSUER,
      tufCachePath: input.tufCachePath,
    });
    const decoded = statementFromBundle(bundle);
    validateStatement(decoded, { ...pkg, context: input.context, mode: "split" });
    await writeFile(
      join(outputDir, pkg.filename.replace(/\.tgz$/, ".sigstore.json")),
      `${JSON.stringify(bundle)}\n`,
      { flag: "wx", mode: 0o600 },
    );
  }
  return { packages: filenames };
}

async function ensureTufCache(input) {
  if (input.tufCachePath) {
    await mkdir(input.tufCachePath, { mode: 0o700, recursive: true });
  }
}
async function main() {
  const [command, npmCliRoot, outputDir] = process.argv.slice(2);
  const input = await readStdin();
  let result;
  switch (command) {
    case "sign": {
      result = await createBundles(npmCliRoot, outputDir, input);
      break;
    }
    case "verify-bundle": {
      result = await verifyBundle(npmCliRoot, input);
      break;
    }
    case "verify-files": {
      result = await verifyFiles(npmCliRoot, input);
      break;
    }
    default: {
      throw new Error(
        "usage: npm-provenance.mjs <sign|verify-files|verify-bundle> <npm-cli-root> [output-dir]",
      );
    }
  }
  process.stdout.write(`${JSON.stringify(result)}\n`);
}

async function npmModules(npmCliRoot) {
  const npmPackage = JSON.parse(await readFile(join(npmCliRoot, "package.json"), "utf8"));
  requireValue(npmPackage.version === "12.2.3", "unexpected pinned npm distribution version");
  const require = createRequire(join(npmCliRoot, "package.json"));
  return { sigstore: require("sigstore") };
}

async function readStdin() {
  const chunks = await Array.fromAsync(process.stdin);
  return JSON.parse(Buffer.concat(chunks).toString("utf8"));
}

async function verifyBundle(npmCliRoot, input) {
  await ensureTufCache(input);
  const { sigstore } = await npmModules(npmCliRoot);
  const expected = { ...input.package, context: input.context, mode: input.context.mode };
  const statement = statementFromBundle(input.bundle);
  validateStatement(statement, expected);
  await sigstore.verify(input.bundle, {
    certificateIdentityURI: `${input.context.serverUrl}/${input.context.workflowRef}`,
    certificateIssuer: GITHUB_OIDC_ISSUER,
    tufCachePath: input.tufCachePath,
  });
  return { verified: input.package.filename };
}

async function verifyFiles(npmCliRoot, input) {
  await ensureTufCache(input);
  const { sigstore } = await npmModules(npmCliRoot);
  const verified = [];
  for (const pkg of input.packages) {
    const path = join(input.directory, pkg.filename.replace(/\.tgz$/, ".sigstore.json"));
    const bundle = JSON.parse(await readFile(path, "utf8"));
    await sigstore.verify(bundle, {
      certificateIdentityURI: `${input.context.serverUrl}/${input.context.workflowRef}`,
      certificateIssuer: GITHUB_OIDC_ISSUER,
      tufCachePath: input.tufCachePath,
    });
    validateStatement(statementFromBundle(bundle), {
      ...pkg,
      context: input.context,
      mode: "split",
    });
    verified.push(pkg.filename);
  }
  return { verified };
}

if (import.meta.main) {
  main().catch((error) => {
    console.error(error.message);
    process.exitCode = 1;
  });
}
