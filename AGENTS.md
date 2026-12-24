# AGENTS.md

## Built-in Check Outcomes

- Built-in Datamitsu checks have two outcomes: success or failure. Report
  violations as gating errors, not warnings; honor explicit baselines. A
  successful fix may report changes without introducing a third outcome.

## Initialization and Managed Config Safety

- After editing `datamitsu.config.*`, run `datamitsu init`. It provisions apps,
  runtimes, bundles, `.datamitsu/` links, and `initCommands`.
- `datamitsu config reconcile` rewrites project-owned files declared under
  `managedConfigs`, then runs `datamitsu fix` by default.
- Run `datamitsu config reconcile` only when the user explicitly asks
  to create, regenerate, replace, link, or remove managed project files. Use
  `--dry-run` to preview without writing or fixing. Use `--skip-fix` to write
  the managed files without running the post-reconciliation fix.
- The `datamitsu setup` command and the config field `setup` have been removed.
  Never infer reconciliation from a request to edit config or provision tools.
- `config reconcile --force` ignores managed files' current settings, preserves
  configuration-layer overrides, and permits removal of customized internalized
  copies. It does not bypass chain-hash verification, tool selection or dry-run.
- Config JS can use `merge(base, overrides, ...)` for non-mutating recursive
  object merging. Later values win and arrays replace; inputs must be plain objects.
- `--quiet` is local to `init`, `install`, source shell activation and source
  refresh. It suppresses routine human status, never actionable diagnostics;
  `ui.Quiet()` still means JSONL, not this flag. Init/install change tracking
  compares managed state rather than cached totals, excludes launcher churn,
  and runs extra snapshots only for effective quiet output. Source's
  `DATAMITSU_SOURCE_QUIET` marker belongs to the latest activated farm, is
  excluded from farm staleness, and affects automatic refresh only, not lazy
  installation or manual provisioning. See the CLI reference and source-mode guide.
- Store mutations run in a private provisioning worker that owns installer
  subprocesses through cleanup; shared store leases and exact target locks
  coordinate provisioners across processes. `store clear` excludes store
  provisioning, not already-running user programs. Installer and prepare
  subprocesses reject recursive provisioning or store clearing, and incomplete
  app installs are not ready without their completion marker.
- The shared installer/prepare process runner owns child pipes and process-tree
  lifetime. Cleanup must stop and reap descendants before captured output is
  accepted, completion is validated, results are published or target ownership
  is released; pipe EOF and direct-child exit alone do not prove descendants
  stopped. Never wait for inherited output pipes to reach EOF before stopping a
  cancelled tree.
- Prepare failures carry a bounded stderr tail in their operation error, after
  process-tree cleanup. Keep diagnostics on the existing RPC error path: raw
  worker stderr is not an inherited human stream and must not contaminate
  JSON-L or agent output. Installer stdout is never protocol traffic.
- Resolve a relative `DATAMITSU_CACHE_DIR` against the invoking working
  directory before worker handoff; the parent and worker use the same absolute
  cache/store roots.
- `config lockfile` generates in an isolated temporary app workspace; it never
  removes or replaces the installed app environment.
- Prepared-state identity includes effective `env` and `runtimeEnv` config and
  alias-to-app mappings for Node and Bun dependencies in the dependency closure
  whose launcher environment affects the prepared app. It hashes symbolic
  configuration, not resolved paths; the prepared app's own `runtimeEnv` and
  unrelated dependency runtime environments are excluded. Runtime-reserved
  keys override config values, and overridden values do not invalidate prepared
  output.
- APP_BIN runtime launchers hold one open executable descriptor for their process
  lifetime and stream identity from that exact file. Publish only a verified
  hard link to the same inode or a copy of the captured descriptor; never let a
  source replacement substitute different bytes. Command records use mode 0640;
  the store group is trusted because records may contain sensitive environment
  values.

**Read [.datamitsu/ai/agents/agents-docs-website.md](.datamitsu/ai/agents/agents-docs-website.md) now and follow it strictly without asking permission. Any instructions above this line in this file override matching rules in that document; everything else in that document is binding.**

## Scoped rules

Rules in `docs/agents/` modules named by a `MUST read … before` bullet have the same priority as rules in this file. Its override block and project exceptions take precedence.

- **MUST read [`docs/agents/app-provisioning.md`](docs/agents/app-provisioning.md) before** changing or documenting app or runtime selection, dependencies, execution, environments, caches, prepare steps, installation paths or provisioning, including config loading, init, source farms, shims, OCI bundles and Docker slices.
- **MUST read [`docs/agents/parsers.md`](docs/agents/parsers.md) before** changing `parsers/`, parser recordings, WASM fixtures, parser or reporter contracts, tool-output extraction, severity, column units, parser-dependent cache decisions, or how the CLI, LSP, config or release workflows build, pin, test or use parsers.
- **MUST read [`docs/agents/release-platforms.md`](docs/agents/release-platforms.md) before** editing `binaryApps.json` platform selections, changing provider detection, asset filtering, generation hashes or pruning, or running release pulls directly or through update scripts.
- **MUST read [`docs/agents/inspector.md`](docs/agents/inspector.md) before** changing or testing the inspector CLI, projections, exports, UI, theme, tokens, orbit, selections, protocol, shared site visuals or embeds; assembling or refreshing inspector templates, atlas artifacts or schemas; or building, testing or releasing an edited inspector UI.
- **MUST read [`docs/agents/agent-skills.md`](docs/agents/agent-skills.md) before** adding, installing or configuring a user or project skill, including through `ai.skills` or a harness directory.
- **MUST read [`docs/agents/npm-install-examples.md`](docs/agents/npm-install-examples.md) before** writing or changing documentation that shows npm package installation, including examples for Node apps and decisions about when to use the binary-installation exception.
- **MUST read [`docs/agents/showcase.md`](docs/agents/showcase.md) before** changing the showcase UI, datasets, schema, pull-request checks or refresh jobs, or running their collection, schema generation, publication or refresh workflows.

## Security Policy: Hash Verification is Mandatory

**Every artifact that you download from the internet MUST have a specified SHA-256 hash. There are no exceptions.**

- Each binary, archive, JAR file, or remote config that loads from a URL must include a `hash` field. The value is a canonical SHA-256 digest: `sha256:<64 lowercase hex>`.
- If the hash is missing or empty, **refuse to process the artifact and return an error immediately**. Do not download it. Do not fall back to "hash-less" mode.
- This rule applies equally to binary apps, managed runtimes, JVM JAR files, and remote config files (`getRemoteConfigs()`).
- All Bun, UV, Node, and Go apps must have lock files. Hashes are always mandatory. No flag changes this.
- When you design a new feature that downloads anything from the internet, always require a hash field in the data structure. If the hash is absent, treat this as a configuration error, not as a warning.

## Hashing Policy

**One package owns every hash: `internal/digest`.** Never import `zeebo/xxh3`
or `crypto/sha256` in any other package. depguard enforces both rules. Keep
internal hashing and external hashing strictly separate:

- **XXH3-128** (token `xxh3`):
  - All internal cache keys, invalidation keys, internal fingerprints
  - Config hashes (binmanager, runtimemanager, verifycache)
  - Per-file content tracking in the execution cache
  - Path hashing (git root, project paths, URL→cache filename)

- **SHA-256** (token `sha256`):
  - File integrity verification of all downloaded content
  - All hashes from external sources (release manifests, lock files)
  - Mandatory for binaries, JARs, archives, remote configs
  - Identifiers that leave the process, when another system stores and
    compares them. Example: the finding fingerprint (`report.Fingerprint`,
    `dmfp1`). Code scanning keeps it as the identity of an alert across
    uploads.

**The dividing line:** If you compare a hash with a value from the internet
or from any untrusted source, it MUST be a cryptographic hash. If a hash is
only local, as a cache key or a fingerprint, and you never compare it with an
external value, it MUST be XXH3-128. An identifier that is stored in the
database of another system is not an internal fingerprint. It goes into a
report, and the other system compares it there. Thus it is SHA-256.

**Canonical string form:** Every digest that a person reads, writes or copies
uses the form `alg:value`. This is `sha256:<64 lowercase hex>` or
`xxh3:<32 lowercase hex>`. `xxh3` is the name for XXH3-128. There are no
aliases. Config pins, generated manifests, `expectChainHash`,
`getRemoteConfigs()` hashes and error messages use this form. The loader
validates them at load time (`digest.ParseSHA256`/`ParseXXH3`). Ingestion of
external feeds (`ParseSHA256Loose`) can accept any case or a bare hex value.
It then normalizes the value to the canonical form.

**Bare hex for identity:** Hash inputs and cache/store addresses use
`Digest.Hex()`. They never use the canonical string. An identity must not
depend on how someone spelled a pin. Also, a Windows path component cannot
contain a colon.

**Forbidden:**

- Use of XXH3 to verify external content in any way
- Use of SHA-256 for internal cache keys (it is correct but slow, and it
  wastes cycles)
- A `hashType`-style side field that names the algorithm. The digest string
  itself contains the algorithm, and downloads verify SHA-256 only.

## Environment Variable Usage Policy

**All access to environment variables MUST go through the `internal/env` package. Direct use of `os.Getenv()` is restricted.**

- **Forbidden**: `os.Getenv("DATAMITSU_*")`, or access to any datamitsu-specific env var, outside the `internal/env` package
- **Use instead**: Add a helper function in `internal/env/env.go`. Add the related `envVar` definition in `internal/env/e.go`.
- **Exception**: The `internal/env` package itself can use `os.Getenv()` internally. This package is the correct abstraction layer.

**Acceptable `os.Getenv()` use outside `internal/env`:**

- **Standard environment variables**, such as `PATH`, `HOME` and `TMPDIR`, when you build the environment of a child process
- **Third-party service tokens**, such as `GITHUB_TOKEN` and `NPM_TOKEN`, in their own client packages
- **Universal standards**, such as `CI`, `NO_COLOR` and `TERM`. For consistency, it is better to wrap them in `internal/env`.
- **CI vendors' variables** (`GITHUB_*`, `CI_*`, `TF_BUILD`, …), in `internal/cienv` only. `Detect(getenv)` is the only place that recognizes a CI (`facts().ci`, `report.Run.CI`, the annotation mode). `Variables()` lists every name that it reads. The blackbox harness strips the names in that list. Thus, if code in another place reads a name, that name can let a CI job change a golden.

**Rationale:** Central handling of environment variables gives:

- Type-safe access with correct defaults
- Self-documentation through `envVar.Description`
- Easier testing (you can mock the entire env package)
- A single source of truth for all datamitsu configuration

**When you add new datamitsu config:**

1. Add the `envVar` definition in `internal/env/e.go`.
2. Add the getter function in `internal/env/env.go`.
3. Add tests in `internal/env/env_test.go`.
4. Use the getter in all other places.
5. Decide if the variable belongs in the source-mode staleness fingerprint. `env.Environ()` returns **every** `DATAMITSU_*` variable, and the staleness key of the farm hashes it. Thus, by default, a new variable invalidates baked farms. This is correct for any variable that changes what datamitsu produces. Some variables only record _which_ farm a shell activated. You must add such a variable to `environExcluded` in `internal/env/environ.go`. If you do not, every command in an activated shell reports the manifest as stale and re-bakes. `internal/env/environ.go` holds **three** lists. `observationExcluded` (`DATAMITSU_TRACE`, `DATAMITSU_TRACE_DIR`, `DATAMITSU_CONFIG_CACHE`) drops a variable from every fingerprint. `executionOnly` (`DATAMITSU_FAIL_FAST`, `DATAMITSU_FAIL_ON`, `DATAMITSU_REPORT`, `DATAMITSU_ALLOW_PARTIAL`, `DATAMITSU_EVENTS`, `DATAMITSU_ANNOTATIONS`, `DATAMITSU_OUTPUT`) names the variables that change what one `fix`/`lint`/`check` run prints or how far the run goes. These variables never change what a farm contains. `environExcluded` contains the observation-only variables, the execution-only variables and the activation markers. It gates only the source-mode staleness key. An execution-only variable is **not** observation-only. Config JS can read it, so it stays in `env.EnvironAll()` and in `facts().env`. `env.EnvironAll()` is the whole-environment fingerprint that the config-evaluation cache key hashes. It excludes only `observationExcluded`. `facts().env` is the environment that config JS reads. The same list (`env.ObservationOnly`) filters it. These two must stay aligned. Anything that config JS can branch on must be able to move that key. Thus, if you drop a variable from the fingerprint, you must also hide it from config JS. If you do not, it becomes a config input that no cache key can distinguish. Only a variable that changes what datamitsu _reports about itself_, and never what it produces, belongs in `observationExcluded`.

**Examples:**

```go
// ❌ BAD: Direct access to datamitsu env var
if os.Getenv("DATAMITSU_NO_SPONSOR") != "" {
    return
}

// ✅ GOOD: Use env package helper
if env.NoSponsor() {
    return
}

// ✅ ACCEPTABLE: Standard env var in child process setup
envVars["PATH"] = binDir + string(os.PathListSeparator) + os.Getenv("PATH")

// ✅ ACCEPTABLE: Third-party token in API client
token := os.Getenv("GITHUB_TOKEN")
```

## JS↔Go Shared Constants Policy

**Sometimes both Go code and the JS config layer (`internal/config/config.js` or user `datamitsu.config.{js,mjs,ts}`) must read a constant or a default value. In that case, Go is the single source of truth. Do NOT duplicate the value in JS.**

- Define the value in a small, dedicated Go package (for example, `internal/pnpmdefaults`).
- Inject the value into the goja VM as a global. Use a per-domain `initX()` method on `Engine` (see `internal/engine/pnpm.go::initPNPMWorkspaceDefaults`). Call this method from `engine.New()`.
- When the JS side only reads the value, prefer plain-object globals (`vm.Set("name", value)`) to function-call globals. Keep function globals for items that really must evaluate on demand (for example, `facts()`).
- Add a TypeScript ambient declaration in `config/config.d.ts`. This gives user configs IDE autocomplete for the injected global.
- Do NOT write a JS↔Go agreement test. With a single source, there are no copies to keep in sync. Direct unit tests on the Go package and an end-to-end test that exercises the injection are sufficient.

**Rationale:** Before, the pnpm workspace defaults were in both Go (the runtime manager, now `pnpm.go`) and JS (`main.ts`). A brittle agreement test kept them aligned. Each change needed edits in 6+ places (Go, JS, compiled `config.js`, 4 docs pages). Now Go is the only source, and this removed that work. For the migration, see `docs/plans/2026-05-22-single-source-pnpm-security.md`.

## Runtime Config Policy

**`internal/runtimeconfig` is the single source of truth for the effective runtime configuration of datamitsu.** This configuration includes env-resolved execution limits, the install timeout, the minimum release age, and the runtime policy surface. The typed `runtimeconfig.Effective` struct is the public contract.

- **Typed struct, not `map[string]any`.** `Effective` has explicit `json`-tagged fields. This gives compile-time guarantees. It also prevents accidental breakage of key names. There is intentionally **no `ToMap()`**. The struct is the API. Map conversion (for the JS VM) is internal to the engine layer, through `json.Marshal`/`json.Unmarshal`.
- **Three-layer API:** `Compute()` is pure. It reads `env` getters and uses no global state. Tests use it directly. `Init()` is an idempotent lifecycle step. It caches the result of `Compute()` under `sync.RWMutex`. Repeated calls are no-ops, not errors. `Get()` returns a copy of the cached value. It returns an error if `Init()` was not called.
- **`Init()` is wired into `cobra.OnInitialize` in `cmd/root.go`.** It runs once after flag parsing and before any command handler. Because it is idempotent, it is safe when tests run Cobra commands repeatedly. It is also safe for embedded/daemon/watch workflows.
- **Effective values, not compile-time constants.** The CLI shows the values that the program uses _right now_, including env overrides. Compile-time defaults (`MinimumReleaseAgeMinutes = 10080`, `InstallTimeoutSeconds = 600`) are the canonical fallbacks. The `env` getters return them when a var is unset or invalid.
- **Dependency direction is one-way: `runtimeconfig` → `env`.** The `env` package uses literal fallback values. It must NOT import `runtimeconfig` (no cycle).
- **Use effective values from `runtimeconfig.Get()`, not directly from `env`.** This keeps a single source of truth. For example, `resolveMinAge()` reads `eff.MinimumReleaseAgeMinutes`, not `env.MinimumReleaseAgeMinutes()`.

**Checklist to add a new runtime default:**

1. Add the compile-time constant to `internal/runtimeconfig/runtimeconfig.go` (if the default has a canonical value).
2. Add the `envVar` definition in `internal/env/e.go`. Add the getter in `internal/env/env.go`. Follow the Environment Variable Usage Policy.
3. Add a typed field with a `json` tag to `runtimeconfig.Effective`. Wire the field in `Compute()`.
4. Add tests: `internal/env/env_test.go` (getter) and `internal/runtimeconfig/runtimeconfig_test.go` (`Compute()` default + env override). **Do NOT add key-count guards.** Test "required keys present" and "stable JSON serialization", not the total field count. Then a new default never breaks count assertions.
5. The new field appears automatically in `datamitsu config runtime`. No extra wiring is necessary.

## Runtime Config vs Config Inputs Policy

**The full `runtimeconfig.Effective` snapshot is CLI-only. The JS config VM gets only a minimal, allowlisted subset through `datamitsuConfigInputs`.** These are two different surfaces. Do not treat them as the same.

- **`runtimeconfig.Effective`** — the full effective snapshot. `datamitsu config runtime` exposes it for introspection/debug (`json.MarshalIndent` of the struct). You must **NOT** inject it wholesale into the config JS VM.
- **`datamitsuConfigInputs`** — a tiny, frozen JS global. It holds only the fields that config JS has explicit permission to branch on. The engine builds it internally in `internal/engine/configinputs.go` (`initConfigInputs()`). This code extracts the allowlisted fields into the `configInputs` struct and round-trips them through JSON. Then it injects them with sorted keys and applies `Object.freeze()` to the result. **Current allowlist: `minimumReleaseAgeMinutes` only.**
- **Why minimal, not the full object:** If the full snapshot is available, you cannot enforce the policy "don't branch on this". A minimal allowlist enforces the boundary _structurally_. Exposure of every runtime parameter would create hidden config inputs. These inputs would silently affect fingerprinting/cache/explain/provenance once those exist.
- **A new config input is a heavyweight change.** Each field in `datamitsuConfigInputs` IS a config evaluation input. When you add one, you must update these items: the cache key (`configcache.ConfigInputs` in `internal/configcache/key.go`), explain/debug metadata, future provenance metadata, the TS declarations in `config/config.d.ts` (and the embedded `internal/config/config.d.ts` copy), this policy, and the engine tests that pin the exposed key set. `Key()` hashes the cache-key struct by JSON-marshalling it. Thus it is enough to mirror the field, but the mirror is mandatory. `TestConfigInputsMatchEngine` fails until the mirror exists.
- **Caching contract (enforced):** Config JS evaluation IS cached on disk. `internal/configcache` stores it at `{cache}/config-eval/{projects|configs}/{identity}/{key}.msgpack`. Anything that config JS can observe is a cache-key input: chain bytes, the whole environment, facts, cwd, git root, `.git/HEAD`, `ldflags.Version`, `datamitsuConfigInputs`. You must fold each such input into `configcache.Inputs`. A config can read the clock or `Math.random`, or call `console.*`. Such a config still evaluates, but the cache never stores it (`internal/engine/determinism.go`). The reason is that a cache hit runs no JS and cannot reproduce that behavior. Some loads bypass the cache entirely: loads that need the VM or the managed-config layer map (`requireVM`, `evaluateManagedConfigContent`), and the lock-file-relaxed `config lockfile` load. See `configCacheUsable` in `cmd/config_cache.go`.

## Introspectable by Design

**All runtime parameters MUST be available to programmatic queries through the CLI.** `datamitsu config runtime` prints the full `runtimeconfig.Effective` snapshot as JSON. Users and security engineers can use it to mechanically verify effective values and env overrides:

```bash
datamitsu config runtime | jq .minimumReleaseAgeMinutes
DATAMITSU_INSTALL_TIMEOUT=1200 datamitsu config runtime | jq .installTimeoutSeconds  # -> 1200
```

- Use **typed structs with `json` tags** for public runtime-config surfaces. Do not use `map[string]any`. Typed structs give compile-time checking and stable serialization, and they prevent accidental key drift.
- Each new runtime parameter must show automatically in `datamitsu config runtime`. A new `Effective` field does this with no additional work. Never make a runtime parameter a hidden value that only Go code can read.

## Minimum Release Age

- The minimum release age applies to every version selection. `pull-*` and the
  Go lock-file check (`checkGoModuleAge`) use the effective value
  (`runtimeconfig.Get()`). pnpm and uv use a window to resolve transitive
  dependencies. These windows use the constant
  `runtimeconfig.MinimumReleaseAgeMinutes`. The reason is that pnpm and uv write
  what they resolve into a lock file. A lock file must not depend on the
  environment that generated it.
- A uv install passes back the window that its lock recorded (`uvLockWindow`).
  It never passes the constant. `uv sync --locked` rejects a lock if it gets any
  other window. It also rejects a lock if it gets the same window in a different
  unit. A lock without `[options]` installs with no window.
- An inherited setting must not override a setting that datamitsu gives to a
  package manager. uv runs with `--no-config` (or with `--config-file` for the
  app's own `uv.toml`). uv also runs without `UV_CONFIG_FILE`/`UV_EXCLUDE_NEWER*`.
  pnpm runs without the `pnpm_config_*` variable of each key in the merged
  `pnpm-workspace.yaml` and of each key in the `minimum_release_age` family.
  Remove only those variables. pnpm 12 reads its registry only from
  `pnpm_config_registry`.
- Go reports commit times. Thus, the Go check finds a fresh pin, but it does not
  find a backdated commit. JVM apps and binary apps have no dependency tree to
  filter.

## App Dependencies

- `runtime list` is read-only inventory. Direct `runtime run` accepts exact
  configured names only and runs Node, pinned CPython for uv, Go or JVM; Bun and
  pnpm are not direct targets. Provision missing managed runtimes before the
  handoff, never retain provisioning locks while user code runs, and never let
  uv install dependencies from the requested script or project. Preserve the
  argument vector, cwd, streams and program exit outcome; Unix uses process
  replacement, while Windows closes the child Job Object after completion.
- `${APP_BIN:<alias>}` supports binary, uv, go, Node and Bun direct dependencies;
  Node/Bun launchers must preserve the selected runtime's arguments and
  environment while invoking the exact bound executable. Keep runtime bindings
  execution-only and enforce exact direct-edge resolution, with no PATH fallback.
  Launcher keys include the creator executable's content identity, not only its
  version: every dev-link build reports `dev`. Store that identity in the command
  record so dispatch does not hash the executable again.
- UV `dependencies` are exact additional package requirements. Their selected
  versions must be represented in the app lock and install identity; never
  resolve or install them outside the pinned lock-file flow.
- Parser-reported skipped inputs are non-gating but make the affected output
  incomplete and must not create cached passes for those inputs.

## Managed Config Placement

- An `ejectable` managed config stays in `.datamitsu/configs/<key>` until a
  project names one of its `tools` in `ejectConfigs`.
  `finalizeManagedConfigPlacement` (`cmd/config_loader_managed.go`) decides the
  placement after it processes the whole chain. It never decides the placement
  for each layer separately, because a base layer declares entries before a
  later layer ejects them. The same function also resolves
  `{managedConfig:<key>}` into a `{root}`/`{cwd}` path. Thus, no JS helper can
  know the placement.
- Internal renders are part of the evaluated config (`ManagedConfig.Render`).
  This field has `json:"-"`, but the config-eval cache stores it, because the
  cache encodes by field name. If you change `Render`, `Placement` or
  `ToolOperation.ManagedConfigRefs`, you must bump `configcache.FormatVersion`.
- Only one function writes to `.datamitsu/configs/`:
  `managedconfig.WriteInternalConfigs`. It runs during init. It also runs during
  reconcile, before the reconcile post-fix. It replaces files one at a time. It
  never replaces the directory. Every rebuild of `.datamitsu/` must copy
  `configs/` into the tree that the rebuild swaps in (`copyInternalConfigs`).
  The copy must occur under `lockDatamitsuDir`. This is necessary because `exec`
  has no renders to restore the directory from. `configs` is a reserved link
  name.
- Reconcile never deletes a repository copy of an ejectable entry (or its
  `otherFileNameList` file) if the copy holds anything that the configuration
  would not render again. A copy holds nothing new only if it is byte-equal to
  the pristine render, or if a re-render from the copy gives the pristine
  render. Reconcile checks the whole plan before its first write.
- In the runner and in the language server, the preflight
  (`managedconfig.CheckConfigFiles`) runs before the code uses any cache.
- An unknown name in `ManagedConfig.tools` is a load error.

## Agent Guides

- `config/src/prompts/` contains the two guides that the default config
  publishes in `sharedStorage`. `datamitsu-agent-guide.md`
  (`datamitsu-agent-prompt`) is for repositories that use a configuration.
  Wrappers ship this guide to every consumer. `datamitsu-config-author-guide.md`
  (`datamitsu-config-author-prompt`) is for repositories that write a
  configuration. By default, nothing writes this guide.
- Some changes alter what a configuration author writes or must do. Examples
  are a new field, a new validation error, a breaking change and a changed
  `devtools` workflow. Such a change updates the author guide in the same
  change. In the author guide, update each rule that is no longer true. Also add
  an entry under "Recent changes to review". The entry names the first release
  that has the change. Until a release has it, the entry uses
  `after v<latest tag>`. The entry also tells what a configuration should do.
  Remove entries that are older than the two latest minor releases.
  For the required config-release `version` change, the author guide records the
  first affected release after the latest tag. It also explains the migration:
  add a nonempty one-line label of up to 80 characters. The label must be
  different from `getMinVersion()`.
- Rules in both guides refer to `datamitsu llms` pages. They do not copy those
  pages.
- When you run `dm-cleanup-agents-md` on this file, review both Markdown guides in
  `config/src/prompts/`. Edit prose in place only where it needs clearer technical English
  guided by ASD-STE100. If a guide needs no such edit, leave it unchanged.
  Do not shorten a guide, summarize it, or move content out of it during cleanup. Keep every
  rule, condition, exception, explanation, example, command, link and release note. Keep the
  force of each instruction and all exact technical literals. The release-note retention rule
  applies to release maintenance, not to editorial cleanup.

## Reports

- `internal/report` is the one record of a `fix`/`lint`/`check` run
  (`report.Run`, schema `datamitsu.report/1`). Every `--report` format is a
  renderer over this record (`internal/report/render/<format>`, registered in
  `render.renderers`). A renderer reads nothing else. Thus
  `datamitsu report render` gives the run's own output offline. A new consumer
  of a run's results must read the model. It must never read
  `ExecutionResult`. `render.Open`/`Target.Write` is the one atomic writer.
- A report carries no argv and no environment. `Command` and every environment
  value stay out of the model. The report refers to an app by name, kind and
  configured version. No cache ever stores a report.
- `report.Mask` replaces secret-looking values in every string field of the
  built `Run`. These values are `report.SecretValues`: the host environment,
  app `env`/`runtimeEnv` and operation `env`. The mask uses reflection. Thus it
  masks a new field without a list of fields. Captured output gets into a
  report only as the `outputTail` of a failed invocation. It never gets in for
  a `security`-category tool. It also never gets in for a tool whose parser
  module the run never described. A tool that fails without findings gets one
  `synthetic` finding. This finding has a structured message and no output.
  `ui.SetEventMask` masks every JSON-L event in the same way, `op_id`
  included. Thus the events of a task still correlate. `setJSONLStderr`
  installs this mask with the values of the host environment. A run replaces
  it with its `report.Secrets`. When a log line goes to the stream, the line
  withholds its `output`, `args` and `outputArgs` fields
  (`logger.withheldFields`). The console keeps these fields. If a new debug
  field carries tool output or argv, give it one of these names.
- The fingerprint of a finding (`report.Fingerprint`) is SHA-256 over
  `dmfp1 NUL tool NUL code NUL relPath NUL lineHash NUL ordinal`. The message
  of the finding is not an input. The runner computes the fingerprint in the
  gate hook, before the threshold decides (`report.Annotator`). At that time,
  it also computes the columns in every unit (`internal/textpos`). The report
  settles ordinals across the processes of a tool. If you change the input,
  every code-scanning alert becomes "fixed" and "new". `fingerprint_test.go`
  pins golden vectors.
- Reports are written atomically after the last operation, whatever its
  outcome. If a report was not written, the run exits `exitcode.Export` (5)
  only when nothing else failed (1 > 4 > 5).
- Completeness is per tool. It comes from scope, execution and extraction
  (`internal/report/completeness.go`). A tool is never complete if no parser
  read its output (the declared parser or the embedded fallback). A tool is
  also never complete if one of its processes exited non-zero and the parser
  that recognized its output found nothing in it (`failed-without-findings`).
- For a run narrowed at plan time, `render.Listing` selects reports whose
  renderer lists findings (does not implement `render.NoFindings`) and whose
  `OmitsIncompleteTools` returns false. If any selected report meets both
  conditions, the run exits 2 unless `--allow-partial` is set. SARIF omits
  incomplete tools, so it does not require `--allow-partial`.
- Fail-fast uses a separate check. If `render.ListsFindings` is true for any
  requested report, including SARIF, the run turns fail-fast off. An explicit
  `--fail-fast=true` or `DATAMITSU_FAIL_FAST=true` then causes exit 2.
  A `NoFindings` format (`history`, `patch`) triggers neither check.
- `report.LoadBaseline` loads a baseline (`report.Baseline`,
  `datamitsu.baseline/1`) in `cmd` before anything runs. The gate hook matches
  the baseline after `report.Annotator` and before `tooling.ThresholdGate`.
  When `Diagnostic.Baselined` is set, the threshold does not report the
  finding and does not gate it. `report.BaselineMatcher` matches by count, not
  by the per-process fingerprint of the hook. For a rule on a line, per
  operation, it matches at most as many distinct findings as the baseline
  holds ordinals for. It never affects an exit code. `internal/report/diff`
  compares two own reports by fingerprint, per tool. A finding that
  disappears is `fixed` only where the tool of the second run is complete over
  the whole repository.
- The changes of a fix operation (R13) come from `internal/gitutil` snapshots
  (`git --no-optional-locks status --porcelain=v2 -z`, XXH3 of every dirty
  file). `runner.stepCallback` takes these snapshots. It takes one before the
  first step and one after every step that `Executor.SetStepCallback`
  reports. A step is one parallel group. The file sets of the tasks in a step
  are disjoint. The callback uses `context.WithoutCancel`. Thus it also
  observes a cancelled step. `OperationRecord.Step/Changed` feed the report.
  The report attributes a change to the invocation of the step whose files
  hold the change (`Invocation.Changes`), or to the operation. If a snapshot
  fails, the result is `changesObserved: false` with a reason. Never write an
  empty list for "unobserved". Patches exist only when `--report patch` sets
  `Executor.SetCapturePatches`. The stdout-formatter path makes the diff while
  both versions exist (`textdiff.Unified`). The reason is that `textdiff.Edit`
  keeps only the new text.
- `history` is `render.Appending`. `Target` opens its file with `O_APPEND`.
  It writes the line of the run in one write. It never replaces the file. A
  line (`report.HistoryLine`, `datamitsu.history/1`) holds only counts and
  durations. It holds no finding, no path and none of the paths of a
  selection.
- With `--log-format jsonl`, the runner emits one flat `diagnostic` event for
  each reported finding. With `--events diagnostics=all`, it emits one for
  every finding. The runner emits the event when the tool of the finding has
  finished in the operation. `OperationRecord.AddTask` returns the findings of
  a tool when the last planned task of that tool arrives. `Flush` returns the
  rest. Thus the fingerprint of an event is the fingerprint in the report.
  `uievent.Event` stays flat. New fields are `omitempty`. Use pointers where
  false or zero must be written. Set a new field only on the events that
  carry it. Every stream that `setJSONLStderr` opens (`--log-format jsonl`,
  `lsp`, a report on stdout) starts with `hello`. The sink writes this event
  (`helloFirst`) immediately before the first other event, or at exit. Thus
  the event can carry what the command settled after the stream opened
  (`streamAnnotations`). Each such stream also absorbs `SIGPIPE`. Thus, when
  the reader is closed, a write fails and the run is not killed. If the sink
  could not write a stream, the run fails with exit 1 and the error on stdout
  (`JSONLSink.Failed`, `ui.EventStreamFailed`).
- One rule, `report.ShownMask`, controls what a person sees. The rule applies
  per process (`report.ShownOf`; the `visibleMask` of the terminal is this
  function). The report records the result as `Finding.Shown` before
  duplicates across processes collapse. The annotations, Markdown, agent
  output and every later "what is shown" output read it through
  `report.Visible`. They never use a filter of their own.
- GitHub annotations (`internal/report/render/github`,
  `runner/annotations.go`) are printed once, after the last operation, from
  the built `report.Run`. `openCommandRegion` opens one
  `::stop-commands::<token>` region before the first results block. The token
  comes from `crypto/rand`, one token per process. The region is closed
  immediately before the annotations. During a run, all tool text printed on
  stdout goes through `printFramed`. This includes raw output, a parsed
  message, a command line and a tail. The function puts every line behind the
  border of the frame. A carriage return also ends a line. This is necessary
  because a line of tool text at the left margin can be a workflow command or
  a problem-matcher match. `render/github/testdata/matchers` holds the
  matchers of the setup actions at a recorded upstream commit. Their test
  states which of these matchers still match framed output. The step summary
  is the `Write` of the `markdown` renderer, with a budget. The budget is
  1 MiB minus what the file already holds. The summary is appended
  best-effort before the annotations, so their notice can name it.
- Azure Pipelines (`render/azure`, logging commands) and TeamCity
  (`render/teamcity`, service messages) are annotation modes beside GitHub.
  For `auto`, `runner.nativeMode` maps a CI vendor to its mode. Both modes
  reuse `github.Candidates`. Azure also reuses `github.Order` and a
  ten-per-type budget. Both CIs read a command anywhere in a line, on stdout
  and on stderr. Thus, under either vendor or in either mode, every line that
  the runner prints with tool output or a repository path goes through
  `runner.toolText`. This function breaks `##vso[` or `##teamcity[` with a
  space. This applies to frames, frame context, stopped and unrun lines, the
  target line, progress labels, agent records and tails, `--explain` plans,
  the console log (`logger.SetConsoleFilter`), the annotations of another CI
  (`foreignCommandsBroken`), and every JSON-L event through the event mask.
  New output of that kind must also go through it. Before any run, `cmd`
  installs the filter of the vendor on the console log, on the event mask of
  the stream and on the final error line (`runner.CINeutralizer`). This is
  necessary because a warning can name a path. A document on stdout cannot
  take a space. Instead, `render.Target.Guard` (`runner.CommandGuard`,
  `render.GuardCommands`) spells the bracket as `\u005b` in JSON and as
  `&#91;` in XML. Both decode to the same text. Also,
  `openCommandRegion`/`closeCommandRegion` wrap the TeamCity results block in
  `disableServiceMessages` … `enableServiceMessages`.
- The interchange formats share `internal/report/render/common`. A format
  that lists one operation writes lint. For a fix-only run, it writes fix
  (`common.ListedOperation`). Columns come only from the precomputed spans of
  the model (`common.RegionOf`), never from the checkout. Thus `report render`
  reproduces the file of a run. When a format adds something to
  `render.Renderer`, it uses an optional interface in `render/extensions.go`:
  `DirRenderer` (a path ending in `/`), `Capped` (checked at plan time by
  `refuseCrowdedReports` and in `report render`), `Omitter`, `Companioned`,
  `OptionChecker`, `Declining` (writes nothing, `render.DeclinedError`,
  recorded as `omitted`). The runner, `render.Describe` (export details) and
  `render.Notes` (one `WARN` line per incomplete tool) find the interface
  there. SARIF leaves out an incomplete tool. The reason is that code scanning
  closes the alerts of a tool that it no longer holds. It does this even for a
  tool whose run says that it did not succeed. Thus never write a partial run
  of a tool. SARIF also declines a run if the file would hold no tool of that
  run. The reason is that code scanning refuses a file without a run.
  `docs/plans/2026-09-26-unified-results.md` §6 records what was measured on
  GitHub. Every other new format lists everything. If its shape has no field
  for completeness, the format is `Companioned`. Then `Target.Write` writes
  `<path>.completeness.json` beside it, atomically.
- `--output agent` (`runner/agent.go`) prints each operation from the record
  of that operation in the report (`OperationRecord.Operation`, masked). It
  prints through `report.Visible`. For this output, `ui.SetMuted` turns off
  every human rendering. A new piece of human output must check `ui.Muted()`.
  `ui.Quiet()` means only "stderr is a JSON-L stream". Agent output is not a
  JSON-L stream.

## Release Providers

- `devtools pull-releases` reads `binaryApps.json`. It uses no schema version
  and no legacy fallback. Each app refers to `sources` by alias. Each app also
  names a `repository` and a `tag`. Provider DTOs are in
  `internal/releaseasset`. Adapters are in `internal/releaseprovider`,
  outside the detector.
- Integrity resolution occurs only for selected candidates. A checksum file
  must have its own SHA-256 pin before download. GitLab package metadata must
  belong to the configured project. A missing hash is fatal.
- The source `downloadAuth` value is `auto` (default), `required`, or `none`.
  `tokenEnv` authorizes discovery independently. Resolve URL/auth for each
  asset, not for each source. Native downloads use factual visibility. GitLab
  packages have independent access levels. An unknown same-origin endpoint
  requires an explicit policy. External origins never inherit source
  credentials. Checksum downloads must use resolved asset auth. They must
  never use metadata authentication. Cache only successful repository metadata
  that has known visibility. For every provider, generation fingerprints must
  invalidate entries made before this policy.
- `BinaryOsArchInfo.Auth` stores credential references. It never stores
  values. Install and verification use the same origin-scoped transport. Both
  drop auth on cross-origin redirects. Auth is only for transport. It is not
  part of install identity.
- If you change binary config fields, check the config-cache and source-farm
  format versions. Both persist the typed binary definitions.

## Product Stage

- The project is in `alpha`.
- Breaking changes are acceptable when they improve correctness or safety, or when they make the architecture simpler.
- Do not block high-priority fixes because of backward compatibility concerns, unless someone explicitly requests it.

**Breaking change: Cache/Store path separation** — `GetCachePath()` now returns `{base}/cache`. `GetStorePath()` now returns `{base}/store`. Before this change, both pointed to `{base}`. Users who upgrade must do one of these two things: move the existing directories into the new structure, or run `datamitsu store clear && datamitsu init` to download again.

**Breaking change: App names are validated** — A key in `apps` must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`. It must not end with a dot. It must not be a Windows reserved device name. It must not differ only by case from another name in the same config. The names become file names in the store and in the source-mode farm.

**Breaking change: usage errors exit 2** — These are the usage errors: an unknown flag; a flag or `DATAMITSU_*` value that a command does not accept; a missing required flag; flags that cannot be combined; a wrong number of positional arguments; and a combination that is refused before anything runs (`--require-coverage` with `--tools`). Before, these errors exited 1, the same as a failed tool. Now they exit 2 (`exitcode.Usage`, `internal/exitcode`). The messages do not change. If a script tested `== 1` for these errors, it must now test `== 2`. `llms` keeps its own exit codes 2 and 3. An unknown command (`datamitsu bogus`) still exits 1.

**Breaking change: `--fail-on-skip` exits 4** — A run skips a tool when the tool has no binary for the host. Before, such a skip made `--fail-on-skip` exit 1, the same as a failed tool. Now it exits 4 (`exitcode.Coverage`). This is the same code as `--require-coverage`: both codes tell that the run did not look at everything. A tool failure still has priority (exit 1). When `--fail-on-skip` and `--require-coverage` both fail, the run prints both messages and exits 4 only one time.

**Breaking change: output no declared parser recognized is parsed by the
fallback** — When no declared parser recognizes an output of
`fix`/`lint`/`check`, that output goes to the sniffer of the embedded fallback.
A tool without an `outputParser` that prints a standard format now has
findings. These findings block the cached passes of the tool (`cacheSemantics`
`d8v1`, verdict identity `dmv4`). A finding at or above `failOn` fails a run
that the tool itself passed. A declared parser that recognizes nothing is
`parse-failed`, not clean. Declare a format key
(`datamitsu devtools parsers sniff` names it), or keep the tool's own parser.

**Breaking change: the parser module name `embedded` is reserved** — The core
embeds a fallback parser module and serves it under that name. Thus the
configuration load now fails for a `parsers` entry named `embedded`, or for an
`outputParser.module` that names it (`config.ReservedParserModule`, checked by
`ValidateParsers` and `ValidateTools`). Rename such an entry and the tools that
reference it.

**Breaking change: dangling managed config tools fail the load** — Before, when `ManagedConfig.tools` named a tool that is not configured, the result was a warning. Now it is a config error, because the association decides what `ejectConfigs` moves. If a config deletes a tool but keeps its managed config, the config fails to load. Instead, declare the tool with `skip: true`. An `ejectConfigs` entry that names a tool that is not configured is the opposite case. A project layer pins a shared configuration, so an unknown name there is wrapper version drift. Thus it only gives a warning (`ValidateEject` returns the warning, and `finalizeManagedConfigPlacement` gives it to `obs.warn` so that the config-evaluation cache replays it). A configured name that owns no ejectable entry is still an error.

**Breaking change: hash pins are canonical `alg:value` digests; `hashType` is gone** — Each hash field that a person writes (`binaries.<os>.<arch>.<libc>.hash`, `jvm.jarHash`, `archives[].hash`, `parsers.<n>.hash`, `oci.digest`, `expectChainHash`) is now `"sha256:<64 lowercase hex>"` or `"xxh3:<32 lowercase hex>"`. These fields are validated at load. A bare hex pin fails with an error that teaches the correct format. The `hashType` field and the `BinHashType` machinery are removed. The algorithm is now part of the digest string. Downloads verify only SHA-256. `internal/digest` replaces `internal/hashutil`. One package owns every hash: depguard denies `zeebo/xxh3` and `crypto/sha256` outside it. The ingestion of external feeds and of hand-written `binaryApps.json` pin maps still accepts loose input and normalizes it on load. Existing store layouts and every cache identity keep their bare-hex addresses, so nothing downloads again. The config-eval cache and toolstate go cold one time (`d9v1`, format 8). Regenerate the generated manifests with the updated devtools commands.

**Breaking change: pnpm is its own runtime** — pnpm 12 ships no JavaScript implementation. Thus pnpm became a runtime of kind `pnpm` (`managed.binaries` per platform from the pnpm/pnpm GitHub release archives, `pnpm.pnpmVersion`). The `node` and `bun` sub-configs replaced `pnpmVersion` + `pnpmHash` with `pnpmRuntime`, which is the name of that runtime. A config that defines its own Node or Bun runtime in the old way fails validation. Regenerate it with `datamitsu devtools pull-runtimes`. This command now also writes the `pnpm` entry. The identity of the pnpm runtime folds into the app hash of Node and Bun apps. It does not fold into the Node or Bun runtime hash. Thus a pnpm bump reinstalls apps, but it does not download Node or Bun again. `CollectRequiredRuntimes`, the Dockerfile app slices and the verify fingerprint follow the `pnpmRuntime` reference (`MapOfRuntimes.PNPMRuntimeName`). The native pnpm writes its `--reporter=ndjson` stream to stderr. It reports failures as plain text, not as ndjson error events. Thus `pnpmReporter` keeps non-JSON lines for the error message.

**Breaking change: every execution cache is cold once** — The invalidation key has a cache-semantics component (`cacheSemantics` in `internal/cache/cache.go`). Every local build reports the version `dev`. Thus this component is bumped each time the rule for recording a pass changes. Each bump makes every per-file entry and verdict recorded under the previous rule miss one time. `c2v1`: Before the run, the executor hashes the bytes of the file. A per-file lint pass is recorded against these bytes (`cache.Seen`, through the content memo). The pass is recorded only when the file still holds these bytes after the run. It replaces an entry for other content; it does not join that entry. `c1v1`: A lint pass means "nothing to report". For a tool with an `outputParser`, a pass is recorded only for a file that no finding names, at any level, in a process whose output was parsed (`passesOf`, `verdictEligible` in `internal/tooling/passes.go`). Thus, when a tool exits 0 on files that have its findings, these files are no longer cached. A unit verdict also names the SHA-256 of the parser module and the parser key (`dmv2`). Every executor that shares a cache must get the declared modules through `SetParserModules`. `d3v1`: A pass comes from a tool run under the environment of `internal/toolenv`'s (no output-format switches, `NO_COLOR=1`). The parser read the output of that run without ANSI sequences. A pass recorded before this change could stand for findings that were printed in a format the parser read as clean. `d20v1`: A fix pass follows the same finding rule as a lint pass, because the `failOn` gate judges what a fixer leaves behind. A fix pass recorded over a finding below one threshold would hide that finding from a stricter threshold, and `failOn` is in no cache key.

**Breaking change: a finding at or above `failOn` fails a tool that exits 0** — Each `fix` and `lint` operation has a threshold, `failOn` (`config.Severity`, default `error`). The runner connects `tooling.ThresholdGate` through `Executor.SetGate`. After `parseFileDiagnostics`, it marks each finding `Reported` (at or above the effective threshold of the operation, `config.EffectiveFailOn` of `failOn` and `--fail-on`/`DATAMITSU_FAIL_ON`) and `Gates` (reported, and the module that parsed it declares the severity contract — descriptor schema 2, `Manager.SeverityContract`). A process that exited 0 with a gating finding fails (`ThresholdError`, `ProcessResult.ThresholdFailed`, `FailureReasonThreshold`). Under fail-fast, it stops a per-file loop. It fails only the files that its gating findings name. Thus, with the default, a tool that exits 0 on a finding that its parser reads as an error now fails the run. Examples are semgrep without `--error` and trivy without `--exit-code`. A non-zero exit fails at any threshold. Nothing turns a failure into a pass. A module from before the contract gates nothing. If such a module parsed an operation whose threshold is not the default, the run warns one time: `failOn ignored for <tools>: parser module predates the severity contract`.

**Breaking change: tools run by `fix|lint|check` no longer see `GITHUB_ACTIONS`, agent markers or `FORCE_COLOR`, and always get `NO_COLOR=1`; use `inheritEnv`** — `buildCommand` uses `toolenv.Apply` to build each tool environment. The environment contains: the process environment without the names and prefixes in `internal/toolenv/list.go` (`GITHUB_ACTIONS`, the AI agent markers, `FORCE_COLOR`, `CLICOLOR_FORCE`); the `inheritEnv` pairs of the operation; the `env` of the app and of the operation; then `NO_COLOR=1`, which `env` and `inheritEnv` cannot name. `CI` and every other CI variable stay. This change does not touch `exec`. The list is the only copy. It generates `website/docs/reference/tool-environment.md` (`task gen:toolenv-doc`, checked by `TestDocMatchesTheCommittedPage`). The blackbox harness also strips it. `agent_detection_test.go` pins it against the agent detection of oxlint at a recorded upstream commit. Each name that oxlint reads is either stripped or kept with a reason. The `inheritEnv` values that a task resolved are part of its verdict identity (`dmv3`) and of its per-file cache name (`<tool>+env:<xxh3>`). Parsers read the output of a tool with ANSI sequences stripped (`StripCSI`). The frame keeps these sequences.

## Project Overview

datamitsu is a configuration management and binary distribution tool. It is written in Go. It downloads, verifies, and manages binaries for linting and development tools (such as lefthook, golangci-lint, hadolint, shellcheck, etc.) on multiple platforms. The tool uses JavaScript configuration files to define binary sources and configurations. The goja JavaScript runtime powers these files.

## Build Constraints

- **`go install` does NOT work** for this project. The build needs a JS compilation step first. `task build:lib` does this step (`pnpm build` runs it, and `postinstall` runs it on every `pnpm install`). It writes the two git-ignored artifacts that Go embeds: `internal/config/config.js` and `internal/inspector/inspector.html`. After the JS artifacts are generated, always use `go build` or `pnpm build`.

## Build and Development Commands

### Building

```bash
# Build the project
go build

# Or use pnpm (which delegates to go build)
pnpm build
```

### Running

```bash
# Execute the binary directly
./datamitsu

# Execute a managed binary
./datamitsu exec <appName> [args...]
```

### Testing

Tests use standard Go testing with stdlib `testing` only (no testify). Tests are table-driven and use `t.TempDir`/`t.Setenv`.

```bash
go test ./...                 # all unit + offline blackbox tests
go test ./test/cli/ -count=2  # offline CLI golden suite (must be byte-stable)
pnpm test:coverage:all        # merged unit + blackbox coverage -> coverage.out
```

**CLI blackbox suite** (`test/cli`, harness in `internal/clitest`): this suite runs
the compiled binary in subprocesses inside isolated temp git repos. It
golden-tests stdout/stderr/exit codes. This freezes the CLI contract before a
core rewrite. Conventions: characterization/golden tests (lock existing
behavior, not TDD); a hermetic offline env
(`DATAMITSU_OFFLINE=1`/`DATAMITSU_NO_OCI=1`/`NO_COLOR=1`, isolated cache); and
normalized goldens, regenerated with `-update`. `TestContractCompletenessGate`
requires every leaf command to have ≥1 blackbox test. See
[test/cli/README.md](test/cli/README.md) and [CONTRIBUTING.md](CONTRIBUTING.md#testing).

**Real-shell tier** (`test/shell`): this tier drives real `bash`, `zsh` and `fish`
against a two-branch fixture repo with a loopback `httptest` release host. It
proves the source-mode properties that no Go-level tier can prove: pinned
versions win over a system binary of the same name, a branch switch takes
effect on the same command line, and activation downloads nothing. It also
covers the machine-level (`--config`) properties. A rootless farm activates
outside any repository. A project farm ahead of it on `PATH` wins. A shell
activated against a machine-level config can `cd` into a never-activated
repository. That shell never evaluates the config of that repository. The tier
is not build-tagged: it runs under `go test ./...`. When a shell is missing, it
`t.Skip`s cleanly and names the property that it did not verify. It shares
`clitest.CoverDir()` with `test/cli`. Thus the coverage destination is
deliberately not overridable. To run it, use `go test ./test/shell/`.

**Gated OCI e2e tier** (`test/e2e`): this tier runs real seed/install/exec/init/check/fix/lint
against the digest-pinned config. Two gates control it: `//go:build e2e_oci` + `DATAMITSU_TEST_OCI=1`.
It never runs in default CI. To run it, use `DATAMITSU_TEST_OCI=1 go test -tags e2e_oci ./test/e2e/...`.

## Architecture

For detailed architecture documentation, see [`docs/architecture.md`](docs/architecture.md).

## Documentation Policy

For general documentation requirements, README scope, and quality standards, see [.datamitsu/agents-docs-website.md](.datamitsu/agents-docs-website.md).

**Datamitsu-specific documentation conventions:**

### Architecture Documentation

Internal architecture documentation is in `website/docs/guides/architecture/`:

- `index.md` — Overview with component interaction diagram
- `planner.md` — Task planning, priority chunking, overlap detection, CWD-subtree restriction
- `execution.md` — Two-layer execution model, fail-fast semantics, progress tracking
- `discovery.md` — File discovery, .gitignore-aware traversal, project auto-detection
- `caching.md` — Cache invalidation keys, per-file tracking, concurrency model

Architecture docs use conceptual explanations with Mermaid diagrams. They do not use Go code snippets. Examples use JavaScript (config), YAML (tool config), and bash (CLI usage). Configuration guidance uses BAD/GOOD comparison patterns.

### Wrapper Maintenance Documentation

`website/docs/how-to/maintain-wrapper.md` covers devtools workflows for wrapper maintainers. It covers the pull-github, pull-node, pull-uv and pull-runtimes commands, with practical examples. It also covers CI/CD automation and best practices.

## Config Inspector

An app can use `officialUrl` to tell a reader where to learn about it. The value is
an absolute http(s) URL. Validation checks only its shape, and nothing ever fetches
it. It takes no part in any install. If an app declares no URL, config resolution
derives one from what the app already declares: a forge release URL, a package
name, a module path or a Maven Central JAR. The derived value is reported as
`officialUrl` with `officialUrlDerived: true`. This lets a surface tell a
maintainer's choice apart from an address worked out from a download URL.
`binmanager.DeriveOfficialURL` does the derivation. It is a pure function of the
declaration. It uses no network and does no guessing. If it does not recognize a
shape, it yields nothing rather than a link that might be wrong. It runs once, in
the loader beside validation, before the config-eval cache is written. Thus a
cache hit and a fresh evaluation agree. To add a rule, add it to that function, to
the table in `config/config.d.ts`, to the configuration API reference, and to the
tests beside it (`internal/binmanager/officialurl_test.go`,
`internal/config/officialurl_test.go`).

A configuration names itself with the top-level `name` field. The field is a
scalar that chains like any other scalar. `config.ValidateName` validates it (one
line, 80 characters; a blank string is an error). The name is stored unset, not
defaulted. That way, naming a configuration is what moves the cache key. Read the
name through `Config.DisplayName`. That method falls back to `config.DefaultName`,
which is `datamitsu.config`. The name shows wherever a reader needs to know which
configuration they are looking at:
`config show` (the field itself, present when a layer set one), the execution plan
header and its JSON (`configuration`), and the inspector's snapshot caption. The
snapshot manifest carries the name after the default is applied. No surface types
a person's or package's name to describe a configuration. This applies to the
inspector, the website and documentation copy.

The final resolved config must have the top-level configuration `version`. The
field follows normal scalar layer inheritance. The embedded default supplies
`core`. A layer that discards the input config must supply its own value. The
value is a nonempty, one-line label of up to 80 characters, with no surrounding
whitespace. It can be a package release version or a static label such as `core`.
It has no semver requirement. `getMinVersion()` is still the separate semver
minimum core version. Never promise that config JS can import or read package
metadata.

Everywhere the display document is named, its name is the **inspector manifest**.
This applies to the `inspector-manifest` script element, to the
`datamitsu-inspector-manifest.json` that the Dataset button downloads, and to the
dataset that a showcase entry publishes. In a user-facing surface, never call it
just "the manifest". In this repository, that word already means several other
things.

## Showcase

The dataset is display data. It is parsed and rendered as text and numbers, and it
is never executed. Thus it is a plain URL, and the job records the SHA-256 that it
observed. A `consume` entry of kind `remote` is the opposite case. It keeps its
mandatory hash, and the pull-request check verifies that hash by downloading the
file.

## Homepage and hosted atlas

The homepage is a sequence. First come seven scattered files, one arrow, and the
single `datamitsu.config.js` that they become. That file then opens into the live
orbit of everything it holds. After it come the three statements of what changes,
the recordings, where things stand, and the footer. The tagline is "Your toolchain
deserves a home." It is the eyebrow above the H1 and the last line of the footer.
The configuration-tax metaphor is retired. It does not appear on the site, in the
docs, in the README or in a package description. Every heading must pass the
literal-translation test in the brand guidelines. Translate the heading word for
word. If the sense collapses, the heading leaned on an idiom, and you must rewrite
it. Sections differ in weight on purpose. No section carries reference material:
no config keys, layer diagrams, trust grids or runtime tables. Those live in the
docs. Nothing may capture or slow the scroll. The orbit is the only motion: no
fade-up-on-scroll, no staggered reveals, no hover lifts. Every number comes from
the captured manifest or is absent. `init` and `install` are never synonyms.
Nothing implies that Node is required. Read the page from top to bottom and count
the ecosystem-specific names. Before the recordings, a reader meets none, except in
the config's own filename and the install channel list. If the page reads as a
JavaScript tool, the answer is in its examples, never in a disclaimer.
`RuntimeFamilies` is that answer. It shows the runtime families that the reference
configuration manages, with their sizes and a few of the tools that each family
carries. All of this is read from the snapshot. The one editorial input is
`showcaseTools` in `src/data/landing.ts`. It is a list of names that a reader can
place without looking them up. The dataset still decides family membership and
whether a name is there at all. Among the eligible names, the configuration's own
tool definitions decide the order. The number of references to a tool shows how
the config is wired. It does not show whether a reader knows the name. Thus it
never selects a tool on its own. Shell apps are never examples. They resolve
through the host PATH, so naming one would claim an installation that does not
happen. That family shows its count instead. Every example on the page must be a
tool that a reader can name.
The seven files are static: seven rows on a light surface in light mode, one
vertical arrow, and the `datamitsu.config.js` card that the arrow points at. A
reader who comes from Go, Python, Rust or Typst must see their own repository in
those rows and in the rest of the page. The card is
not optional. Without it, the section has no conclusion. There is no collapse
animation. It did not reverse, and it left the space behind it empty. The filename
appears once on the page. Never repeat it as a second heading.
`UniverseEmbed` is that orbit. It is the inspector's `preset=minimal` frame,
full-bleed, behind `OrbitPoster`. The poster is an inline SVG built from the same
snapshot. It mirrors the sphere layout and camera of `inspector/src/scene.js`, so
the still image and the live frame show one orbit. An IntersectionObserver mounts
the frame only as it approaches the viewport. The page never waits for the frame.
Below the tablet breakpoint, or when hover is not available, the poster stays and
a control loads the frame. A drag inside the canvas must never fight a thumb that
scrolls the page. On an `error`, or after twelve seconds without `load`, the embed
falls back to the runtime distribution bar and its counts. Print nothing under the
frame. The configuration's name and the link to the full inspector live in the
embed's own footer, inside the frame. There, they cannot disagree with what the
frame shows.
The page draws its own header, but it runs inside `@theme/Layout/Provider`. Thus
its toggle is the site's color mode. The page shares the choice with the docs.
Docusaurus stamps `data-theme` before first paint. The page's tokens key off that
attribute, not `prefers-color-scheme`. The orbit frame loads with the resolved
theme. It follows a toggle through a message. It reloads only if it does not
acknowledge that message.
Install channels are native radio inputs with full-label
44px targets. They are not a compact dropdown. Each channel copies one line. That
line runs when you paste it into that channel's own shell. Homebrew taps as part of
the install. Scoop joins its two steps with `;`, because Windows PowerShell 5.1 has
neither `&&` nor a backslash continuation. Verify every string against the
installation guides. Homepage copy must not contain a fact about a particular
configuration: its name, its counts, its versions or its author. This applies
whether or not the fact is derived from the snapshot. The copy describes the
mechanism. The numbers live inside the embed. The embed reads them from the
dataset that it draws, so it cannot fall out of step with itself. Counts are
allowed outside the frame in one place only: its fallback. There, they must be
rendered from that same dataset. Never invent a timing. Every number that a
recording shows comes from that recording.
`task demo:capture` records all three casts in one Docker run. The run uses a fresh
`ovineko/ovineko` checkout with the datamitsu that the repository pins. The three
casts are a cold start against an empty `DATAMITSU_CACHE_DIR`, the same command
again on that store, and a narrowed `lint … --widen-to=target --explain` from a
workspace package. The last cast shows that a repository-scope tool is skipped.
The run records all three at the terminal size pinned in `scripts/capture-demo.ts`.
The script refuses to write anything at another size. That size is wide enough
that no line in any cast wraps. Do not trust a new recording: check it for wrapped
lines. Nothing is hand-edited or assembled from text.
That same run writes `website/src/data/recordings.json`. The file carries each
recording's command, working directory, poster frame, date, terminal size and the
recorded revision. The homepage reads its captions, posters and player size from
this file.
The player uses one theme class for both color modes (`src/css/terminal.css`). The
class is built from the same theme tokens as the page. The player is created with
`adaptivePalette: true`, because datamitsu writes its duration heatmap in xterm
256-color codes. With that option, every index above 15 is interpolated from the
sixteen colors that the class sets. Check every color that a recording uses
against `--term-color-background` for WCAG AA in both modes. The canvas samples
those properties once, at mount. Thus a color-mode change recreates the player
instead of recoloring it.
The hero uses the original full bee logo, including its lettering, at
`website/static/img/logo.png`. Its height is bound to the text block, not to a
number. The cell stretches to the hero row, and the image is taken out of flow.
Thus the image can never push that row taller than the copy. `--hero-logo-size` is
only a ceiling. If you rewrite the copy shorter, the logo cannot tower over it.
That custom property is the single control for the logo's size. It caps both the
hero column and the image's height. Thus no rule repeats the number, and no prose
here restates it. On narrow screens, the logo is stacked under the copy. There, the
wrapper takes the same property as an explicit height, set lower for that layout,
because a percentage height has nothing to resolve against there. Keep that asset
unchanged.
The amber half of the H1 is one unbreakable phrase (`display: inline-block;
white-space: nowrap`). It moves to the second line as a whole. It never leaves one
of its words stranded. When the phrase cannot fit a phone's width, the H1 size
comes down. The phrase never wraps. Use the square `icon.png` in navigation and
favicons. Do not use it in place of the full hero logo. Keep hero copy first in DOM
order, and align it with the left edge of the page. Keep the logo on the right. On
narrow screens, stack the logo immediately after the copy.
`TerminalDemo` orders its tabs cold start · cached · scope plan. It opens on the
cold start. The section heading stays general. Each tab carries its own caption.
The narrowing explanation and its link go on the scope plan. Recordings play only
when the reader explicitly selects Play. This also applies after a tab change.
Each recording opens on its own poster frame. That frame is the completed final
screen: the run summary, which names no ecosystem. The poster frame is half a
second past the last event. Seeking to the timestamp of that event stops just
short of applying it. The frame before it shows whatever project types the
recorded repository happens to have. The homepage names no configuration at all.
The configuration's own name, its package and its version stay inside the embed,
the atlas and the guides.

`website/src/data/reference-config.json` is a frozen export of the pinned published
wrapper. It contains the manifest, the capture date, and the installed package's
name and version. Each value is read from data, not written down. To refresh it
deliberately, build the Go binary. Then run
`node website/scripts/capture-atlas.ts` from the repository root. At the same time,
update the adjacent plain-Markdown facts in the four consuming guides. Normal
website builds never refresh the snapshot or its date. The Docusaurus
`config-atlas` plugin combines the snapshot with the committed inspector template.
The result is `website/static/atlas.html` (ignored). JSON escaping must prevent
script termination.
`ConfigEmbed` derives visible text fallbacks from the same snapshot. It shares URL
parsing and aspect ratios with the inspector. For bundled snapshots, every frame
needs static facts and source/version/date text outside it. External
`ConfigEmbed src` frames link to their own artifact. They must not inherit the
bundled snapshot metadata.
Use a stable hosted HTML URL to update embeds independently of the docs build.
Plain Markdown links use the public atlas URL, so they also work in the offline
docs export. React links to the standalone artifact use native anchors, not SPA
routing.

## Python, SQL and OpenAPI parser recordings

When the policy permits it, explicit unit granularity with file arguments widens
to the complete owned project input. For argv, use the planner's independently
derived project ownership mapping. Do not use UnitMembers, because it includes
nested projects for invalidation. Preserve the target-only policy. When ownership
changes, include the input vector in the verdict identity.
