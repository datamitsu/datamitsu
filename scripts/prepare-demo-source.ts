import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";

interface SourcePin {
  hash: string;
  repository: string;
  revision: string;
}

const pin = JSON.parse(
  readFileSync(join(import.meta.dirname, "demo-source.json"), "utf8"),
) as SourcePin;
const repositoryPath = resolve(process.argv[2] ?? "");
if (!process.argv[2]) throw new Error("Usage: node scripts/prepare-demo-source.ts <checkout-path>");
if (!/^sha256:[a-f0-9]{64}$/.test(pin.hash) || !/^[a-f0-9]{40}$/.test(pin.revision)) {
  throw new Error("Demo source pin must contain a Git revision and canonical SHA-256");
}

const barePath = `${repositoryPath}.objects`;
if (existsSync(repositoryPath) || existsSync(barePath)) {
  throw new Error("Demo source staging paths already exist");
}

execFileSync("git", ["init", "--bare", barePath], { stdio: "inherit" });
execFileSync("git", ["--git-dir", barePath, "remote", "add", "origin", pin.repository], {
  stdio: "inherit",
});
execFileSync("git", ["--git-dir", barePath, "fetch", "--depth=1", "origin", pin.revision], {
  stdio: "inherit",
});
const fetchedRevision = execFileSync("git", ["--git-dir", barePath, "rev-parse", "FETCH_HEAD"], {
  encoding: "utf8",
}).trim();
if (fetchedRevision !== pin.revision)
  throw new Error(`Fetched ${fetchedRevision}, expected ${pin.revision}`);

const archive = execFileSync(
  "git",
  ["--git-dir", barePath, "archive", "--format=tar", pin.revision],
  {
    maxBuffer: 128 * 1024 * 1024,
  },
);
const actualHash = `sha256:${createHash("sha256").update(archive).digest("hex")}`;
if (actualHash !== pin.hash) throw new Error(`Demo source SHA-256 mismatch: ${actualHash}`);

execFileSync("git", ["--git-dir", barePath, "update-ref", "refs/heads/demo-source", pin.revision]);
execFileSync("git", ["--git-dir", barePath, "symbolic-ref", "HEAD", "refs/heads/demo-source"]);
execFileSync(
  "git",
  ["clone", "--no-local", "--no-checkout", "--branch", "demo-source", barePath, repositoryPath],
  {
    stdio: "inherit",
  },
);
execFileSync("tar", ["-xf", "-", "-C", repositoryPath], { input: archive });
execFileSync("git", ["-C", repositoryPath, "read-tree", "HEAD"]);
const checkedOutRevision = execFileSync("git", ["-C", repositoryPath, "rev-parse", "HEAD"], {
  encoding: "utf8",
}).trim();
if (checkedOutRevision !== pin.revision) {
  throw new Error("Verified demo source archive does not match the pinned commit");
}
rmSync(barePath, { recursive: true });
