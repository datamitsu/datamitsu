#!/usr/bin/env node

import { spawnSync } from "node:child_process";

import { getExePath, withBinaryCommand } from "../get-exe.js";

const result = spawnSync(
  getExePath(),
  withBinaryCommand(process.argv.slice(2), { caller: import.meta.url }),
  {
    stdio: "inherit",
  },
);

if (result.error) {
  throw result.error;
}

if (result.signal) {
  process.kill(process.pid, result.signal);
} else {
  process.exitCode = result.status ?? 1;
}
