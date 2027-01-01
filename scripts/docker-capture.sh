#!/bin/sh
# Runs in the digest-pinned linux/amd64 Node image from Taskfile.yaml.
set -e
stage_token="${1:-}"
if [ "$#" -ne 1 ] || [ -z "$stage_token" ]; then
  echo "A task-created demo stage token is required" >&2
  exit 1
fi

node --input-type=module << 'JS'
import { createHash } from "node:crypto";
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";

const toolsDir = "/tmp/datamitsu-demo-tools";
mkdirSync(toolsDir, { recursive: true });
mkdirSync(process.env.HOME ?? "/tmp/datamitsu-demo-home", { recursive: true });

async function installPinnedArtifact(url, hash, path) {
  if (!/^sha256:[a-f0-9]{64}$/.test(hash)) throw new Error(`Missing canonical SHA-256 pin for ${url}`);
  const response = await fetch(url);
  if (!response.ok) throw new Error(`Download failed: HTTP ${response.status} for ${url}`);
  const artifact = Buffer.from(await response.arrayBuffer());
  const actual = `sha256:${createHash("sha256").update(artifact).digest("hex")}`;
  if (actual !== hash) throw new Error(`SHA-256 mismatch for ${url}`);
  writeFileSync(path, artifact, { flag: "wx" });
  chmodSync(path, 0o755);
}

const runtime = JSON.parse(readFileSync("/runtimes.json", "utf8")).pnpm;
const pnpm = runtime.managed.binaries.linux.amd64.glibc;
const pnpmArchive = `${toolsDir}/pnpm.tar.gz`;
await installPinnedArtifact(pnpm.url, pnpm.hash, pnpmArchive);
execFileSync("tar", ["-xzf", pnpmArchive, "-C", toolsDir, "pnpm"]);

await installPinnedArtifact(
  "https://github.com/asciinema/asciinema/releases/download/v3.2.1/asciinema-x86_64-unknown-linux-gnu",
  "sha256:1b405bbda565b33c3c4718de67fedc3535580603c0694b1ff3fb04f363430a20",
  `${toolsDir}/asciinema`,
);
JS

export PATH="/tmp/datamitsu-demo-tools:$PATH"
cd /repo
node --input-type=module << 'JS'
import { readFileSync } from "node:fs";

const runtime = JSON.parse(readFileSync("/runtimes.json", "utf8")).pnpm;
const expected = `pnpm@${runtime.pnpm.pnpmVersion}`;
const { packageManager } = JSON.parse(readFileSync("package.json", "utf8"));
if (packageManager !== expected) throw new Error(`Expected ${expected}, found ${packageManager}`);
JS
source_revision="$(git -C /repo rev-parse HEAD)"
git -C /repo status --porcelain=v1 -z --untracked-files=all > /tmp/datamitsu-demo-status.before
git -C /repo ls-files -v -z > /tmp/datamitsu-demo-index-flags.before
git -C /repo diff --binary > /tmp/datamitsu-demo-diff.before
git -C /repo diff --cached --binary > /tmp/datamitsu-demo-index.before
DATAMITSU_LOG_FORMAT=jsonl pnpm install --frozen-lockfile --reporter=append-only
pnpm turbo run build --filter='!website'
git -C /repo status --porcelain=v1 -z --untracked-files=all > /tmp/datamitsu-demo-status.after-build
git -C /repo ls-files -v -z > /tmp/datamitsu-demo-index-flags.after-build
git -C /repo diff --binary > /tmp/datamitsu-demo-diff.after-build
git -C /repo diff --cached --binary > /tmp/datamitsu-demo-index.after-build
cmp /tmp/datamitsu-demo-status.before /tmp/datamitsu-demo-status.after-build
cmp /tmp/datamitsu-demo-index-flags.before /tmp/datamitsu-demo-index-flags.after-build
cmp /tmp/datamitsu-demo-diff.before /tmp/datamitsu-demo-diff.after-build
cmp /tmp/datamitsu-demo-index.before /tmp/datamitsu-demo-index.after-build
node /scripts/capture-demo.ts /repo --output-dir /output --source-revision "$source_revision" --stage-token "$stage_token"
if [ "$(git -C /repo rev-parse HEAD)" != "$source_revision" ]; then
  echo "Demo source revision changed during capture" >&2
  exit 1
fi
git -C /repo status --porcelain=v1 -z --untracked-files=all > /tmp/datamitsu-demo-status.after
git -C /repo ls-files -v -z > /tmp/datamitsu-demo-index-flags.after
git -C /repo diff --binary > /tmp/datamitsu-demo-diff.after
git -C /repo diff --cached --binary > /tmp/datamitsu-demo-index.after
cmp /tmp/datamitsu-demo-status.before /tmp/datamitsu-demo-status.after
cmp /tmp/datamitsu-demo-index-flags.before /tmp/datamitsu-demo-index-flags.after
cmp /tmp/datamitsu-demo-diff.before /tmp/datamitsu-demo-diff.after
cmp /tmp/datamitsu-demo-index.before /tmp/datamitsu-demo-index.after
