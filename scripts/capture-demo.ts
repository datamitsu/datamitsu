/**
 * Capture the homepage terminal recordings as asciinema v2 .cast files. Usage (inside Docker only):
 * node scripts/capture-demo.ts <repo-path> --output-dir <staging-dir> --source-revision <sha>
 * --stage-token <token> Writes: <dir>/cold.cast — a first run against an empty store
 * <dir>/warm.cast — the same command again, reusing that store <dir>/scope.cast — a narrowed run
 * from a subdirectory, with its plan explained <dir>/recordings.json — what each recording ran,
 * when, at what terminal size, and against which revision Nothing is written unless all three runs
 * succeed at the pinned terminal size.
 */

import { execFileSync, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import {
  existsSync,
  lstatSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve as resolvePath } from "node:path";

import { terminalTextMaxLineWidth } from "./terminal-width.ts";

interface DemoSourcePin {
  recordings: {
    cold: RecordingPlan;
    scope: RecordingPlan & { file: string };
    warm: RecordingPlan;
  };
  revision: string;
}

interface Recording {
  command: string;
  cwd: string;
  name: string;
  title: string;
}

interface RecordingPlan {
  command: string;
  cwd: string;
}

function isDemoSourcePin(value: unknown): value is DemoSourcePin {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return false;
  if (
    !("revision" in value) ||
    typeof value.revision !== "string" ||
    !/^[a-f0-9]{40}$/.test(value.revision)
  )
    return false;
  if (!("recordings" in value) || value.recordings === null || typeof value.recordings !== "object")
    return false;
  const recordings = value.recordings;
  return (
    "cold" in recordings &&
    isRecordingPlan(recordings.cold) &&
    "warm" in recordings &&
    isRecordingPlan(recordings.warm) &&
    "scope" in recordings &&
    isRecordingPlan(recordings.scope) &&
    "file" in recordings.scope &&
    typeof recordings.scope.file === "string" &&
    recordings.scope.command.includes(recordings.scope.file)
  );
}

function isRecordingPlan(value: unknown): value is RecordingPlan {
  return (
    value !== null &&
    typeof value === "object" &&
    !Array.isArray(value) &&
    "command" in value &&
    typeof value.command === "string" &&
    "cwd" in value &&
    typeof value.cwd === "string"
  );
}

const terminalSize = { cols: 112, rows: 24 };

function argumentValue(rawArguments: string[], flag: string): string | undefined {
  const index = rawArguments.indexOf(flag);
  return index === -1 ? undefined : rawArguments[index + 1];
}

function repositoryState(repo: string): string {
  const run = (args: string[]) => execFileSync("git", args, { cwd: repo, encoding: "utf8" });
  return JSON.stringify([
    run(["rev-parse", "HEAD"]),
    run(["status", "--porcelain=v1", "-z", "--untracked-files=all"]),
    run(["ls-files", "-v", "-z"]),
    run(["diff", "--binary"]),
    run(["diff", "--cached", "--binary"]),
  ]);
}

const newline = String.fromCharCode(10);

function castDuration(path: string): number {
  const lines = readFileSync(path, "utf8").trim().split("\n");
  const last = JSON.parse(lines.at(-1)!) as [number, string, string];
  return last[0];
}

function castHeader(path: string): { height: number; timestamp: number; width: number } {
  const [header] = readFileSync(path, "utf8").split("\n", 1);
  return JSON.parse(header!);
}

function castMaxLineWidth(path: string): number {
  const output = readFileSync(path, "utf8")
    .trimEnd()
    .split(newline)
    .slice(1)
    .map((line) => JSON.parse(line) as [number, string, string])
    .filter((event) => event[1] === "o")
    .map((event) => event[2])
    .join("");
  return terminalTextMaxLineWidth(output);
}

async function main() {
  const rawArguments = process.argv.slice(2);
  const outputDirArgument = argumentValue(rawArguments, "--output-dir");
  if (!outputDirArgument) {
    console.error(
      "Usage: node scripts/capture-demo.ts <repo-path> --output-dir <staging-dir> --source-revision <sha> --stage-token <token>",
    );
    process.exit(1);
  }
  const outputDir = resolvePath(outputDirArgument);
  if (rawArguments.includes("--metadata")) {
    throw new Error("Recording metadata must stay beside the staged casts");
  }
  if (!lstatSync(outputDir).isDirectory())
    throw new Error("Capture output must be a real staging directory");
  const liveOutputDir = resolvePath(import.meta.dirname, "..", "website", "static");
  const outputRealPath = realpathSync(outputDir);
  const liveOutputRealPath = existsSync(liveOutputDir)
    ? realpathSync(liveOutputDir)
    : liveOutputDir;
  if (outputDir !== resolvePath("/output") || outputRealPath !== resolvePath("/output")) {
    throw new Error("Capture must write to the /output task staging mount");
  }
  if (outputRealPath === liveOutputRealPath) {
    throw new Error(
      "Capture must write to staging; use the demo:capture task to publish recordings",
    );
  }
  const stageToken = argumentValue(rawArguments, "--stage-token");
  if (!stageToken) throw new Error("Capture requires a task-created stage token");
  const stageMarker = resolvePath(outputDir, ".demo-stage");
  if (!lstatSync(stageMarker).isFile() || readFileSync(stageMarker, "utf8") !== stageToken) {
    throw new Error("Capture output is not the task-created staging directory");
  }
  if (readdirSync(outputDir).some((entry) => entry !== ".demo-stage")) {
    throw new Error("Capture staging directory must be empty before recording");
  }
  const metadataPath = resolvePath(outputDir, "recordings.json");
  const repoPath = rawArguments.find(
    (value, index) => !value.startsWith("--") && rawArguments[index - 1]?.startsWith("--") !== true,
  );
  if (!repoPath) {
    console.error(
      "Usage: node scripts/capture-demo.ts <repo-path> --output-dir <staging-dir> --source-revision <sha> --stage-token <token>",
    );
    process.exit(1);
  }
  const repo = resolvePath(repoPath);
  if (!existsSync(repo)) {
    console.error(`Repo path does not exist: ${repo}`);
    process.exit(1);
  }
  const sourceRevision = argumentValue(rawArguments, "--source-revision");
  if (!sourceRevision) throw new Error("Capture requires the pre-build source revision");
  const sourcePinValue: unknown = JSON.parse(
    readFileSync(join(import.meta.dirname, "demo-source.json"), "utf8"),
  );
  if (!isDemoSourcePin(sourcePinValue) || sourcePinValue.revision !== sourceRevision) {
    throw new Error("Capture source revision does not match the pinned demo plan");
  }
  const sourcePin = sourcePinValue;
  const currentRevision = execFileSync("git", ["rev-parse", "HEAD"], {
    cwd: repo,
    encoding: "utf8",
  }).trim();
  if (currentRevision !== sourceRevision)
    throw new Error("Capture repository moved from its pre-build revision");
  const sourceState = repositoryState(repo);

  const store = mkdtempSync(join(tmpdir(), "datamitsu-demo-store-"));
  const environment = {
    ...process.env,
    DATAMITSU_CACHE_DIR: store,
    FORCE_COLOR: "1",
    npm_config_loglevel: "silent",
  };
  const target = narrowedTarget(repo);
  const scopePlan = sourcePin.recordings.scope;
  if (target.cwd !== scopePlan.cwd || target.file !== scopePlan.file) {
    throw new Error("Pinned narrowed-run target does not match the recorded repository");
  }
  const recordings: Recording[] = [
    {
      command: sourcePin.recordings.cold.command,
      cwd: sourcePin.recordings.cold.cwd,
      name: "cold",
      title: "datamitsu check — cold start",
    },
    {
      command: sourcePin.recordings.warm.command,
      cwd: sourcePin.recordings.warm.cwd,
      name: "warm",
      title: "datamitsu check — cached",
    },
    {
      command: scopePlan.command,
      cwd: scopePlan.cwd,
      name: "scope",
      title: "datamitsu lint — narrowed plan",
    },
  ];

  console.log(`Repo:       ${repo}`);
  console.log(`Store:      ${store}`);
  console.log(`Output dir: ${outputDir}`);

  const revision = sourceRevision;
  for (const recording of recordings) {
    if (repositoryState(repo) !== sourceState)
      throw new Error("Capture source changed before a recording");
    console.log(`${newline}→ Recording ${recording.name}...`);
    const statusPath = join(store, `${recording.name}.status`);
    const command = recording.cwd
      ? `cd ${recording.cwd} && ${recording.command}`
      : recording.command;
    const result = spawnSync(
      "asciinema",
      [
        "rec",
        "--command",
        `(${command}); status=$?; printf '%s\\n' "$status" > "$DATAMITSU_DEMO_STATUS"; exit "$status"`,
        "--output-format",
        "asciicast-v2",
        "--window-size",
        `${terminalSize.cols}x${terminalSize.rows}`,
        "--title",
        recording.title,
        `${resolvePath(outputDir, `${recording.name}.cast`)}.tmp`,
      ],
      { cwd: repo, env: { ...environment, DATAMITSU_DEMO_STATUS: statusPath }, stdio: "inherit" },
    );
    const recordedStatus = existsSync(statusPath) ? readFileSync(statusPath, "utf8").trim() : "";
    const status =
      result.status === 0
        ? /^\d+$/.test(recordedStatus)
          ? Number(recordedStatus)
          : 1
        : (result.status ?? 1);
    if (status !== 0) {
      console.error(`${newline}${recording.name} run failed (exit ${status}) — no files written.`);
      process.exit(status);
    }
    if (repositoryState(repo) !== sourceState)
      throw new Error(`Capture source changed during ${recording.name}`);
  }

  const headers = recordings.map((recording) =>
    castHeader(`${resolvePath(outputDir, `${recording.name}.cast`)}.tmp`),
  );
  if (
    headers.some(
      (header) => header.width !== terminalSize.cols || header.height !== terminalSize.rows,
    )
  ) {
    console.error(
      `\nRecordings are not ${terminalSize.cols}×${terminalSize.rows} — no files written.`,
    );
    process.exit(1);
  }

  const staged = recordings.map((recording, index) => {
    const path = resolvePath(outputDir, `${recording.name}.cast.tmp`);
    const width = castMaxLineWidth(path);
    if (width > terminalSize.cols) {
      throw new Error(
        `${recording.name} has an unwrapped line wider than ${terminalSize.cols} columns (${width})`,
      );
    }
    return { duration: castDuration(path), header: headers[index]!, path, recording };
  });
  const metadata: Record<string, unknown> = {};
  for (const { duration, header, recording } of staged) {
    metadata[recording.name] = {
      cols: terminalSize.cols,
      command: recording.command,
      cwd: recording.cwd,
      // The completed final screen is the poster: the run summary, which carries
      // the whole result and names no ecosystem, rather than an empty prompt or
      // the project types a particular repository happens to have. Half a second
      // past the last event, because seeking to its timestamp stops just short
      // of applying it.
      poster: `npt:${(duration + 0.5).toFixed(2)}`,
      recordedAt: new Date(header.timestamp * 1000).toISOString().slice(0, 10),
      revision,
      rows: terminalSize.rows,
    };
  }
  const finalRevision = execFileSync("git", ["rev-parse", "HEAD"], {
    cwd: repo,
    encoding: "utf8",
  }).trim();
  if (finalRevision !== sourceRevision)
    throw new Error("Capture repository changed during recording");
  const metadataTemp = `${metadataPath}.${randomUUID()}.tmp`;
  writeFileSync(metadataTemp, `${JSON.stringify(metadata, null, 2)}${newline}`, { flag: "wx" });
  for (const { path, recording } of staged) {
    const target = resolvePath(outputDir, `${recording.name}.cast`);
    renameSync(path, target);
    console.log(`  ${target}`);
  }
  renameSync(metadataTemp, metadataPath);
  console.log(`  ${metadataPath}`);
}

/**
 * The narrowed run needs a real package directory: the one it names must exist in the repository
 * being recorded, not in the repository this script lives in.
 */
function narrowedTarget(repo: string): { cwd: string; file: string } {
  const candidates = execFileSync("sh", ["-c", "ls -d packages/*/ apps/*/ 2>/dev/null || true"], {
    cwd: repo,
    encoding: "utf8",
  })
    .split("\n")
    .filter(Boolean)
    .map((directory) => directory.replace(/\/$/, ""));
  for (const candidate of candidates) {
    for (const file of ["src/index.ts", "src/main.ts", "package.json"]) {
      if (existsSync(resolvePath(repo, candidate, file))) {
        return { cwd: candidate, file };
      }
    }
  }
  throw new Error("No workspace package with a file to lint was found in the recorded repository");
}

try {
  await main();
} catch (error) {
  console.error(error);
  process.exit(1);
}
