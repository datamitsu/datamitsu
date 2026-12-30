---
title: Task Planning
description: How datamitsu selects tasks and resolves their dependencies
---

# Task Planning

The planner is the second stage of datamitsu's execution pipeline. It takes the list of discovered files and transforms them into an ordered execution plan — deciding what runs when, what can run in parallel, and what must wait.

## Shared Repository Inventory

The runner performs one gitignore-aware traversal at the git root and sorts the
result. That same immutable inventory feeds the bundled `.datamitsuignore`
fix/lint checks and is seeded into the planner for glob matching, project
detection, unit membership, and narrowing. A `check` run therefore does not walk
the same tree once for fix, again for lint, and again for planning.

`Planner` can still initialize itself with a fallback walk when used outside the
normal runner path. Invalidating a planner discards an earlier seed, so a stale
inventory is never silently reused.

## Skip Detection

As it enumerates tools in stable name order, the planner records three kinds of
**skipped tools** alongside the runnable tasks. A tool is reported as
skipped when, after it is found applicable to the project and operation:

- it sets `skip: true` in config, or
- its backing binary has no build for the current OS/architecture/libc, or
- a narrowed selection needs a wider unit/repository verdict than the active
  widening policy permits.

Plan-time detection makes all three visible in `--explain` and keeps
platform-unsupported apps out of the [pre-install phase](./execution.md#pre-install-phase).
Tools that are merely inapplicable (no matching files, wrong project type, or
disabled by `.datamitsuignore`) remain silent. A not-narrowable skip counts
against `--require-coverage`; only platform skips participate in
`--fail-on-skip`.

## Task Dependencies

The planner first selects tasks for the requested operation, files and projects.
It then resolves each operation's `dependsOn` against those selected tasks.
The selection does not widen to include missing prerequisites.

```mermaid
flowchart LR
    fix["Fix source"] --> format["Format source"]
    docs["Fix documentation"]
```

In this plan, the source formatter waits for the source fixer. Documentation
work can start independently and does not delay source formatting. The executor
checks write conflicts separately before dispatch.

`--explain` reports the concrete plan. Configuration authors should declare
dependencies only where one tool's result is needed by another. See the
[configuration API](../../reference/configuration-api.md#tools-tools).

## CWD-Subtree Restriction

When you run datamitsu from a subdirectory instead of the repository root, that
subtree becomes the initial selection. File-complete work remains inside it;
coarser operations may widen to a containing unit when policy permits. This is
useful in large monorepos where you want to start with only the package you are
working on without silently accepting an incomplete project-wide answer.

**Behavior from different directories:**

```bash
# From repository root — processes everything
~/repo$ datamitsu check
# → Runs all tools on all files across all projects

# From a subdirectory — starts with that subtree as the selection
~/repo$ cd services/api
~/repo/services/api$ datamitsu check
# → File-complete work stays inside services/api/
# → Unit-complete work may widen to the containing project (default policy)
# → Whole-repository work is reported as not narrowable
```

Scope chooses the working directory; granularity decides whether narrowing is
sound:

| Operation shape                        | Behavior from a subdirectory                                                    |
| -------------------------------------- | ------------------------------------------------------------------------------- |
| File-granularity, any compatible scope | Uses only selected matching files                                               |
| Unit-granularity, `per-project` scope  | Runs complete selected/containing units when `widenTo` permits (default `unit`) |
| Repo-granularity, `repository` scope   | Reported not narrowable unless `--widen-to=repo`; then runs the whole repo      |

A repository-scoped operation with `{file}` or `{files}` is normally inferred
as file-granularity, so it can still run once from the git root with a narrowed
file list. Repository **scope** alone is not a reason to skip it.

**Example monorepo:**

```
repo/
├── packages/
│   ├── frontend/   (package.json)
│   ├── backend/    (go.mod)
│   └── shared/     (package.json)
└── services/
    └── api/        (go.mod)
```

```bash
# From repo/packages/ — processes frontend, backend, and shared
~/repo/packages$ datamitsu check

# From repo/packages/frontend/ — processes only frontend
~/repo/packages/frontend$ datamitsu check

# From repo/services/ — processes only the api service
~/repo/services$ datamitsu check
```

The restriction uses path-component-aware containment checks, so sibling paths
with similar prefixes are excluded (`services/api` does not include
`services/api-admin`). For unit work, the nearest detected project containing
the selection can also be retained when the widening policy permits it.

## File-to-Project Assignment

When a tool has `per-project` scope with file globs, the planner needs to decide which project each matched file belongs to. It uses a **nearest-parent algorithm**:

1. Sort all detected projects by path depth (deepest first).
2. For each matched file, walk through the sorted projects.
3. The first project whose path is a parent of the file path wins.
4. Files not under any detected project are assigned to the repository root.

This matters in monorepos with nested projects:

```
repo/
├── packages/
│   ├── frontend/        (package.json)  ← Project A
│   │   └── src/
│   │       └── app.ts                   ← Assigned to Project A
│   └── shared/          (package.json)  ← Project B
│       └── src/
│           └── utils.ts                 ← Assigned to Project B
└── config.ts                            ← Assigned to repo root
```

Each file belongs to exactly one project — its nearest parent. This prevents duplicate processing when projects are nested. The tool then runs once per project with only that project's files, using the project directory as the working directory.
