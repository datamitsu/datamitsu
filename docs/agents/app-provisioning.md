# App provisioning rules

## App Dependencies

- `apps.<name>.dependsOn` is a runtime availability contract. Use
  `binmanager.AppDependencyClosure` at provisioning boundaries; planner app names
  remain roots. Dependencies do not affect binary or runtime-app install hashes.
- Shell apps may declare dependencies but cannot be dependency targets: they
  resolve through host PATH and have no managed installation.
- Init selects binary and smart-link roots before expanding dependencies; a
  dependency's `lazy` or `required` flag never removes it from that closure.
- `ResolveCommandInfo` stays read-only.
- `runtimeEnv` is execution-only and never affects install identity or installer
  environments. Runtime-owned environment keys retain precedence.
- The runtime manager's single environment builder owns cache-path settings for
  managed runtime app installation and execution. It derives them from the
  named runtime identity under `.runtime-data`, overrides inherited cache
  variables, and leaves `HOME` and cwd unchanged. Node/Bun share only when both
  runtime and pnpm names/identities match; Go `GOBIN` stays app-local, and JVM
  generic caches are not relocated.
- Runtime/app identity includes the selected runtime name and effective identity
  (and the selected pnpm name/identity for Node/Bun apps), never an absolute
  store path. The `runtime-data-v1` cutover rebuilds apps; old app/data trees are
  not migrated or automatically removed. `store clear` is the only cleanup
  command; do not add per-runtime GC or removal.
- `dependsOn` edges are `AppDependency{App, Alias}`: a plain name in config
  JSON normalizes to alias = app name; an object `{app, as}` binds the
  dependency under an alias. `normalizeDependsOnEdges` (config loader) rewrites
  the JS value before `vm.ExportTo`, because goja cannot convert a string into
  a struct. Consumers reading names use `DependencyNames()`/`dependencyAlias`;
  Dockerfile slices serialize the canonical object form.
- `${APP_BIN:<alias>}` expands only in `runtimeEnv` and `prepare`, requires a
  direct `dependsOn` edge (by name or alias), and supports binary, uv and go
  targets. Node, bun and jvm need a launcher that does not exist yet. Reject it
  in app `env` values; other config data and environment keys remain literal.
- `apps.<name>.prepare` declares a one-time step that fills
  `{store}/.prepared/<app>/<key>/out` after the app and its whole closure are
  installed; run time exposes it as `${APP_PREPARED}` (runtimeEnv only, and
  only when `prepare` is declared). The key (`ComputePreparedKey`) is a pure
  function of the protocol version, the app identity, store-relative install
  paths, the closure with each dependency's own prepared key, the alias map,
  binPath, symbolic args, prepare.env, app.env and the PATH mode — never
  absolute paths, `HOME`, time, the datamitsu version, `runtimeEnv`, `network`
  or timeouts. `prepare.args`/`env` accept only `${APP_PREPARED}`,
  `${APP_DIR}` and `${APP_BIN:<alias>}`: `${STORE}` and every tool placeholder
  are errors (the state is project-independent). `prepare.env` rejects `PATH`
  and the isolation keys (TMPDIR, TEMP, TMP, XDG_CACHE/DATA/STATE_HOME).
  Validation lives in `internal/config/app_prepare.go`; the rules are the
  contract, keep error messages teaching. A config layer using `prepare`,
  object edges or `${APP_PREPARED}` must raise `getMinVersion()`;
  `config.PrepareFeatureWarnings` warns when it does not, through the
  cache-replayed warning channel.
- Every native binary app in an app's `dependsOn` closure is on its `PATH` under
  its app name, through a content-addressed `{store}/.dependency-path/<hash>/`
  of symlinks (`binmanager/dependency_path.go`). `getCommandInfo` creates it;
  `ResolveCommandInfo` only computes it, records it as a `PATH` prefix, and
  lists the root app's entries as health paths so the shim repairs a missing
  one. It goes after runtime-owned `PATH` entries, never before them. Never
  remove or replace an existing one: repair adds missing entries in place,
  because a running tool may hold it. Targets and the directory are absolute
  (a relative `DATAMITSU_CACHE_DIR` would leave links dangling). Docker slices
  do not copy it: it is created at first run, so the store must stay writable
  in images. A change to what a farm entry records needs a
  `ManifestFormatVersion` bump: two development builds share a version string.
- Use `binmanager.DependencyPathApps` for both PATH link creation and config
  validation. Reject Windows executable filename collisions in each root's
  transitive dependency directory, even on non-Windows hosts.
- `PATH` is rejected in app `env` and `runtimeEnv` in any case: values are not
  expanded against the inherited environment, so it would replace `PATH`
  wholesale. Only runtime-owned keys win over app env; inherited ones do not.
- In app `runtimeEnv`, `{toolCache}` selects the implicit `default` slot and
  `{toolCache:name}` selects a declared name in `caches`. They are siblings under
  the existing checkout/app/install-identity parent; `default` cannot be declared.
  Names are unique lowercase ASCII identifiers with Windows device names excluded.
  Malformed or unknown references fail both config loading and runtime resolution.
  Create declared named slots before app execution, including source shims; create
  default only when referenced. Read-only resolution creates nothing. Reject slot
  symlinks (including aliases to another slot) and non-directories with `os.Root`.
  These execution-only settings do not affect install or prepared identity; normal
  `cache clear` still recursively removes the existing parent. This is not a sandbox
  for applications or arbitrary `initCommands`. Tool-operation `{toolCache}` keeps
  its separate per-tool scope.

- Docker app slices carry the dependency closure and all referenced runtimes
  (including pnpm). Each stage installs its closure; the final image copies each
  app's subtree. Reject plans that filter out a dependency of an included app.

## Binary store layout

- A single-file binary app runs as `{store}/.bin/<app>/<layoutKey>/<app>`
  (`<app>.exe` on Windows): `ComputeInstallPath` is the directory, the command
  the file inside it, and `WithInstalledBinarySource` hands out that file.
  Changing the layout bumps `calculateBinaryLayoutKey` and
  `sourcefarm.ManifestFormatVersion` together. The OCI index matches exact
  store keys and checks the named executable in seed and status; `extractDir`
  targets are not single-file installations.
- Prepare and validate the replacement before removing an incomplete binary
  installation under its target lock. A failed download or extraction must
  leave the cached target intact.
