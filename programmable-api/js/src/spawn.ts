import { getExePath } from "@datamitsu/datamitsu/get-exe.js";
import { spawn as spawnProcess } from "node:child_process";
import { x } from "tinyexec";

import type { SpawnRaw } from "./types.js";

export interface SpawnOptions {
  cwd?: string;
  stdio?: "inherit" | "pipe";
}

export async function spawn(arguments_: string[], options: SpawnOptions = {}): Promise<SpawnRaw> {
  const { cwd, stdio = "pipe" } = options;

  const binaryPath = getExePath();
  const fullArguments = launcherArguments(arguments_);

  let result;
  try {
    result = await x(binaryPath, fullArguments, {
      nodeOptions: { cwd, stdio },
      throwOnError: false,
    });
  } catch (error) {
    throw spawnError(binaryPath, error);
  }

  return {
    exitCode: result.exitCode ?? 1,
    failed: result.exitCode !== 0,
    stderr: result.stderr ?? "",
    stdout: result.stdout ?? "",
  };
}

export async function spawnWithBinaryStdout(
  arguments_: string[],
  cwd?: string,
): Promise<SpawnRaw<Buffer>> {
  const binaryPath = getExePath();
  const { promise, reject, resolve } = Promise.withResolvers<SpawnRaw<Buffer>>();
  const child = spawnProcess(binaryPath, launcherArguments(arguments_), {
    cwd,
    stdio: ["ignore", "pipe", "pipe"],
  });
  const chunks: Buffer[] = [];
  let captureFailed = false;
  let stderr = "";

  const clearChunks = () => {
    for (const chunk of chunks) {
      chunk.fill(0);
    }
    chunks.length = 0;
  };
  const failCapture = (cause: Error) => {
    captureFailed = true;
    clearChunks();
    reject(spawnError(binaryPath, cause));
  };

  child.stdout.on("data", (chunk: Buffer) => {
    if (captureFailed) {
      chunk.fill(0);
    } else {
      chunks.push(chunk);
    }
  });
  child.stderr.setEncoding("utf8").on("data", (chunk: string) => {
    stderr += chunk;
  });
  child.on("error", failCapture);
  child.stdout.on("error", failCapture);
  child.stderr.on("error", failCapture);
  child.on("close", (code) => {
    if (captureFailed) {
      return;
    }
    try {
      const stdout = chunks.length <= 1 ? (chunks.pop() ?? Buffer.alloc(0)) : Buffer.concat(chunks);
      resolve({ exitCode: code ?? 1, failed: code !== 0, stderr, stdout });
    } catch (cause) {
      reject(spawnError(binaryPath, cause));
    } finally {
      clearChunks();
    }
  });
  return promise;
}

function launcherArguments(arguments_: string[]): string[] {
  return ["--binary-command", "datamitsu", ...arguments_];
}

function spawnError(binaryPath: string, cause: unknown): Error {
  return new Error(
    `Failed to execute datamitsu binary at ${binaryPath}: ${(cause as Error).message}`,
    { cause },
  );
}
