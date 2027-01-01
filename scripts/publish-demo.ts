import { randomUUID } from "node:crypto";
import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  renameSync,
  rmSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve } from "node:path";

import { terminalTextHasVisibleOutput, terminalTextMaxLineWidth } from "./terminal-width.ts";

interface DemoSourcePin {
  hash: string;
  recordings: {
    cold: RecordingPlan;
    scope: RecordingPlan & { file: string };
    warm: RecordingPlan;
  };
  repository: string;
  revision: string;
}

interface RecordingHeader {
  command: string;
  height: number;
  timestamp: number;
  title: string;
  version: number;
  width: number;
}

interface RecordingMetadata {
  cols: number;
  command: string;
  cwd: string;
  poster: string;
  recordedAt: string;
  revision: string;
  rows: number;
}

interface RecordingPlan {
  command: string;
  cwd: string;
}

const names = ["cold", "warm", "scope"] as const;
const cols = 112;
const rows = 24;
const eventTypes: Record<string, true> = { i: true, o: true, r: true, x: true };
const repositoryRoot = resolve(import.meta.dirname, "..");
const stageArgument = process.argv[2];
if (!stageArgument) throw new Error("Usage: node scripts/publish-demo.ts <staged-output-dir>");
const stage = resolve(stageArgument);

function expectedRecorderCommand(record: RecordingMetadata): string {
  const command = record.cwd ? `cd ${record.cwd} && ${record.command}` : record.command;
  return `(${command}); status=$?; printf '%s\\n' "$status" > "$DATAMITSU_DEMO_STATUS"; exit "$status"`;
}

function expectedTitle(name: (typeof names)[number]): string {
  if (name === "cold") return "datamitsu check — cold start";
  if (name === "warm") return "datamitsu check — cached";
  return "datamitsu lint — narrowed plan";
}

function hasCode(error: unknown, code: string): boolean {
  return error !== null && typeof error === "object" && "code" in error && error.code === code;
}

function isDemoSourcePin(value: unknown): value is DemoSourcePin {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return false;
  if (
    !("hash" in value) ||
    typeof value.hash !== "string" ||
    !/^sha256:[a-f0-9]{64}$/.test(value.hash)
  )
    return false;
  if (!("repository" in value) || typeof value.repository !== "string") return false;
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

function isRecordingHeader(value: unknown): value is RecordingHeader {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return false;
  return (
    "height" in value &&
    value.height === rows &&
    "width" in value &&
    value.width === cols &&
    "command" in value &&
    typeof value.command === "string" &&
    "title" in value &&
    typeof value.title === "string" &&
    "timestamp" in value &&
    typeof value.timestamp === "number" &&
    Number.isFinite(value.timestamp) &&
    value.timestamp >= 0 &&
    "version" in value &&
    value.version === 2
  );
}

function isRecordingMetadata(value: unknown): value is RecordingMetadata {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return false;
  return (
    "cols" in value &&
    typeof value.cols === "number" &&
    Number.isInteger(value.cols) &&
    "rows" in value &&
    typeof value.rows === "number" &&
    Number.isInteger(value.rows) &&
    "command" in value &&
    typeof value.command === "string" &&
    "cwd" in value &&
    typeof value.cwd === "string" &&
    "poster" in value &&
    typeof value.poster === "string" &&
    "recordedAt" in value &&
    typeof value.recordedAt === "string" &&
    "revision" in value &&
    typeof value.revision === "string"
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

function isRecordingsMetadata(
  value: unknown,
): value is Record<(typeof names)[number], RecordingMetadata> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return false;
  const keys = Object.keys(value).sort();
  return (
    keys.join(",") === [...names].sort().join(",") &&
    "cold" in value &&
    isRecordingMetadata(value.cold) &&
    "warm" in value &&
    isRecordingMetadata(value.warm) &&
    "scope" in value &&
    isRecordingMetadata(value.scope)
  );
}

const metadataPath = join(stage, "recordings.json");
if (!lstatSync(metadataPath).isFile())
  throw new Error("Staged recordings metadata must be a regular file");
const metadataValue: unknown = JSON.parse(readFileSync(metadataPath, "utf8"));
if (!isRecordingsMetadata(metadataValue)) {
  throw new Error(
    "Staged recordings metadata must describe cold, warm and scope with valid fields",
  );
}
const metadata = metadataValue;

const sourcePinValue: unknown = JSON.parse(
  readFileSync(join(repositoryRoot, "scripts/demo-source.json"), "utf8"),
);
if (!isDemoSourcePin(sourcePinValue)) throw new Error("Pinned demo source is invalid");
const sourcePin = sourcePinValue;
const revision = sourcePin.revision;
const publications = names.map((name) => {
  const source = join(stage, `${name}.cast`);
  if (!lstatSync(source).isFile())
    throw new Error(`Staged recording is not a regular file: ${source}`);
  const content = readFileSync(source);
  const lines = content.toString("utf8").trimEnd().split(String.fromCharCode(10));
  const headerValue: unknown = JSON.parse(lines[0]!);
  if (!isRecordingHeader(headerValue))
    throw new Error(`Staged ${name} recording has an invalid header`);
  const header = headerValue;
  const events = lines.slice(1).map((line): unknown => {
    if (!line.startsWith("[")) throw new Error(`Staged ${name} recording has an invalid event`);
    return JSON.parse(line);
  });
  let lastTimestamp = -1;
  let output = "";
  let successfulExit = false;
  for (const [index, event] of events.entries()) {
    if (!Array.isArray(event) || event.length !== 3) {
      throw new Error(`Staged ${name} recording has an invalid event`);
    }
    const [timestamp, type, data] = event;
    if (
      typeof timestamp !== "number" ||
      !Number.isFinite(timestamp) ||
      timestamp < 0 ||
      timestamp < lastTimestamp ||
      typeof type !== "string" ||
      !eventTypes[type] ||
      typeof data !== "string" ||
      (type === "r" && data !== `${cols}x${rows}`) ||
      (type === "x" && (data !== "0" || index !== events.length - 1 || successfulExit))
    ) {
      throw new Error(`Staged ${name} recording has an invalid event`);
    }
    if (type === "o") output += data;
    if (type === "x") successfulExit = true;
    lastTimestamp = timestamp;
  }
  const width = terminalTextMaxLineWidth(output);
  if (events.length === 0 || !terminalTextHasVisibleOutput(output)) {
    throw new Error(`Staged ${name} recording has no visible output`);
  }
  if (!successfulExit) throw new Error(`Staged ${name} recording has no successful exit event`);
  if (width > cols) throw new Error(`Staged ${name} recording wraps at ${width} columns`);
  const record = metadata[name];
  const plan = sourcePin.recordings[name];
  const date = new Date(header.timestamp * 1000).toISOString().slice(0, 10);
  const poster = `npt:${(lastTimestamp + 0.5).toFixed(2)}`;
  if (
    record.cols !== cols ||
    record.rows !== rows ||
    record.revision !== revision ||
    record.command !== plan.command ||
    record.cwd !== plan.cwd ||
    header.command !== expectedRecorderCommand(record) ||
    header.title !== expectedTitle(name) ||
    record.recordedAt !== date ||
    record.poster !== poster
  ) {
    throw new Error(`Staged ${name} recording does not match its pinned metadata`);
  }
  return { content, name };
});

let generationPath = "";
let generationCreated = false;
let metadataTemp = "";
try {
  const metadataTarget = join(repositoryRoot, "website/src/data/recordings.json");
  try {
    if (!lstatSync(metadataTarget).isFile())
      throw new Error(`Refusing to replace non-file: ${metadataTarget}`);
  } catch (error) {
    if (!hasCode(error, "ENOENT")) throw error;
  }

  const generationRoot = join(repositoryRoot, "website/static/demo");
  if (existsSync(generationRoot) && !lstatSync(generationRoot).isDirectory()) {
    throw new Error(`Recording generation path is not a directory: ${generationRoot}`);
  }
  mkdirSync(generationRoot, { recursive: true });
  const generation = `${revision}-${Date.now()}-${randomUUID().slice(0, 8)}`;
  generationPath = join(generationRoot, generation);
  mkdirSync(generationPath);
  generationCreated = true;

  const publishedMetadata: Record<string, RecordingMetadata & { path: string }> = {};
  for (const { content, name } of publications) {
    const fileName = `${name}.cast`;
    writeFileSync(join(generationPath, fileName), content, { flag: "wx" });
    const { cols, command, cwd, poster, recordedAt, revision, rows } = metadata[name];
    publishedMetadata[name] = {
      cols,
      command,
      cwd,
      path: `/demo/${generation}/${fileName}`,
      poster,
      recordedAt,
      revision,
      rows,
    };
  }

  metadataTemp = join(dirname(metadataTarget), `.recordings.${randomUUID()}.tmp`);
  writeFileSync(metadataTemp, `${JSON.stringify(publishedMetadata, null, 2)}\n`, { flag: "wx" });
  renameSync(metadataTemp, metadataTarget);
  metadataTemp = "";
  generationPath = "";
  generationCreated = false;
  for (const name of names) console.log(`  /demo/${generation}/${name}.cast`);
  console.log(`  ${metadataTarget}`);
} catch (error) {
  if (metadataTemp) {
    try {
      unlinkSync(metadataTemp);
    } catch {}
  }
  if (generationCreated && generationPath) rmSync(generationPath, { force: true, recursive: true });
  throw error;
}
