export interface PlanJSON {
  configuration?: string;
  cwdPath: string;
  maxWorkers: number;
  operation: string;
  rootPath: string;
  /**
   * Tools that will not run, and why. Always present; empty when none.
   */
  skipped: SkippedToolJSON[];
  tasks: TaskJSON[];
}

export interface SkippedToolJSON {
  detail?: string;
  operation: string;
  reason: "config" | "not-narrowable" | "unsupported-platform";
  toolName: string;
}

export interface SpawnRaw<Output extends Buffer | string = string> {
  exitCode: number;
  failed: boolean;
  stderr: string;
  stdout: Output;
}

export interface TaskJSON {
  app: string;
  args: string[];
  arity: string;
  coverage: string;
  dependsOn?: number[];
  excludeGlobs?: string[];
  failOn: string;
  fileCount: number;
  files: string[];
  globs?: string[];
  granularity: string;
  id: number;
  scope: string;
  toolName: string;
  workingDir: string;
}
