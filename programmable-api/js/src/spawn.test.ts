import assert from "node:assert/strict";
import { ChildProcess } from "node:child_process";
import { PassThrough } from "node:stream";
import { beforeEach, describe, it, mock } from "node:test";

const mockX = mock.fn();
const mockGetExePath = mock.fn();
const mockSpawnProcess = mock.fn();

mock.module("node:child_process", {
  namedExports: { ChildProcess, spawn: mockSpawnProcess },
});

mock.module("tinyexec", {
  namedExports: {
    x: mockX,
  },
});

mock.module("@datamitsu/datamitsu/get-exe.js", {
  namedExports: {
    getExePath: mockGetExePath,
  },
});

const { spawn, spawnWithBinaryStdout } = await import("./spawn.ts");

describe("binary stdout capture", () => {
  function startCapture() {
    const child = Object.assign(new ChildProcess(), {
      stderr: new PassThrough(),
      stdout: new PassThrough(),
    });
    mockGetExePath.mock.mockImplementation(() => "/usr/bin/datamitsu");
    mockSpawnProcess.mock.mockImplementation(() => child);
    const result = spawnWithBinaryStdout(["exec", "probe"]);
    return { child, result };
  }

  it("clears intermediate chunks without changing the returned bytes", async () => {
    const { child, result } = startCapture();
    const first = Buffer.from([255, 0]);
    const second = Buffer.from([128, 42]);
    child.stdout.emit("data", first);
    child.stdout.emit("data", second);
    child.emit("close", 0);

    assert.deepEqual((await result).stdout, Buffer.from([255, 0, 128, 42]));
    assert.deepEqual(first, Buffer.alloc(2));
    assert.deepEqual(second, Buffer.alloc(2));
  });

  it("clears captured and subsequent chunks after a capture error", async () => {
    const { child, result } = startCapture();
    const first = Buffer.from([255, 42]);
    const late = Buffer.from([128]);
    child.stdout.emit("data", first);
    child.stderr.emit("error", new Error("read failed"));
    child.stdout.emit("data", late);
    child.emit("close", 1);

    await assert.rejects(result, /read failed/);
    assert.deepEqual(first, Buffer.alloc(2));
    assert.deepEqual(late, Buffer.alloc(1));
  });
});

describe("spawn", () => {
  beforeEach(() => {
    mockX.mock.resetCalls();
    mockGetExePath.mock.resetCalls();
    mockGetExePath.mock.mockImplementation(() => "/usr/bin/datamitsu");
  });

  it("successful spawn returns stdout/stderr/exitCode", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 0,
        stderr: "",
        stdout: "output text",
      }),
    );

    const result = await spawn(["fix"]);
    assert.equal(result.stdout, "output text");
    assert.equal(result.stderr, "");
    assert.equal(result.exitCode, 0);
    assert.equal(result.failed, false);
  });

  it("failed spawn (non-zero exit) returns failed=true with output", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 1,
        stderr: "error output",
        stdout: "",
      }),
    );

    const result = await spawn(["lint"]);
    assert.equal(result.failed, true);
    assert.equal(result.exitCode, 1);
    assert.equal(result.stderr, "error output");
  });

  it("binary not found throws error with helpful message", async () => {
    mockGetExePath.mock.mockImplementation(() => {
      throw new Error("datamitsu binary not found");
    });

    await assert.rejects(() => spawn(["fix"]), {
      message: /datamitsu binary not found/,
    });
  });

  it("tinyexec spawn failure throws wrapped error with binary path", async () => {
    const enoentError = new Error("spawn /usr/bin/datamitsu ENOENT");
    (enoentError as NodeJS.ErrnoException).code = "ENOENT";
    mockX.mock.mockImplementation(() => Promise.reject(enoentError));

    await assert.rejects(() => spawn(["fix"]), {
      message: /Failed to execute datamitsu binary at \/usr\/bin\/datamitsu/,
    });
  });

  it("respects cwd option", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 0,
        stderr: "",
        stdout: "",
      }),
    );

    await spawn(["fix"], { cwd: "/home/user/project" });

    const call = mockX.mock.calls[0];
    const tinyexecOptions = call.arguments[2];
    assert.equal(tinyexecOptions.nodeOptions.cwd, "/home/user/project");
  });

  it("respects stdio option (pipe vs inherit)", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 0,
        stderr: "",
        stdout: "",
      }),
    );

    await spawn(["fix"], { stdio: "inherit" });

    const call = mockX.mock.calls[0];
    const tinyexecOptions = call.arguments[2];
    assert.equal(tinyexecOptions.nodeOptions.stdio, "inherit");
  });

  it("always adds --binary-command flag", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 0,
        stderr: "",
        stdout: "",
      }),
    );

    await spawn(["fix", "--explain"]);

    const call = mockX.mock.calls[0];
    const arguments_ = call.arguments[1];
    assert.ok(arguments_.includes("--binary-command"));
    assert.ok(arguments_.includes("datamitsu"));
    assert.ok(arguments_.includes("fix"));
    assert.ok(arguments_.includes("--explain"));
  });

  it("passes binary path to tinyexec", async () => {
    mockGetExePath.mock.mockImplementation(() => "/custom/path/datamitsu");
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 0,
        stderr: "",
        stdout: "",
      }),
    );

    await spawn(["fix"]);

    const call = mockX.mock.calls[0];
    assert.equal(call.arguments[0], "/custom/path/datamitsu");
  });

  it("signal-killed process (exitCode undefined) returns exitCode 1 and failed true", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: undefined,
        stderr: "",
        stdout: "partial output",
      }),
    );

    const result = await spawn(["fix"]);
    assert.equal(result.exitCode, 1);
    assert.equal(result.failed, true);
    assert.equal(result.stdout, "partial output");
    assert.equal(result.stderr, "");
  });

  it("defaults stdio to pipe", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 0,
        stderr: "",
        stdout: "",
      }),
    );

    await spawn(["fix"]);

    const call = mockX.mock.calls[0];
    const tinyexecOptions = call.arguments[2];
    assert.equal(tinyexecOptions.nodeOptions.stdio, "pipe");
  });

  it("passes throwOnError false to prevent tinyexec from throwing on non-zero exit", async () => {
    mockX.mock.mockImplementation(() =>
      Promise.resolve({
        exitCode: 1,
        stderr: "",
        stdout: "",
      }),
    );

    await spawn(["fix"]);

    const call = mockX.mock.calls[0];
    const tinyexecOptions = call.arguments[2];
    assert.equal(tinyexecOptions.throwOnError, false);
  });
});
