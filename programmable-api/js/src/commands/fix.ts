import {
  createToolCommand,
  type ToolCommandOptions,
  type ToolCommandResult,
} from "../tool-command.ts";

export type FixOptions = ToolCommandOptions;
export type FixResult = ToolCommandResult;

export const fix = createToolCommand("fix");
