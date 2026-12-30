import { cache } from "./commands/cache.ts";
import { check } from "./commands/check.ts";
import { exec } from "./commands/exec.ts";
import { fix } from "./commands/fix.ts";
import { lint } from "./commands/lint.ts";
import { version } from "./commands/version.ts";

const api = { cache, check, exec, fix, lint, version };

export default api;
export { cache } from "./commands/cache.ts";
export type {
  CacheClearOptions,
  CacheClearResult,
  CachePathProjectOptions,
  CachePathResult,
} from "./commands/cache.ts";
export { check } from "./commands/check.ts";
export type { CheckOptions, CheckResult } from "./commands/check.ts";
export { exec, parseToolList } from "./commands/exec.ts";
export type {
  BinaryExecOptions,
  BinaryExecResult,
  ExecOptions,
  ExecResult,
  ToolInfo,
} from "./commands/exec.ts";
export { fix } from "./commands/fix.ts";
export type { FixOptions, FixResult } from "./commands/fix.ts";
export { lint } from "./commands/lint.ts";
export type { LintOptions, LintResult } from "./commands/lint.ts";
export { version } from "./commands/version.ts";
export type { VersionResult } from "./commands/version.ts";
export type { PlanJSON, SkippedToolJSON, SpawnRaw, TaskJSON } from "./types.ts";
