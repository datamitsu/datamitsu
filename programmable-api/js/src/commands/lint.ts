import {
  createToolCommand,
  type ToolCommandOptions,
  type ToolCommandResult,
} from "../tool-command.ts";

export type LintOptions = ToolCommandOptions;
export type LintResult = ToolCommandResult;

export const lint = createToolCommand("lint");
