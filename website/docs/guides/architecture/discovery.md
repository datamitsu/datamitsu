---
title: File Discovery & Project Detection
description: How datamitsu finds files, applies Git, Jujutsu, and Mercurial ignore rules, and detects project boundaries
---

# File Discovery & Project Detection

File discovery is the first stage of datamitsu's execution pipeline. It walks the repository tree to find files that match tool glob patterns, while project detection identifies independent project boundaries within monorepos. Together they determine _what_ files exist and _where_ projects live before the [planner](./planner.md) decides what to do with them.

## VCS-Aware Traversal

Datamitsu selects the nearest independent repository workspace. Git submodules retain Git's existing topmost-superproject rule unless a nearer independent Jujutsu or Mercurial workspace owns the current directory.

{/* cspell:words jjignore hgignore rootglob subinclude hgrc */}

For Git, the walker applies `.gitignore`, `core.excludesFile`, and the repository's common `info/exclude` in Git precedence order. A colocated Jujutsu workspace uses these same Git sources. A non-colocated Git-backed Jujutsu workspace reads the Git backend's `info/exclude`; Jujutsu has no `.jjignore` file.
When `init` provisions AI profiles or skills in a colocated Jujutsu workspace
inside a Git linked worktree, it writes the generated-file patterns to both
native targets: the JJ backend's `info/exclude` and Git's common
`info/exclude`. JJ reads the backend file; Git reads the common file. For an
ordinary colocated checkout, both resolve to the same file and the write occurs
once.

For Mercurial, the walker asks `hg status --ignored` for ignored paths. This preserves native `.hgignore` syntax (`regexp`, `glob`, and `rootglob`), `include`/`subinclude`, and `[ui] ignore` settings, including local settings in a shared working copy. When `init` adds AI artifact exclusions, it writes the machine-generated `[ui] ignore.datamitsu` entry to `.hg/hgrc-not-shared`, so a shared working copy does not inherit it with paths resolved against the wrong root.

### Missing vs. Invalid Repository Metadata

Discovery treats "no repository" and "broken repository" differently:

- **No repository marker:** the scan proceeds without a repository. The walker
  still applies any `.gitignore` files it encounters, but there are no
  repository-level exclude sources.
- **Invalid marker:** if a `.git` marker exists but cannot be resolved (for
  example a `.git` file without a usable `gitdir:` pointer), discovery stops
  with the original repository detection error. No files are returned and no
  directories are reported; datamitsu does not guess a repository root.

Once a valid repository root is resolved, nested `.git`, `.jj`, and `.hg`
entries below it (such as a submodule's `.git` file) are skipped as metadata.

### How It Works

The runner keeps the repository type selected from the invocation directory, including when it scans again after fixes. If Git discovery crossed a mount boundary, a colocated `.jj` or `.hg` marker at the root does not switch the scan to that provider. Each scan shares its sorted result with downstream consumers. At each level, the walker:

1. Checks for a `.gitignore` file where Git-compatible rules apply and merges its rules with the parent's rules
2. Skips `.git`, `.jj`, and `.hg` metadata directories, plus symlinks
3. Processes subdirectories in parallel (up to 8 concurrent goroutines)
4. Collects non-ignored files in a thread-safe accumulator

After the parallel walk finishes, the complete absolute-path list is sorted once.
That deterministic inventory is reused by bundled `.datamitsuignore` validation,
project detection, glob matching, unit membership, and both halves of
`datamitsu check`.

```mermaid
graph TD
    R["Repository Root"] --> G["Collect VCS ignore rules"]
    G --> W["Walk directory tree"]
    W --> C{".gitignore match?"}
    C -->|"Yes"| S["Skip file/directory"]
    C -->|"No"| D{"Directory?"}
    D -->|"Yes"| N["Enter subdirectory (parallel)"]
    D -->|"No"| F["Add to file list"]
    N --> G2["Merge child .gitignore rules"]
    G2 --> W

    style R fill:#e8f4fd,stroke:#2196f3
    style S fill:#ffebee,stroke:#f44336
    style F fill:#e8f5e9,stroke:#4caf50
```

### Why It Matters

- **No wasted work:** Git and Git-backed Jujutsu ignored directories are skipped before descent. Mercurial uses `hg status --ignored`; it filters ignored files after the walk, so it may enter an ignored directory.
- **Correct behavior:** The same untracked files your selected VCS reports as ignored are excluded from discovery.
- **Cascading rules:** Git-compatible `.gitignore` rules in subdirectories extend (not replace) the parent's rules, matching Git.
- **Git's precedence:** For Git and Git-backed Jujutsu, `core.excludesFile` is weakest, `info/exclude` overrides it, and any `.gitignore` overrides both. Git linked worktrees share the common repository's `info/exclude`.

## Project Auto-Detection

In monorepos with multiple packages, tools need to know which project each file belongs to. datamitsu detects projects by looking for **marker files** — files whose presence indicates a project root.

### Marker-Based System

Each project type is defined by a list of marker glob patterns:

```javascript
export function getConfig(input) {
  return {
    ...input,
    projectTypes: {
      typescript: {
        markers: ["package.json"],
        description: "Node.js / TypeScript project",
      },
      golang: {
        markers: ["go.mod"],
        description: "Go module",
      },
      python: {
        markers: ["pyproject.toml"],
        description: "Python project",
      },
    },
  };
}
```

The detector scans the shared file inventory and matches each path against the
marker patterns; it does not traverse the repository again. Every directory
containing a matching marker becomes a detected project location. A single
repository can contain dozens of detected projects across multiple types.

### How Tools Use Project Types

Tools declare which project types they apply to via the `projectTypes` field. When the planner creates tasks, it only assigns a tool to projects that match:

```javascript
tools: {
  tsc: {
    projectTypes: ["typescript"],
    operations: {
      lint: {
        app: "typescript",
        args: ["--noEmit"],
        scope: "per-project",
        globs: ["**/*.ts", "**/*.tsx"],
        priority: 20,
      },
    },
  },
  "golangci-lint": {
    projectTypes: ["golang"],
    operations: {
      lint: {
        app: "golangci-lint",
        args: ["run"],
        scope: "per-project",
        globs: ["**/*.go"],
        priority: 20,
      },
    },
  },
},
```

With this configuration in a monorepo:

- `tsc` runs only in directories containing `package.json`
- `golangci-lint` runs only in directories containing `go.mod`
- Neither tool wastes time in projects it doesn't apply to

### What Happens When Markers Are Missing

If a tool specifies `projectTypes: ["typescript"]` but no `package.json` exists anywhere in the repository, that tool simply produces zero tasks. No error, no warning — the tool is silently skipped because there are no matching projects.

This is intentional: a shared configuration can define tools for many project types, and only the relevant ones activate based on what the repository actually contains.

### Monorepo Example

Consider this repository structure:

```
repo/
├── packages/
│   ├── frontend/
│   │   ├── package.json      ← typescript project detected
│   │   └── src/
│   ├── api/
│   │   ├── go.mod             ← golang project detected
│   │   └── main.go
│   └── shared/
│       ├── package.json      ← typescript project detected
│       └── src/
└── services/
    └── worker/
        ├── pyproject.toml     ← python project detected
        └── main.py
```

datamitsu detects four projects:

| Project              | Type       | Tools that apply      |
| -------------------- | ---------- | --------------------- |
| `packages/frontend/` | typescript | eslint, tsc, prettier |
| `packages/shared/`   | typescript | eslint, tsc, prettier |
| `packages/api/`      | golang     | golangci-lint         |
| `services/worker/`   | python     | ruff, mypy            |

Each tool runs independently in its project directory with isolated cache paths — see [Caching Strategy](./caching.md) for details on per-project cache isolation.

## How Discovery Feeds the Pipeline

The output of file discovery and project detection flows directly into the [planner](./planner.md):

1. **File list** — all non-ignored files in the repository, used to match tool glob patterns
2. **Project locations** — detected project directories and their types, used to scope per-project tools
3. **CWD restriction** — when running from a subdirectory, both file list and project locations are filtered to the current subtree (see [CWD-Subtree Restriction](./planner.md#cwd-subtree-restriction))

The expensive tree traversal is centralized, but the planner is not completely
filesystem-free. For unit/repository verdicts it stats and hashes the shared
inventory's members and resolves guard files such as ancestor markers, lock
files, absolute file arguments, and `invalidateOn` paths. A planner constructed
outside the normal runner can also fall back to its own discovery walk when no
inventory was seeded.
