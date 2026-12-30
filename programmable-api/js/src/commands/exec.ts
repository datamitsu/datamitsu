import type { SpawnRaw } from "../types.ts";

import { spawn, spawnWithBinaryStdout } from "../spawn.ts";

export type BinaryExecOptions = Omit<ExecOptions, "stdio"> & {
  encoding: "buffer";
  stdio?: "pipe";
};

export type BinaryExecResult = AppExecResult<Buffer>;

export interface ExecOptions {
  args?: string[];
  beforeConfig?: string[];
  config?: string[];
  cwd?: string;
  noAutoConfig?: boolean;
  stdio?: "inherit" | "pipe";
}

export type ExecResult =
  | AppExecResult<string>
  | { raw: SpawnRaw; success: true; tools: ToolInfo[] };

export interface ToolInfo {
  details: string;
  name: string;
  type: string;
}

type AppExecResult<Output extends Buffer | string> =
  | { error: string; exitCode: number; raw: SpawnRaw<Output>; success: false }
  | { exitCode: number; raw: SpawnRaw<Output>; stderr: string; stdout: Output; success: true };

export function exec(appName: string, options: BinaryExecOptions): Promise<BinaryExecResult>;
export function exec(
  appName?: string,
  options?: ExecOptions & { encoding?: never },
): Promise<ExecResult>;
export async function exec(
  appName?: string,
  options: ExecOptions & { encoding?: "buffer" } = {},
): Promise<BinaryExecResult | ExecResult> {
  const spawnArguments = buildArguments(appName, options);
  if (options.encoding === "buffer") {
    if (!appName || options.stdio === "inherit") {
      throw new TypeError('encoding: "buffer" requires an app name and piped stdout');
    }
    const raw = await spawnWithBinaryStdout(spawnArguments, options.cwd);
    return appResult(raw, raw.stderr || `Command failed with exit code ${raw.exitCode}`);
  }

  const spawnOptions: { cwd?: string; stdio?: "inherit" | "pipe" } = {};
  if (options.cwd !== undefined) {
    spawnOptions.cwd = options.cwd;
  }
  if (options.stdio !== undefined) {
    spawnOptions.stdio = options.stdio;
  }
  const raw = await spawn(spawnArguments, spawnOptions);

  if (!appName) {
    if (raw.failed) {
      return {
        error: raw.stderr || raw.stdout,
        exitCode: raw.exitCode,
        raw,
        success: false,
      };
    }
    const tools = parseToolList(raw.stdout);
    return { raw, success: true, tools };
  }

  return appResult(raw, raw.stderr || raw.stdout);
}

function appResult<Output extends Buffer | string>(
  raw: SpawnRaw<Output>,
  error: string,
): AppExecResult<Output> {
  if (raw.failed) {
    return { error, exitCode: raw.exitCode, raw, success: false };
  }

  return {
    exitCode: raw.exitCode,
    raw,
    stderr: raw.stderr,
    stdout: raw.stdout,
    success: true,
  };
}

const ESC = String.fromCharCode(0x1b);
const ANSI_PATTERN = new RegExp(`${ESC}\\[[0-9;]*m`, "g");

export function parseToolList(output: string): ToolInfo[] {
  if (!output || !output.trim()) {
    return [];
  }

  const tools: ToolInfo[] = [];
  let currentType: null | string = null;
  const typePattern = /^\[(binary|uv|node|jvm|go|shell)\]$/;
  const toolPattern = /^ {2}(\S+)(?:[ \t]{2,}(\S.*))?$/;

  const lines = output.split("\n").map((line) => line.replace(ANSI_PATTERN, ""));
  for (const line of lines) {
    const typeMatch = line.match(typePattern);
    if (typeMatch?.[1]) {
      currentType = typeMatch[1];
    } else if (currentType) {
      const toolMatch = line.match(toolPattern);
      if (toolMatch?.[1]) {
        tools.push({
          details: toolMatch[2] || "",
          name: toolMatch[1],
          type: currentType,
        });
      }
    }
  }

  return tools;
}

function buildArguments(appName: string | undefined, options: ExecOptions = {}): string[] {
  const { args: arguments_ = [], beforeConfig = [], config = [], noAutoConfig = false } = options;

  const spawnArguments = ["exec"];

  for (const c of config) {
    spawnArguments.push("--config", c);
  }

  for (const bc of beforeConfig) {
    spawnArguments.push("--before-config", bc);
  }

  if (noAutoConfig) {
    spawnArguments.push("--no-auto-config");
  }

  if (appName) {
    spawnArguments.push(appName, "--", ...arguments_);
  }

  return spawnArguments;
}
