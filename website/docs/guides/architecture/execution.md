---
title: Parallel Execution
description: How datamitsu runs task groups sequentially while parallelizing tasks within each group, with fail-fast by default and a keep-going mode
---

# Parallel Execution

The executor is the third stage of datamitsu's execution pipeline. It takes the ordered task groups from the [planner](./planner.md) and runs them — sequentially between groups, in parallel within groups — stopping at the first failure by default so errors surface immediately, or running everything to the end when fail-fast is off.

## Pre-Install Phase

Before bundled fixes or tool operations begin, the runner prepares the apps
needed by the initial fix plan. For `check`, lint tools are deliberately left
until after the bundled fix, even when no configured fixer exists, so a cold
check does not provision its analyzers before the tree is finalized. Selection,
tool filters, disabled tools and platform skips still decide what enters plans.
App references come from planned tasks, not tool registry keys.

Both OCI auto-seeding and installation expand those roots to their transitive
`dependsOn` closure, including dependencies that are lazy or not required.
Required runtimes and one-time app preparation complete before execution starts.
A preparation failure or cancellation stops the run before a fixer changes files,
even under `--fail-fast=false`. Reports retain the planned tasks as not started.
Explain mode never provisions tools.

A cold run shows a separate **prepare tools** phase before the fix or lint
frame. Terminals show compact byte progress when a total is known and activity
spinners otherwise. Active rows keep their relative order across phase changes
and disappear as work finishes. Pipes and CI receive sparse progress on stderr.
Ready apps do not produce a warm-run preparation frame. If startup takes longer
without live terminal progress, a status line identifies what is taking time.
Live download rows keep bars and byte counters aligned. The fixed-width
percentage is accented when terminal colors are enabled.
Live rows sit inside the preparation frame, with activity indicators after the
name and progress details.
Transferred and total bytes occupy separate right-aligned columns, keeping the
separator and units in place as counts change. Waiting rows show the artifact
name next to the wait status. A download already visible in the same terminal
does not get a second wait row for the same installation. When another process
holds the lock, local waiters share one progress bar when the download size is
known. Waiters regroup if the holder changes, even when byte counts are unchanged.
The bar disappears when the last local wait ends. Active downloads show a smoothed
transfer rate and an estimated time to finish downloading. After three seconds
without progress the estimate clears without moving the bar. Narrow terminals
omit estimates first, then byte counters as needed to keep the bar visible.
One live queue row lists up to three not-yet-dispatched apps and the total
pending count; apps already installed are excluded.
`finalizing install` refers to making the artifact available in the local store,
not uploading it.

After bundled fixes, lint tools and parsers are prepared from a fresh plan,
after refreshing file discovery, ignore rules, and placement checks. After the
operations finish, each single-file export is checked against the tool runs it
would actually write, including eligible built-in results. A late refusal
leaves tool execution and other reports intact and removes the previous file
at the refused target. Built-in findings also remain visible if external tool
setup fails. Standalone lint checks placement and ignore rules before preparing
external tools. A late report refusal exits 5 unless a tool or built-in check
failed (1) or a coverage requirement failed (4).
An early capacity refusal still exits 2.

## Store Provisioning

Store mutations run under a shared provisioning lease, with an operating-system lock for each exact installation target. Concurrent processes wait for ownership and recheck readiness before repairing or publishing content; a partial app directory is not considered installed without its completion marker. `datamitsu store clear` takes exclusive ownership and waits for provisioning to finish. It coordinates store writers only: it does not wait for, or stop, user programs already using store content.

Installation and prepare commands run in a private provisioning worker that owns their store mutations and installer subprocesses. A shared process runner owns subprocess pipes and process-tree lifetime; it stops and reaps descendants before accepting captured output, validating completion, publishing results, or releasing ownership. In particular, pipe EOF is not treated as proof that installer descendants have stopped, and cleanup does not wait for inherited output pipes to close before stopping the tree. If the invoking CLI is cancelled or exits, the worker cleans up installer descendants before a replacement operation can write. Installer and prepare subprocesses are marked against recursive provisioning; attempts to start another provisioning operation or clear the store from one fail before acquiring a lease. Ordinary user programs are not given this restriction.

The runner retains full output only when its caller requests streaming capture. Ordinary installers drain to their configured writers without keeping an additional in-memory copy; prepare retains a bounded stderr tail for failures. Streaming progress callbacks skip stderr lines larger than 4 MiB and resume at the next newline; this limit does not truncate the captured stderr stream.

A failed prepare step includes the last 64 KiB of its stderr in the operation error returned by the worker. The parent renders that diagnostic through its normal error channel, including a JSON-L error event in structured mode. Installer stdout never becomes protocol traffic. Successful prepare output is not appended to operation results, and readiness is published only after successful execution and output validation.
Every line of the returned prepare stderr is framed, including lines separated by carriage returns, so a diagnostic cannot become a GitHub workflow command even when provisioning fails before the runner opens its command-protection region. This also applies to direct installation and quiet output.

On Windows, runtime and installer children start suspended. Their process handles require `PROCESS_SET_QUOTA` and `PROCESS_TERMINATE` for Job Object assignment, plus `PROCESS_SUSPEND_RESUME` to resume the child after assignment.

If Job Object assignment fails, startup cleanup terminates the child directly before waiting for it. Terminating the still-empty job cannot stop an unassigned suspended child.

While waiting for a target lock, datamitsu may display the current owner's phase and available real counters. Status is observational only: it is written by the lock holder outside the store under the cache-side `store-locks/status` area, carries no URLs, arguments, environment values or credentials, and does not affect lock ownership. A missing, malformed or stale status falls back to a generic wait; status is never grounds to steal a lock. Download and package counters are shown only when the installer supplies them, not inferred percentages.

Status writes are throttled, but counter updates are retained immediately. The next heartbeat publishes the latest snapshot even when no phase changes, so a long-running package installation cannot keep refreshing a status record with obsolete counters. Live progress events have a separate throttle: the first update is reported immediately, and heartbeat writes never suppress later event updates.

A failed status write preserves the previously published record and removes its temporary file. Status I/O failures do not release installation ownership or fail the installation itself. Releasing a target closes its progress reporter before unlocking; late callbacks cannot recreate its status or overwrite a replacement owner's progress.

## Skipped Tools

A tool can end up **skipped** — neither run nor failed — for one of three
reported reasons, all decided during [planning](./planner.md) so they appear in
`--explain` and never reach the pre-install phase:

- **Disabled in config** — the tool sets `skip: true`. Use this instead of conditionally omitting the tool: an omitted tool is invisible, a skipped one is reported.
- **No binary for this platform** — the tool's binary has no build for the current OS/architecture/libc. This is a **soft skip**: the run still succeeds. (Previously this aborted the whole run with an install error.)
- **Cannot narrow** — the request selected less than the operation's declared
  granularity, and the active `execution.widenTo`/`--widen-to` policy does not
  allow expanding far enough to produce a sound verdict.

Skipped tools render as faint `⊘ <tool> skipped (<reason>)` lines, contribute a `· N skipped` count to the operation footer, and surface as a `skipped` array in `--explain=json`. Other non-runs — a tool that matched no files, doesn't apply to the detected project types, or is disabled by `.datamitsuignore` — stay silent, as before.

The `--fail-on-skip` flag (on `check`/`lint`/`fix`) makes the run exit 4
**only** for platform skips — a tool you expected to run had no binary for the
runner. Intentional config skips and not-narrowable skips do not fail that flag.
Use `--require-coverage=unit` or `--require-coverage=repo` when an incomplete
narrowed answer must fail CI.

## Ready Tasks

The executor starts tasks as their prerequisites complete. An independent task
does not delay a task on another branch of the graph. The worker limit applies
to tool processes, including subprocesses for batches of files. `fix` also
checks for conflicting writes before starting a task.

`check` executes `fix` before `lint`, then plans `lint` against the files after
`fix`. Dependencies never cross that operation boundary.

## Fail-Fast Semantics

Fail-fast is the default: when any task fails, datamitsu cancels all remaining work rather than continuing to run tools that are likely to fail or produce misleading results.

The mechanism works in three steps:

1. **Failure detected:** A task in the current group exits with a non-zero status.
2. **Context cancelled:** The executor cancels the run's context with a fail-fast cause, signaling all in-flight and pending tasks.
3. **Cleanup:** Running tasks receive the cancellation signal and their process groups are stopped. Tasks that haven't started yet skip execution immediately.

Fail-fast stops a run at five levels. `--fail-fast=false` (or `DATAMITSU_FAIL_FAST=false`) turns every one of them off:

| Level                    | Fail-fast (default)                                  | `--fail-fast=false`                                                                                                                                |
| ------------------------ | ---------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Priority groups          | Stop after the first failing group                   | Every group runs in order                                                                                                                          |
| Sequential sub-groups    | The sub-groups after the failure do not start        | All run                                                                                                                                            |
| Parallel siblings        | Waiting ones are cancelled, running ones are stopped | All finish; no process is stopped because another failed                                                                                           |
| Files of a per-file task | Stop at the first failing file                       | Every file runs; the task fails with the last failing file's exit code, every file's output, and each failing file named when more than one failed |
| Operations of `check`    | Lint is not run after a failed fix                   | Lint runs after the failed fix, and its footer says so                                                                                             |

The exit code is 1 when any task failed, in both modes. Ctrl-C and `SIGTERM` stop a run in both modes: the first signal cancels the run's context with an interruption cause, so every running tool is stopped and the run reports what it did not finish, then exits 130 or 143. A second signal ends the process at once, and so does a signal that arrives while the configuration is still loading, before the run has a context to cancel. A stopped tool gets `SIGTERM`; five seconds later whatever is left of it, the processes it started included, is killed.

### FailureReason Classification

Not all failures are equal. The executor classifies each failed task:

| FailureReason   | Meaning                                                     | Shown to User?                  |
| --------------- | ----------------------------------------------------------- | ------------------------------- |
| **Independent** | The tool failed on its own merit (real failure)             | Yes, with its output            |
| **Cancelled**   | The task was stopped by fail-fast after another task failed | As `cancelled` or `not started` |
| **Interrupted** | The task was stopped because the run was interrupted        | As `cancelled` or `not started` |

A cancelled task is not a failure: it never counts toward `(N failed)`, and its output is not shown. It is not hidden either. The runner lists every planned task the run stopped — `cancelled (fail-fast)` if it had started, `not started (fail-fast)` if it had not, including the tasks of groups the run never reached — and counts them in the footer, so a reader never takes "no output" for "clean". The JSON-L stream ends each such task with a `tool_run` event of status `skip`.
The terminal lists skipped and stopped work first, then successful results,
then core and tool failures so their details stay close to the footer.

A task counts as stopped when the stop reached it while it was still running, whatever it then exits with: a tool that catches the signal and exits 1 is cancelled, not failed. A tool that had already exited when the stop went out keeps its own result.

### What a result records

Before it runs anything, the executor names every task of the plan `<tool>:<dir>:<seq>`, `seq` counting the plan's tasks from 1 in plan order, so two tasks of one tool in one directory — the files of a per-file tool — are told apart; each process is `<task>#<n>`. Every callback and every event of a task carries its name.

A task's result is more than one exit code. It lists **every process** the task planned to spawn — one per file for a tool that runs once per file, one per chunk for a list-taking tool — each with the files it was given, its state (`ran`, `cancelled`, `not-started`, `setup-failed` when its input could not be prepared or its command did not start), its exit code when it ran, its duration, the last 4 KiB of its output, its [extraction outcome](./parsers.md#extraction-outcomes) and its findings. It also has **one entry per file** the task was planned with: `ran` (with the process that checked it and that process's exit code), `cached` when the per-file cache answered, `verdict-hit` for every member of a unit whose [verdict](./caching.md#unit-verdicts-and-the-content-hash-memo) held, `cancelled`, `not-started` or `setup-failed`. The edits a formatter applied are recorded on the file they changed.

A tool whose arguments name no file — `tsc` reading `tsconfig.json` — answers for its unit, not for the files that selected the task, so its result lists the unit's members, each checked by its one process. The frame, the counts and the exit code still read the task's aggregate: every process's output joined, the last failing process's exit code and command, every finding.

A process fails when it exits non-zero, or when it exits 0 and its parsed output holds a finding at or above its operation's [`failOn`](../../reference/configuration-api.md#failing-on-findings-failon) — provided the parser module that read it takes levels only from what the tool printed. Such a process is marked as failed by its threshold, and so is its task when that is its only failure; in a batch process only the files its gating findings name count as failed. Under fail-fast it stops a run like any other failure.

A task that failed on its own and stopped short — the rest of a per-file loop after a failing file under fail-fast, the chunks a cancellation reached before they started — names the files it never checked, under its failure: `⊘ alpha  2 files not run (fail-fast): src/b.txt, src/c.txt`.

### The report of a run

When a run is asked for a report (`--report`), the runner folds every task's result into one record as the task completes, and builds the document once the last operation has ended: operations, then the tools of each, then one invocation per process with the files it answered for and the findings it reported, plus the tasks the planner skipped and the run stopped. Every renderer reads that record and nothing else, which is what lets a report of `check` be one document and a report be written after a failure. The record holds no command line and no environment, and is never cached. See the [Reports guide](../reports.md) and [Reports](../../reference/cli-commands.md#reports).

### Snapshots around the steps of a fix

When a run records `fix` changes, the runner takes a working-tree snapshot before
execution. As each task completes, the runner snapshots only that task's write
scope, before another task can write to the same scope. Disjoint writers can keep
running while this snapshot is taken. A failed or cancelled writer is observed in
the same way. A final snapshot records changes outside these scopes at operation
level.

```mermaid
sequenceDiagram
    participant R as Runner
    participant E as Executor
    R->>R: snapshot 0
    R->>E: Execute(plan)
    E->>R: writer A completed
    R->>R: snapshot and diff only A's paths
    E->>R: writer B completed
    R->>R: snapshot and diff only B's paths
    E->>R: all writers completed
    R->>R: final snapshot for changes outside task scopes
```

A snapshot that cannot be taken stops the observation for the rest of the operation, which then says it was not observed; `lint` takes none. A formatter that writes its result on stdout is applied by the executor itself, which keeps the unified diff of the change when `--report patch` asks for it — the only moment both versions exist.

**Example scenario:**

```
eslint and tsc start in parallel. custom-check depends on eslint.

1. eslint finds errors → exits with code 1 → marked as Independent failure
2. Context cancelled with the fail-fast cause
3. tsc receives cancellation → marked as Cancelled
4. User sees: eslint's errors, then "⊘ tsc  cancelled (fail-fast)"
   and "⊘ custom-check  not started (fail-fast)"
```

## Tool Ordering

Add a dependency when one tool must see the result of another. For example,
make a formatter's `fix` depend on the fixer that rewrites the formatter's
input. Write conflicts alone are not dependencies: the scheduler prevents
simultaneous writes, but it does not treat an unrelated writer's failure as a
prerequisite failure.

## The Environment a Tool Receives

A tool started by `fix`, `lint` or `check` — the language server's format lane included — gets the environment datamitsu was started with, minus the variables that make tools change what they print: `GITHUB_ACTIONS`, the AI agent markers and `FORCE_COLOR`/`CLICOLOR_FORCE`. The variables its operation names in [`inheritEnv`](../../reference/configuration-api.md#inheriting-host-variables-inheritenv) come back with the host's values, the app's `env` and then the operation's `env` are layered on top, and `NO_COLOR=1` is set last, where nothing can override it. `CI` and every other CI variable pass through. Before a parser reads the output, ANSI sequences a tool printed anyway are removed; the failure frame keeps them. `datamitsu exec` does none of this. The generated [Tool Environment](../../reference/tool-environment.md) page lists every variable and why.

## Progress Tracking

The executor reports progress differently depending on the environment:

**Interactive terminal (non-CI):**

- A live progress bar shows task completion across the current group.
- Per-file progress updates the bar as each file is processed.
- The bar disappears when the group completes.

**CI environment:**

- No progress bar (CI terminals don't support carriage return rewriting).
- A start message is printed when each tool begins: `Starting prettier...`
- Percentage milestones are printed at 25% intervals to indicate liveness.
- Final results appear after all groups complete.

The environment is detected automatically. CI mode activates when the `CI` environment variable is set (a convention followed by GitHub Actions, GitLab CI, Jenkins, and most CI systems). Datamitsu never sets `CI=true` itself — it respects whatever the system provides.

### Concurrency Control

The number of parallel tasks is controlled by `DATAMITSU_MAX_PARALLEL_WORKERS`. The default is dynamic based on CPU count:

```
max(4, floor(NumCPU * 0.75)), capped at 16
```

On an 8-core machine, this means 6 parallel workers. On a 2-core machine, the minimum of 4 still applies. You can override this for CI environments where you want more or fewer workers:

```bash
# Use more workers on a beefy CI runner
DATAMITSU_MAX_PARALLEL_WORKERS=12 datamitsu check

# Use fewer workers to reduce memory pressure
DATAMITSU_MAX_PARALLEL_WORKERS=2 datamitsu check
```

### Batch Chunking

When a tool operates on many files, the executor may need to split them into multiple batches to stay within command-line length limits (OS-imposed limits on argument length). Each batch runs as a separate process, and batches within the same task run in parallel.

This is transparent to tool configuration — you don't need to handle batching yourself. The executor automatically chunks the file list and merges results.
