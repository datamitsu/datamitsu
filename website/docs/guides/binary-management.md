---
title: Binary Management
description: How datamitsu downloads, verifies, and stores binary apps
---

# Binary Management

datamitsu downloads, verifies, and stores tool binaries so your entire team uses the exact same versions across all platforms. Once configured, binaries are managed automatically with no manual installation required.

## How It Works

When you run a tool through datamitsu (e.g., `datamitsu exec lefthook`), the binary manager:

1. Checks the global store for a matching binary
2. If absent, downloads the binary from the configured URL
3. Verifies the SHA-256 hash of the downloaded file
4. Extracts the binary from its archive format
5. Stores the result at a content-addressed path
6. Executes the binary with your arguments

All of this happens transparently. After the first download, subsequent runs use the stored binary instantly.

## Defining a Binary App

Binary apps are defined in your configuration with platform-specific URLs and hashes:

```javascript
/// <reference path=".datamitsu/datamitsu.config.d.ts" />

function getConfig(config) {
  return {
    ...config,
    apps: {
      ...config.apps,
      lefthook: {
        binary: {
          binaries: {
            darwin: {
              amd64: {
                unknown: {
                  url: "https://github.com/evilmartians/lefthook/releases/download/v1.6.1/lefthook_1.6.1_MacOS_x86_64.gz",
                  hash: "sha256:abc123...",
                  contentType: "gz",
                },
              },
              arm64: {
                unknown: {
                  url: "https://github.com/evilmartians/lefthook/releases/download/v1.6.1/lefthook_1.6.1_MacOS_arm64.gz",
                  hash: "sha256:def456...",
                  contentType: "gz",
                },
              },
            },
            linux: {
              amd64: {
                glibc: {
                  url: "https://github.com/evilmartians/lefthook/releases/download/v1.6.1/lefthook_1.6.1_Linux_x86_64.gz",
                  hash: "sha256:789abc...",
                  contentType: "gz",
                },
              },
            },
          },
        },
      },
    },
  };
}
globalThis.getConfig = getConfig;
globalThis.getMinVersion = () => "0.0.1";
```

The `binaries` map uses a three-level nested structure: `os → arch → libc → BinaryOsArchInfo`. Linux platforms use `"glibc"` or `"musl"` as the libc key; non-Linux platforms use `"unknown"`.

## Hash Verification

Every binary download requires a SHA-256 hash. This is a strict security requirement -- datamitsu will refuse to download any binary without a hash.

The hash is verified after download and before extraction. If the hash doesn't match, the download is rejected and an error is returned. This protects against:

- Corrupted downloads
- Tampered binaries
- Supply chain attacks

Hashes are canonical SHA-256 digests — `sha256:` followed by 64 lowercase hex characters:

```javascript
hash: "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855";
```

A bare 64-hex pin is rejected at config load.

## Supported Archive Formats

datamitsu supports extracting binaries from these archive formats:

| Format    | Extension  | Description                |
| --------- | ---------- | -------------------------- |
| `tar.gz`  | `.tar.gz`  | Gzip-compressed tar        |
| `tar.xz`  | `.tar.xz`  | XZ-compressed tar          |
| `tar.bz2` | `.tar.bz2` | Bzip2-compressed tar       |
| `tar.zst` | `.tar.zst` | Zstandard-compressed tar   |
| `tar`     | `.tar`     | Uncompressed tar           |
| `zip`     | `.zip`     | Zip archive                |
| `gz`      | `.gz`      | Single gzip file           |
| `bz2`     | `.bz2`     | Single bzip2 file          |
| `xz`      | `.xz`      | Single xz file             |
| `zst`     | `.zst`     | Single zstandard file      |
| `binary`  | -          | Raw binary (no extraction) |

## Platform Support

datamitsu supports a three-dimensional target model:

- **Operating Systems**: darwin (macOS), linux, freebsd, openbsd, windows
- **Architectures**: amd64, arm64, aarch64
- **Libc** (Linux only): glibc, musl, unknown

On Linux, datamitsu automatically detects the libc implementation (glibc vs musl) via multi-stage detection (ldd parsing, ELF interpreter reading, loader path globbing). When a musl-specific binary is available, it is selected automatically. When only a glibc binary exists, datamitsu falls back with a warning.

Not every tool needs to support all platforms. Define only the OS/arch/libc
combinations for which the tool publishes downloads. A direct
`datamitsu exec <app>` fails with a platform error when none matches; a
`fix`/`lint`/`check` plan reports that tool as skipped. Add `--fail-on-skip` in
CI when an unavailable platform binary must fail the run.

## Content-Addressed Storage

Binaries live in the global content-addressed store. A single executable is
stored at `{store}/.bin/{name}/{storeKey}/{name}` (`{name}.exe` on Windows).
The final component is the executable's name, so process monitors identify the
running tool by name rather than by hash. With `extractDir: true`, datamitsu
keeps the existing directory layout and runs the archive's `binaryPath` inside it.

The store key is computed from:

- The binary's URL, hash, format, and extraction metadata
- The resolved target (OS, architecture, and libc)

This means changing any configuration detail (like upgrading to a new version) or running on a different libc variant selects a new store path and triggers a fresh download. Glibc and musl binaries get separate entries.

The named layout uses a new store key for single-file apps. Older cache entries
are left in place but not reused by the new core. The first run downloads or
seeds the new entry. Rebuild and re-pin OCI bundles for offline consumers before
upgrading the core: a bundle built with the old layout does not contain the new
entry.

### Migrating OCI bundles to the named layout

A bundle built by an older core carries each single-file app as a bare file at
`.bin/{name}/{configHash}`. This core recognizes that exact target for every
single-file app the configuration declares and never installs it:

- A full `datamitsu store seed`, or `datamitsu store import` without `--apps`,
  stops before downloading any layer. Nothing is placed in the store and no seed
  marker is written. The error lists each affected app and layer and asks you to
  rebuild the bundle with this core and re-pin `oci.digest`.
- A seed marker written by an older core for such a bundle no longer counts:
  `datamitsu store status` reports the bundle as not fully seeded and the app as
  not present, and a repeated full seed reports the rebuild error.
- Automatic pulls before `check`, `lint`, `fix`, `install` and `init` skip the
  old layer. Online, the app is downloaded and verified directly. If the bundle
  carries both the old and the new layer, the new one is seeded.
- `datamitsu store seed --apps <app>` fails for an app that has only the old
  layer and names that layer.

Layers of extractDir apps, runtimes, other app versions and other bundles are
not affected.

To migrate an offline deployment, upgrade the core on the machine that builds
the bundle, rebuild and push the bundle, update `oci.digest` in the
configuration, then seed or import the new bundle on the consumers.

### Store Location

By default, the store is a child of the standard user cache directory:

- **All platforms**: `~/.cache/datamitsu/store/`

You can override this location by setting the `DATAMITSU_CACHE_DIR` or `XDG_CACHE_HOME` environment variable.
Relative `DATAMITSU_CACHE_DIR` values are resolved against the invoking working directory before the cache and store roots are used, so worker processes and the parent agree on one absolute store location.

Use `datamitsu store path` to see the exact path, and `datamitsu store clear` to remove all stored binaries.

Concurrent datamitsu processes coordinate store changes with shared provisioning leases and per-target locks. A target is rechecked after lock acquisition, so waiters reuse a completed install rather than publishing over one another. Store clearing waits for provisioners and blocks new ones while it removes content; it does not stop user programs that are already running.
During a cross-process wait, the CLI may show the current install phase and real byte or package counters when available. This status is informational and is stored outside the store in the cache-side `store-locks/status` area; cache clearing preserves it. Missing, malformed or stale status produces a generic wait and never permits lock stealing. No progress percentage is invented when an installer provides no counters.
Installation progress identifies the configured app, not its content-addressed store key. Repeated reports of an unchanged phase without new counters do not produce additional progress lines; a phase transition or a separate installation remains visible.
Managed content bundles in `{store}/.bundles/` have their own readiness marker and are staged before atomic publication. Markerless bundle entries left by older runs are treated as incomplete and rebuilt once on the next provisioning attempt; this is separate from the app readiness-marker contract. See [Managed Content](./managed-content.md#how-store-keys-work).

### Installations That Are Not Ready

A single-file installation is ready only when its directory holds exactly one
entry: the regular executable named after the app, executable on Unix. An
`extractDir` installation must contain its `binaryPath`. datamitsu does not run
an executable that has anything beside it, such as a text file saved into the
directory, because no published SHA-256 covers that extra entry.

Online, datamitsu downloads, verifies, and stages the replacement before it
removes the old installation under its target lock. If the download or staging
fails, the old files stay in the store.

With `DATAMITSU_OFFLINE` set, nothing can be downloaded. datamitsu checks this
before it removes anything, so the installation stays exactly as it is and the
command fails with an error that names the app and the check that failed, for
example:

```text
binary tool is in the store but its installation is not ready to run:
binary installation …/.bin/tool/<storeKey> holds unexpected entry "NOTES.txt" beside tool; …
```

The error still reports offline mode, so scripts that detect offline failures
keep working. To recover without the network, do one of the following:

- If the error names an unexpected entry, remove only that entry so the
  executable is alone in its directory.
- Import a verified bundle that covers the app with `datamitsu store import`.
  The seeder replaces the installation under its target lock.
- Run the command once online so datamitsu reinstalls the app.

An installation that is missing entirely still fails offline with the regular
blocked-download error.

## Concurrent Downloads

When running `datamitsu init`, binaries are downloaded concurrently. The default concurrency is 3, controllable via the `DATAMITSU_CONCURRENCY` environment variable:

```bash
DATAMITSU_CONCURRENCY=10 datamitsu init
```

Progress bars are displayed during downloads so you can see what's being fetched.

## Download Timeouts and Retries

Downloads have **no overall timeout** — a large archive on a slow link is a healthy download that simply takes a while. Instead, each attempt is watched for progress: if no data arrives for 2 minutes, the attempt is aborted with a `stalled: no data received` error and retried automatically (up to 4 attempts with exponential backoff).

The end-to-end time of a single app install (download + extract + verify) is bounded by `DATAMITSU_INSTALL_TIMEOUT` (600 seconds by default; `0` disables the deadline). On very slow connections raise it for the affected runs:

```bash
DATAMITSU_INSTALL_TIMEOUT=3600 datamitsu init
```

The effective value is introspectable via `datamitsu config runtime | jq .installTimeoutSeconds`.

## Version Checks

Apps can optionally configure version checks used by `datamitsu devtools verify-all`:

```javascript
lefthook: {
  binary: {
    // ... binaries definition
  },
  versionCheck: {
    args: ["version"],  // default is ["--version"]
  },
}
```

Set `versionCheck: { disabled: true }` to skip version checking for tools that don't support it.

## ExtractDir Mode

Some tools need their entire archive extracted as a directory tree rather than a single binary: a JDK distribution, or `protoc`, which finds its well-known types in the `include/` directory beside its own binary and fails on `import "google/protobuf/timestamp.proto"` when only the executable is installed. Set `extractDir: true` in the OS/arch info, and name the command inside the tree with `binaryPath`:

```javascript
binary: {
  binaries: {
    linux: {
      amd64: {
        glibc: {
          url: "https://github.com/protocolbuffers/protobuf/releases/download/v36.2/protoc-36.2-linux-x86_64.zip",
          hash: "sha256:0000000000000000000000000000000000000000000000000000000000000000", // replace with the expected SHA-256 digest
          contentType: "zip",
          binaryPath: "bin/protoc",
          extractDir: true,
        },
      },
    },
  },
}
```

The whole tree is installed under one store directory and `binaryPath` is what runs, so the binary sees its files where the archive put them. `binaryPath` is required with `extractDir`, must be exact, and the `contentType` must be a tar or zip archive. Install fails when the archive does not contain the path, and `devtools verify-all` checks that the path is an executable.

Extraction cannot write outside its destination directory, even through a
symbolic link. TAR links must have relative targets within that directory.
Links that point outside it or have a symbolic link as a parent are skipped.

Exact means more than it does for a single-file entry. Extracting one file finds `binaryPath` by its last component when the full path is not in the archive, so a guessed path like `protoc-36.2/protoc` extracts `bin/protoc` and passes `--verify-extraction`; an extracted directory is not searched, so the same guess fails the install. `devtools pull-releases` writes neither `extractDir` nor a path it could not guess, so set both after loading a registry, per operating system:

```javascript
for (const [os, archMap] of Object.entries(apps.protoc.binary.binaries)) {
  for (const libcMap of Object.values(archMap)) {
    for (const entry of Object.values(libcMap)) {
      entry.extractDir = true;
      entry.binaryPath = os === "windows" ? "bin/protoc.exe" : "bin/protoc";
    }
  }
}
```
