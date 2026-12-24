declare global {
  /**
   * Recursively merge plain objects into a new object. Later values win; arrays replace rather than
   * append. Inputs and their nested objects/arrays are not mutated. Cyclic settings and non-object
   * sources are rejected.
   */
  type MergedSettings<Left, Right> = Right extends (...args: never[]) => unknown
    ? Right
    : Left extends (...args: never[]) => unknown
      ? Right
      : Right extends readonly unknown[]
        ? Right
        : Left extends readonly unknown[]
          ? Right
          : Left extends object
            ? Right extends object
              ? {
                  [Key in keyof Left | keyof Right]: Key extends keyof Right
                    ? Key extends keyof Left
                      ? {} extends Pick<Right, Key>
                        ? Left[Key] | MergedSettings<Left[Key], Right[Key]>
                        : MergedSettings<Left[Key], Right[Key]>
                      : Right[Key]
                    : Key extends keyof Left
                      ? Left[Key]
                      : never;
                }
              : Right
            : Right;
  type MergedSources<Sources extends readonly object[], Result = {}> = Sources extends readonly [
    infer Head extends object,
    ...infer Tail extends object[],
  ]
    ? MergedSources<Tail, MergedSettings<Result, Head>>
    : number extends Sources["length"]
      ? Record<string, unknown>
      : Result;
  function merge<Sources extends readonly object[]>(...sources: Sources): MergedSources<Sources>;
  /**
   * Color functions for terminal output. All functions accept any number of arguments, join them
   * with spaces, and return a string with ANSI color codes applied. Respects NO_COLOR, FORCE_COLOR,
   * and CLICOLOR environment variables. Colors are composable: `colors.bold(colors.red("error"))`.
   */
  const colors: {
    // Background colors
    bgBlack(...arguments_: unknown[]): string;
    bgBlue(...arguments_: unknown[]): string;
    bgCyan(...arguments_: unknown[]): string;
    bgGreen(...arguments_: unknown[]): string;
    // Bright background colors
    bgHiBlack(...arguments_: unknown[]): string;
    bgHiBlue(...arguments_: unknown[]): string;
    bgHiCyan(...arguments_: unknown[]): string;
    bgHiGreen(...arguments_: unknown[]): string;

    bgHiMagenta(...arguments_: unknown[]): string;
    bgHiRed(...arguments_: unknown[]): string;
    bgHiWhite(...arguments_: unknown[]): string;
    bgHiYellow(...arguments_: unknown[]): string;
    bgMagenta(...arguments_: unknown[]): string;
    bgRed(...arguments_: unknown[]): string;
    bgWhite(...arguments_: unknown[]): string;
    bgYellow(...arguments_: unknown[]): string;

    // Foreground colors
    black(...arguments_: unknown[]): string;
    blink(...arguments_: unknown[]): string;
    blinkRapid(...arguments_: unknown[]): string;
    blue(...arguments_: unknown[]): string;
    // Text attributes
    bold(...arguments_: unknown[]): string;
    concealed(...arguments_: unknown[]): string;
    cyan(...arguments_: unknown[]): string;
    faint(...arguments_: unknown[]): string;
    green(...arguments_: unknown[]): string;

    // Bright foreground colors
    hiBlack(...arguments_: unknown[]): string;
    hiBlue(...arguments_: unknown[]): string;
    hiCyan(...arguments_: unknown[]): string;
    hiGreen(...arguments_: unknown[]): string;
    hiMagenta(...arguments_: unknown[]): string;
    hiRed(...arguments_: unknown[]): string;
    hiWhite(...arguments_: unknown[]): string;
    hiYellow(...arguments_: unknown[]): string;

    italic(...arguments_: unknown[]): string;
    magenta(...arguments_: unknown[]): string;
    red(...arguments_: unknown[]): string;
    reverse(...arguments_: unknown[]): string;
    strikethrough(...arguments_: unknown[]): string;
    underline(...arguments_: unknown[]): string;
    white(...arguments_: unknown[]): string;
    yellow(...arguments_: unknown[]): string;
  };

  function getConfig(config: config.Config): config.Config;

  /**
   * Recommended pnpm workspace security defaults, injected by the Go engine. Read this object to
   * publish or extend the defaults — see `sharedStorage["pnpm-workspace-defaults"]` for the
   * canonical YAML output.
   */
  const pnpmWorkspaceDefaults: Record<string, unknown>;

  const datamitsuSourceFarmVarName: string;

  /**
   * Bounded config-evaluation input surface, injected (frozen) by the Go engine. Only fields
   * explicitly allowlisted here may be used in config JS decisions. Unlike `pnpmWorkspaceDefaults`
   * (a published recommendation), every field here is a genuine config evaluation input. Adding a
   * field requires updating fingerprinting, cache invalidation, explain/debug output, and
   * documentation.
   */
  const datamitsuConfigInputs: Readonly<{
    minimumReleaseAgeMinutes: number;
  }>;

  /**
   * Optional export. Declares local parent config files to load before this config, mirroring the
   * `--before-config` CLI flag declaratively. Only honoured in the auto-discovered git-root config
   * — declaring it in any other layer (default / `--before-config` / remote / `--config`) is
   * ignored. Paths are resolved relative to the directory of the git-root config file; absolute
   * paths are used as-is. No hash is required (local files share the root config's trust domain).
   * If `--before-config` is passed on the CLI, this function is not evaluated at all (the flag
   * wins, avoiding double-loading).
   *
   * @example
   *   function getBeforeConfigs() {
   *     return [{ path: "./node_modules/@shibanet0/datamitsu-config/datamitsu.config.js" }];
   *   }
   */
  function getBeforeConfigs(): Array<{ path: string }>;

  /**
   * Returns the minimum datamitsu version required by this config (semver format). The tool
   * validates this version during config loading and fails early with upgrade instructions if the
   * current version is too old. Every config must export this function.
   *
   * @example
   *   function getMinVersion() {
   *     return "1.2.0";
   *   }
   */
  function getMinVersion(): string;

  /**
   * Optional export. Declares remote parent configs to load before this config. Remote configs are
   * resolved depth-first and their results are chained as input. Hash is REQUIRED for every entry —
   * missing or empty hash causes an immediate error.
   *
   * @example
   *   function getRemoteConfigs() {
   *     return [{ url: "https://example.com/base-config.ts", hash: "sha256:abcdef..." }];
   *   }
   */
  function getRemoteConfigs(): Array<{ hash: string; url: string }>;

  namespace SysList {
    type ArchType = "aarch64" | "amd64" | "arm64";

    type OsType = "darwin" | "freebsd" | "linux" | "openbsd" | "windows";
  }

  /**
   * Tools namespace with utility functions
   */
  namespace tools {
    /**
     * Path utilities for working with file paths
     */
    namespace Path {
      /**
       * Get absolute path from relative path
       *
       * @example
       *   const absPath = tools.Path.abs("./file.txt");
       *   // Returns: "/current/working/directory/file.txt"
       *
       * @param path - Path to convert to absolute
       * @returns Absolute path
       * @throws Error if path cannot be resolved
       */
      function abs(path: string): string;

      /**
       * Convert a relative path to an ES module import-compatible format. Ensures the path starts
       * with `./` or `../` as required by JavaScript/TypeScript imports. The path is
       * cleaned/normalized before processing. Idempotent: paths already starting with `./` or `../`
       * are returned unchanged.
       *
       * @example
       *   // Basic usage with datamitsuDir context
       *   const importPath = tools.Path.forImport(
       *     tools.Path.join(context.datamitsuDir, "eslint.config.js"),
       *   );
       *   // ".datamitsu/eslint.config.js" → "./.datamitsu/eslint.config.js"
       *
       * @example
       *   // Idempotent — already-valid paths are unchanged
       *   tools.Path.forImport("./.datamitsu/file.js"); // "./.datamitsu/file.js"
       *   tools.Path.forImport("../.datamitsu/file.js"); // "../.datamitsu/file.js"
       *
       * @example
       *   // Composing with linkPath for managed config imports
       *   const configPath = tools.Config.linkPath("my-app", "eslint-config", context.cwdPath);
       *   const importPath = tools.Path.forImport(configPath);
       *   // Use in generated config: `import config from "${importPath}";`
       *
       * @param path - Relative path to convert
       * @returns Import-compatible relative path (always starts with `./` or `../`)
       * @throws TypeError if path is absolute (imports must be relative)
       * @throws TypeError if no argument is provided
       */
      function forImport(path: string): string;

      /**
       * Join path segments together using the OS-specific separator
       *
       * @example
       *   const fullPath = tools.Path.join("/home", "user", "file.txt");
       *   // Returns: "/home/user/file.txt" on Unix, "\\home\\user\\file.txt" on Windows
       *
       * @param paths - Path segments to join
       * @returns Joined path
       */
      function join(...paths: string[]): string;

      /**
       * Get relative path from base to target
       *
       * @example
       *   // Relative to rootPath (git root)
       *   const relPath = tools.Path.rel("/home/user/project/file.txt");
       *   // If rootPath is "/home/user/project", returns: "file.txt"
       *
       * @example
       *   // Relative to custom base
       *   const relPath = tools.Path.rel("/home/user/project/file.txt", "/home");
       *   // Returns: "user/project/file.txt"
       *
       * @param targetPath - Target path
       * @param basePath - Base path (defaults to git repository root, or cwd if not in a git repo)
       * @returns Relative path from base to target
       * @throws Error if relative path cannot be computed
       */
      function rel(targetPath: string, basePath?: string): string;
    }

    /**
     * .gitignore parser and stringifier
     */
    namespace Ignore {
      type IgnoreMap<T extends string = string> = Partial<Record<T, string[]>>;

      interface ParseResult<T extends string = string> {
        groupOrder: T[];
        groups: IgnoreMap<T>;
      }

      /**
       * Parse .gitignore file to grouped structure with preserved order
       *
       * @example
       *   const { groups, groupOrder } = tools.Ignore.parse(fileContent);
       *   // groups: { "Dependencies": ["node_modules/"], "Build": ["dist/"] }
       *   // groupOrder: ["Dependencies", "Build"]
       *
       *   // Use the original order when saving back
       *   const updated = tools.Ignore.stringify(groups, groupOrder);
       *
       * @param content - .gitignore file content
       * @returns Object with groups and their original order
       */
      function parse<T extends string = string>(content: string): ParseResult<T>;

      /**
       * Convert grouped structure back to .gitignore format
       *
       * @example
       *   // All groups in alphabetical order
       *   const content1 = tools.Ignore.stringify({
       *     Testing: ["coverage/"],
       *     Build: ["dist/"],
       *     Dependencies: ["node_modules/"],
       *   });
       *   // Result order: Build, Dependencies, Testing
       *
       * @example
       *   // Priority groups first, then alphabetical
       *   const content2 = tools.Ignore.stringify(
       *     {
       *       Testing: ["coverage/"],
       *       Build: ["dist/"],
       *       Dependencies: ["node_modules/"],
       *       IDE: [".vscode/"],
       *     },
       *     ["Dependencies", "Build"],
       *   );
       *   // Result order: Dependencies, Build, IDE, Testing
       *
       * @example
       *   // Preserve original order
       *   const { groups, groupOrder } = tools.Ignore.parse(original);
       *   groups["New Group"] = ["new/rule"];
       *   const updated = tools.Ignore.stringify(groups, groupOrder);
       *
       * @param groups - Object with group names as keys and rule arrays as values
       * @param groupOrder - Optional partial array specifying the priority order of groups. Groups
       *   in this array will appear first in the specified order. Remaining groups will follow in
       *   alphabetical order.
       * @returns Formatted .gitignore content
       */
      function stringify<T extends string>(
        groups: IgnoreMap<T>,
        options?: IgnoreStringifyOptions | T[],
      ): string;
    }

    /**
     * Config link utilities for referencing managed config files in .datamitsu/
     */
    namespace Config {
      /**
       * Get relative path from a directory to a managed config link in .datamitsu/
       *
       * @param ownerName - The app or bundle that owns the link
       * @param linkName - The link name in .datamitsu/
       * @param fromPath - The directory to compute the relative path from
       * @returns Relative path from fromPath to .datamitsu/linkName
       * @throws TypeError if linkName is not found or doesn't belong to ownerName
       */
      function linkPath(ownerName: string, linkName: string, fromPath: string): string;
    }
  }

  namespace config {
    // ========================================
    // Project Type Detection
    // ========================================

    interface AIAgent {
      description: string;
      enabled?: boolean;
      instructions: string;
      targets: {
        antigravity?: AIAgentTarget;
        claude?: AIAgentTarget & { model?: string };
        codex?: AIAgentTarget & { model?: string };
        omp?: AIAgentTarget;
        opencode?: AIAgentTarget & { model?: string };
      };
    }

    interface AIAgentTarget {
      description?: string;
      enabled?: boolean;
      instructions?: string;
    }

    interface AIConfig {
      agents?: Record<string, AIAgent>;
      skills?: Record<string, AISkill>;
    }

    interface AISkill {
      enabled?: boolean;
      source: { bundle: string; path: string };
      targets: { agents?: AISkillTarget; claude?: AISkillTarget };
    }

    interface AISkillTarget {
      description?: string;
      disableModelInvocation?: boolean;
      enabled?: boolean;
    }

    interface Config {
      /**
       * Project-local skills and agents installed by init.
       */
      ai?: AIConfig;

      /**
       * Binary/app definitions
       */
      apps?: BinManager.MapOfApps;

      /**
       * Bundle definitions for managed content (files/archives with symlinks). Bundles are not
       * executable — they store files in a hash-keyed directory and create symlinks in .datamitsu/
       * for zero-conflict content updates.
       */
      bundles?: BinManager.MapOfBundles;

      /**
       * Tools whose ejectable managed configs this project keeps in the repository, to edit them or
       * to let an editor or another tool find them. Every other ejectable config lives in
       * `.datamitsu/configs/`. Each name must be a configured tool that owns at least one
       * `ejectable` entry. After changing it, run `datamitsu config reconcile` to move the files.
       *
       * @example
       *   return { ...input, ejectConfigs: ["gitleaks"] };
       */
      ejectConfigs?: string[];

      /**
       * How far the core may widen work beyond the selection you asked for, per operation. An
       * operation left unset takes the core default ("unit").
       *
       * - "target" — only what was named; anything needing more is reported as skipped
       * - "unit" — may widen to the unit (project/module) containing the target
       * - "repo" — may widen to the whole repository
       *
       * Requires a core that implements granularity; declare it with getMinVersion().
       *
       * @example
       *   execution: { widenTo: { fix: "target" } };
       */
      execution?: {
        widenTo?: Partial<Record<OperationType, "repo" | "target" | "unit">>;
      };

      /**
       * Ignore rules in .datamitsuignore syntax. Applied alongside file-based .datamitsuignore
       * rules. Rules from multiple configs are concatenated (append).
       *
       * @example
       *   ["**\/*.generated.ts: eslint, prettier", "vendor/**: *"];
       */
      ignoreRules?: string[];

      /**
       * Commands run by `datamitsu init` after managed tools, runtimes, bundles, and links have
       * been provisioned. This is unrelated to `datamitsu config reconcile`, which manages
       * project-owned configuration files.
       */
      initCommands?: MapOfInitCommands;

      /**
       * LSP server declarations, keyed by name. RESERVED for Phase 3+ — this is a declaration-only
       * surface with NO runtime behavior in this release.
       *
       * Each entry is either a `proxy` (wrap a standalone language server `app`, scoped by
       * `projectTypes`) or a `derived` entry (reuse an existing tool's projectTypes/globs and its
       * `outputParser`). The optional `order` controls precedence; ties break alphabetically by
       * entry name.
       */
      lsp?: MapOfLsp;

      /**
       * Project-owned configuration files managed by `datamitsu config reconcile`. The command
       * writes these files and then runs `datamitsu fix` by default. Pass `--dry-run` to preview
       * without writing or fixing, or `--skip-fix` to reconcile without the post-step.
       */
      managedConfigs?: MapOfManagedConfigs;

      /**
       * How this configuration names itself wherever one is displayed: the inspector header, an
       * exported snapshot, a listing. Chains as a scalar — the last layer that sets it wins. Unset
       * means `datamitsu.config`. A single line of at most 80 characters.
       *
       * @example
       *   return { ...input, name: "@acme/datamitsu-config" };
       */
      name?: string;

      /**
       * OCI bundle that seeds the tool store (pull without docker). Chains as a scalar: the last
       * config layer that set or spread it wins; a layer that rebuilds its output without
       * `{...input}` silently drops it. Reset with `oci: undefined` or `oci: null`.
       *
       * @example
       *   return {
       *     ...input,
       *     oci: {
       *       ref: "ghcr.io/owner/tool-store",
       *       digest: "sha256:0123…cdef",
       *     },
       *   };
       */
      oci?: OCIReference;

      /**
       * WASM output-parser modules, keyed by name. Each entry is a url+hash data artifact (NOT an
       * executable app): a signed Rust→WASM module that extracts structured results from a tool's
       * text output. Referenced by-name from `Tool.outputParser`.
       *
       * The SHA-256 `hash` is mandatory per the security policy — an empty or malformed hash is a
       * config error, not a warning.
       */
      parsers?: MapOfParsers;

      /**
       * Project type definitions
       */
      projectTypes?: MapOfProjectTypes;

      /**
       * Runtime definitions for managed package managers (UV, PNPM)
       */
      runtimes?: BinManager.MapOfRuntimes;

      /**
       * Arbitrary key-value storage that flows through the config chain. Any config layer can
       * read/write values via input.sharedStorage. Useful for passing data between config layers
       * that doesn't fit the typed config structure.
       *
       * Well-known keys published by the default config: - `"datamitsu-agent-prompt"`: Markdown
       * guide for AI agents working in datamitsu-managed repos. -
       * `"datamitsu-config-author-prompt"`: Markdown guide for AI agents writing a datamitsu
       * configuration (a wrapper or a project's own config). Nothing uses it by default; link it
       * into the authoring repository's agent instructions, never into consumers'. -
       * `"pnpm-workspace-defaults"`: YAML string of the recommended pnpm workspace security
       * defaults. Parse with `YAML.parse()`, extend with org/repo-specific settings, and write into
       * a project repo via a Bundle to produce a secure `pnpm-workspace.yaml`. Separate from the
       * auto-merge applied to `App.files["pnpm-workspace.yaml"]` for node apps. See the Supply
       * Chain Security guide for the full key list and rationale.
       *
       * @example
       *   return { ...input, sharedStorage: { ...input.sharedStorage, "my-key": "my-value" } };
       *
       * @example
       *   // Read pnpm-workspace-defaults and extend for a repo bundle
       *   const defaults = YAML.parse(input.sharedStorage?.["pnpm-workspace-defaults"] ?? "{}");
       *   const repoConfig = {
       *     ...defaults,
       *     packages: ["packages/*"],
       *     allowBuilds: { esbuild: true },
       *   };
       */
      sharedStorage?: Record<string, string>;

      /**
       * Tool definitions
       */
      tools?: MapOfTools;

      /**
       * Required nonempty, single-line label identifying this configuration (up to 80 characters).
       * Layers resolve this as a scalar: the last layer that sets it wins. Leading or trailing
       * whitespace and control characters are not allowed; it need not be a semantic version.
       *
       * @example
       *   return { ...input, version: "core" };
       */
      version: string;
    }

    /**
     * Context passed to config content generator
     */
    interface ConfigContext {
      /**
       * Current working directory
       */
      cwdPath: string;

      /**
       * Relative path from cwdPath to the .datamitsu/ directory at git root. Simplifies referencing
       * managed config links in content generators.
       *
       * @example
       *   "../../.datamitsu"; // from packages/frontend/
       *
       * @example
       *   ".datamitsu"; // from git root
       */
      datamitsuDir: string;

      /**
       * Relative path from `outputDir` to the .datamitsu/ directory at git root: what a relative
       * reference inside the file (a JavaScript import, a file-relative `extends`) must use. Equal
       * to `datamitsuDir` for a file written into the repository; different for an internal render.
       * Keep `datamitsuDir` for paths a tool resolves against its working directory — gitleaks'
       * `extend.path` is one.
       *
       * @example
       *   ".."; // from .datamitsu/configs/
       */
      datamitsuDirFromOutput?: string;

      /**
       * Content of existing file (if it exists) This may be modified content from previous merge
       * operations
       */
      existingContent?: string;

      /**
       * Path to existing file (if it exists)
       */
      existingPath?: string;

      /**
       * Whether the current working directory is the git root
       */
      isRoot: boolean;

      /**
       * Original content of the file as it exists on disk This is always the unmodified content,
       * even when existingContent has been transformed
       */
      originalContent?: string;

      /**
       * Absolute directory of `outputPath`.
       */
      outputDir?: string;

      /**
       * Absolute path the returned content is written to. For a `placement: "internal"` render this
       * is under `.datamitsu/configs/`, not `cwdPath`.
       */
      outputPath?: string;

      /**
       * Where this render goes: `"repo"` for a file written into the repository, `"internal"` for
       * an ejectable entry rendered into `.datamitsu/configs/`. An internal render never has
       * `originalContent`.
       */
      placement: "internal" | "repo";

      /**
       * Detected project locations: one entry per detected project type and the directory that
       * holds its marker file, relative to the git root ("." for the root, POSIX slashes). Lets a
       * git-root scoped generator build per-directory, per-ecosystem output (e.g. dependabot
       * updates).
       *
       * Only populated during `datamitsu config reconcile` (empty for other commands).
       *
       * @example
       *   [{ type: "npm-package", path: "." }, { type: "golang-package", path: "service" }]
       */
      projectLocations: { path: string; type: string }[];

      /**
       * Detected project types (deduplicated). Only populated during `datamitsu config reconcile`
       * (empty for other commands).
       */
      projectTypes: string[];

      /**
       * Git root path
       */
      rootPath: string;
    }

    /**
     * Initialization command to run after clone/install
     */
    interface InitCommand {
      /**
       * Arguments
       */
      args: string[];

      /**
       * Command to execute (app name from MapOfApps)
       */
      command: string;

      /**
       * Description
       */
      description?: string;

      /**
       * Which project types this applies to Empty = all project types
       */
      projectTypes?: string[];

      /**
       * Only run if this file/directory exists
       */
      when?: string;
    }

    /**
     * LSP derived declaration: reuse an existing tool's projectTypes/globs and its `outputParser`
     * instead of declaring a standalone server. RESERVED for Phase 3+ — declaration only, no
     * runtime behavior in this release.
     */
    interface LspDerived {
      /**
       * Optional precedence. Ties break alphabetically by entry name.
       */
      order?: number;

      /**
       * Name of the tool (in `tools`) whose projectTypes/globs and `outputParser` this entry
       * inherits. Must reference an existing tool.
       */
      tool: string;

      /**
       * Discriminator: this entry is derived from an existing tool.
       */
      type: "derived";
    }

    // ========================================
    // Tool Execution Configuration
    // ========================================

    /**
     * LSP proxy declaration: wrap a standalone language server `app`, scoped to one or more project
     * types. RESERVED for Phase 3+ — declaration only, no runtime behavior in this release.
     */
    interface LspProxy {
      /**
       * Name of the app (in `apps`) that provides the language server.
       */
      app: string;

      /**
       * Optional precedence. Ties break alphabetically by entry name.
       */
      order?: number;

      /**
       * Project types this server applies to. Must be non-empty.
       */
      projectTypes: string[];

      /**
       * Discriminator: this is a proxy over a standalone language-server app.
       */
      type: "proxy";
    }

    /**
     * A project-owned configuration file managed by `datamitsu config reconcile`.
     */
    interface ManagedConfig {
      /**
       * Function that generates file content Receives context about the project including existing
       * file content if present Optional when deleteOnly is true or linkTarget is set
       *
       * Returning `undefined` opts out: the file is left untouched (not created, not overwritten).
       * Use this for "manage only if the file already exists" generators, e.g. checking
       * `context.originalContent` before producing output.
       */
      content?: (context: ConfigContext) => string | undefined;

      /**
       * If true, only delete files from otherFileNameList without creating any new file Content
       * function is ignored when deleteOnly is true
       *
       * @default false
       */
      deleteOnly?: boolean;

      /**
       * Lets the file live outside the repository, in `.datamitsu/configs/<key>`, until a project
       * names one of its `tools` in `ejectConfigs`. `datamitsu init` writes the internal copy;
       * `datamitsu config reconcile` writes the repository copy of an ejected entry and removes it
       * again when the entry stops being ejected — only if it is still exactly what datamitsu
       * rendered, never a file with changes of the project's.
       *
       * Declare it only for a file nothing but the tool needs: the tool must receive the path
       * explicitly (see `{managedConfig:<key>}`), and an editor, CI action or another tool that
       * discovers the file by name will not find it. Requires `content`, a non-empty `tools` and
       * `scope: "git-root"`.
       *
       * @default false
       */
      ejectable?: boolean;

      /**
       * Pins the XXH3-128 hash of the content entering THIS (root/topmost) config layer — i.e. the
       * output of the whole upstream chain (remote/before layers) before this layer transforms it.
       * `datamitsu config reconcile` recomputes that hash and aborts with a drift report when it
       * diverges, so an upstream change to a pinned file surfaces before any overwrite instead of
       * silently clobbering local overrides.
       *
       * Opt-in per file and verified only on the root layer (intermediate layers are ignored). The
       * content is hashed byte-for-byte, with no normalization. Format: "xxh3:<32 lowercase hex>" —
       * canonical form only, validated at config load. Bypass the check with `--no-verify-hash`.
       *
       * @example
       *   "xxh3:0a1b2c3d4e5f60718293a4b5c6d7e8f9";
       */
      expectChainHash?: string;

      /**
       * Relative path to the symlink target, resolved from the directory of the symlink itself.
       * When set, creates a symlink instead of writing file content. Content function is ignored
       * when linkTarget is set.
       *
       * @example
       *   "AGENTS.md"; // symlink in same directory
       *
       * @example
       *   "../AGENTS.md"; // symlink to parent directory
       */
      linkTarget?: string;

      /**
       * All other known filenames for this config These will be DELETED during install to avoid
       * conflicts
       *
       * @example
       *   [".eslintrc.js", ".eslintrc.json", ".eslintrc.yml", "eslint.config.js"];
       */
      otherFileNameList?: string[];

      /**
       * Which project type this config applies to If not specified, applies to all projects
       */
      projectTypes?: string[];

      /**
       * Controls where the config file is created. - "project" (default): creates in the current
       * project directory - "git-root": creates only at the git repository root (runs once)
       */
      scope?: "git-root" | "project";

      /**
       * Tool name(s) this config file belongs to (must match keys in `tools`; an unknown name is a
       * load error — declare a tool with `skip: true` rather than removing it). `datamitsu config
       * reconcile --tools <names>` considers only configs whose `tools` intersect the selected set;
       * all others are left untouched. `ejectConfigs` selects ejectable files through the same
       * association. Omit for infrastructure files (.gitignore, lefthook.yaml) not tied to a single
       * tool — those are skipped whenever `--tools` is passed.
       *
       * @example
       *   ["golangci-lint"];
       */
      tools?: string[];
    }

    type MapOfInitCommands = Record<string, InitCommand>;

    type MapOfLsp = Record<string, LspDerived | LspProxy>;

    /**
     * Map of managed project configuration files with mainFilename as key
     *
     * @example
     *   {
     *   ".gitignore": { content: () => "..." },
     *   "lefthook.yaml": { content: () => "..." },
     *   ".vscode/settings.json": { content: () => "..." }
     *   }
     */
    type MapOfManagedConfigs = Record<string, ManagedConfig>;

    type MapOfParsers = Record<string, Parser>;

    // ========================================
    // Init Commands
    // ========================================

    type MapOfProjectTypes = Record<string, ProjectType>;

    type MapOfTools = Record<string, Tool>;

    // ========================================
    // Config File Management (ENHANCED)
    // ========================================

    /**
     * OCI bundle declaration: the registry repository plus the mandatory sha256 digest pinning the
     * bundle content. The bundle is a cache seed, not a trust boundary — binaries and JARs unpacked
     * from it are re-verified against the published SHA-256 hashes from the config.
     */
    interface OCIReference {
      /**
       * Bundle index/manifest digest, "sha256:" followed by 64 lowercase hex characters. Mandatory
       * — a tag alone never pins content.
       */
      digest: string;

      /**
       * Full repository reference including the registry host (e.g. "ghcr.io/owner/repo"). No
       * default host; tags and digests are not allowed inside the ref.
       */
      ref: string;

      /**
       * RESERVED. Setting it is currently a config error: this build cannot verify sigstore
       * signatures. The mandatory `digest` verifies the bundle bytes.
       */
      signer?: OCISigner;
    }

    /**
     * Sigstore keyless publisher identity.
     */
    interface OCISigner {
      /**
       * Certificate identity, e.g. a GitHub Actions workflow ref.
       */
      identity: string;

      /**
       * OIDC issuer URL, e.g. "https://token.actions.githubusercontent.com".
       */
      issuer: string;
    }

    /**
     * Operation type
     */
    type OperationType = "fix" | "lint";

    /**
     * A tool's output-parser reference: which `parsers` entry (module) to load and which parser
     * inside it to run. Kept separate so two tools can target two versions of the same module. See
     * `Tool.outputParser` (which also accepts a plain string shorthand).
     */
    interface OutputParser {
      /**
       * The `parsers` entry to load — a specific WASM artifact (hence version).
       */
      module: string;

      /**
       * The parser inside that module to dispatch (a name from `datamitsu devtools parsers list`).
       */
      parser: string;
    }

    /**
     * A WASM output-parser module: a hash-pinned data artifact, modeled on ArchiveSpec/Bundle
     * (data, not a process) — explicitly NOT on App (no runtime, no lockfile). Fetched and SHA-256
     * verified before it is loaded into the sandboxed WASM runtime.
     */
    interface Parser {
      /**
       * Canonical SHA-256 digest of the .wasm module: "sha256:<64 lowercase hex>". Mandatory per
       * the security policy for every source — an empty or malformed hash is a config error. For an
       * `oci` source it must also equal the artifact's single layer blob digest, so a mismatch is
       * rejected before the module is downloaded.
       */
      hash: string;

      /**
       * Registry-sourced module (OCI artifact). Exactly one of `oci` or `url` must be set.
       */
      oci?: ParserOCI;

      /**
       * URL of the .wasm module. Exactly one of `oci` or `url` must be set.
       */
      url?: string;

      // NOTE: no `version` field by design. The module reports its own
      // build-injected version through its WASM `describe` export (see
      // `datamitsu devtools parsers list`); declaring it here too would only let
      // the declared and actual versions drift. The entity carries a source and
      // a hash only.
    }

    /**
     * A parser module published as an OCI artifact and pulled from a registry. Lets an air-gapped
     * organization mirror one registry and get everything, including diagnostics parsing.
     */
    interface ParserOCI {
      /**
       * Artifact manifest digest, "sha256:" followed by 64 lowercase hex characters. Mandatory — a
       * tag never pins content, and the module hash changes on every build anyway.
       */
      digest: string;

      /**
       * Full repository reference including the registry host (e.g.
       * "ghcr.io/datamitsu/datamitsu-parsers"). No default host; tags and digests are not allowed
       * inside the ref.
       */
      ref: string;

      /**
       * RESERVED. Setting it is currently a config error: this build cannot verify sigstore
       * signatures. The mandatory `hash` verifies the module bytes.
       */
      signer?: OCISigner;
    }

    /**
     * Project type detector - defines when this project type is detected
     */
    interface ProjectType {
      /**
       * Human-readable description
       */
      description?: string;

      /**
       * Marker files that indicate this project type If ANY of these files exist in the root,
       * project type is detected Supports glob patterns in repo root
       *
       * @example
       *   ["package.json", "yarn.lock"];
       *
       * @example
       *   ["go.mod"];
       *
       * @example
       *   ["*.tf"];
       */
      markers: string[];
    }

    // ========================================
    // Git Hook Configuration
    // ========================================

    /**
     * Tool definition - what operations a tool supports
     */
    interface Tool {
      /**
       * Tool name/description
       */
      name: string;

      /**
       * Operations this tool supports
       */
      operations: Partial<Record<OperationType, ToolOperation>>;

      /**
       * Selects the WASM parser for this tool's output: `module` is the `parsers` entry to load (a
       * specific WASM artifact, so different versions are different entries) and `parser` is the
       * parser inside it (a name from `datamitsu devtools parsers list`). `module` must reference
       * an existing `parsers` entry; a dangling reference is a config error.
       *
       * Keeping module and parser separate lets two tools target two versions of the same module.
       *
       * @example
       *   outputParser: { module: "core", parser: "eslint" }
       */
      outputParser?: OutputParser;

      /**
       * Which project types this tool applies to Empty array or undefined = applies to all project
       * types
       *
       * @example
       *   ["npm-package", "typescript-project"];
       */
      projectTypes?: string[];

      /**
       * When true, the tool is reported as skipped and is never planned or run. Prefer this over
       * conditionally omitting the tool from config: an omitted tool is invisible, whereas a
       * skipped one is shown in the report with its reason.
       *
       * @example
       *   skip: !facts().env.CI;
       */
      skip?: boolean;

      /**
       * Optional human-readable reason shown in the skipped report when `skip` is true. Empty falls
       * back to a generic "disabled in config" label.
       *
       * @example
       *   skipReason: "runs in CI only";
       */
      skipReason?: string;
    }

    /**
     * Tool operation configuration - how to run a tool for a specific operation
     */
    interface ToolOperation {
      /**
       * App to execute (app name from MapOfApps)
       */
      app: string;

      /**
       * Arguments to pass to the command. Template placeholders are expanded by the executor before
       * execution: - {file} - single file path (per-file scope) - {files} - space-separated file
       * list, one argument per file - {root} - git repository root (or cwd if not in a git repo) -
       * {cwd} - per-project working directory - {toolCache} - per-project, per-tool cache directory
       * (cache/{projectPath}/{toolName}/) - {target} - the single directory a scanner should scan -
       * {managedConfig:<key>} - the path of the `managedConfigs` entry `<key>`
       *
       * `{managedConfig:<key>}` is resolved once the whole config chain is known, so a base layer
       * never needs to know whether a later layer ejects the file: it becomes `{root}/<key>` (or
       * `{cwd}/<key>` for a project-scoped entry) when the file lives in the repository, and
       * `{root}/.datamitsu/configs/<key>` when it does not. The entry must exist and must list this
       * tool in its `tools`. Also accepted in `env` values.
       *
       * @example
       *   ["--fix", "{file}"];
       *
       * @example
       *   ["--noEmit", "--project", "{root}"];
       *
       * @example
       *   ["--cache-location", "{toolCache}/eslint"];
       *
       * @example
       *   ["--config", "{managedConfig:.gitleaks.toml}", "{target}"];
       */
      args: string[];

      /**
       * The shape of paths this operation accepts on its command line. Inferred exactly from the
       * placeholders in `args` — declare it only to assert the inference, and a declared value that
       * disagrees is a config load error.
       *
       * - "many" — an arbitrary list of paths ({files})
       * - "one" — exactly one path per process ({file})
       * - "dir" — exactly one directory, no file list ({target})
       * - "none" — no paths on the command line at all
       *
       * @example
       *   arity: "dir";
       */
      arity?: "dir" | "many" | "none" | "one";

      /**
       * Controls result caching for this operation.
       *
       * File-granularity and unit-granularity operations cache successful results by default;
       * `false` makes them run every time. Repository-granularity verdicts are deliberately opt-in
       * because their key hashes every tracked repository file: set `true` only when the operation
       * is deterministic and its declared inputs form a closed world.
       */
      cache?: boolean;

      /**
       * Extra environment variables for this operation Merge priority: OS env < inherited
       * (`inheritEnv`) < app env < tool operation env. In `fix`, `lint` and `check` the tool does
       * not see `GITHUB_ACTIONS`, AI agent markers or `FORCE_COLOR` from the OS env (see the Tool
       * Environment reference page); name one in `inheritEnv` to hand it back. `NO_COLOR` cannot be
       * set: every tool gets `NO_COLOR=1`.
       *
       * @example
       *   { "NODE_ENV": "production", "ESLINT_USE_FLAT_CONFIG": "true" }
       */
      env?: Record<string, string>;

      /**
       * Glob patterns to exclude from the matched file set Applied after `globs` — files matching
       * ANY pattern are removed Uses doublestar glob syntax (same as `globs`)
       *
       * @example
       *   ["**\/*.generated.ts", "**\/vendor/**"];
       *
       * @example
       *   ["**\/node_modules/**"];
       */
      excludeGlobs?: string[];

      /**
       * The lowest severity that fails the run: "error" (default), "warning", "info" or "hint". The
       * tool's own exit code always fails the run too; failOn only adds failures, never removes
       * them. The terminal shows findings at this severity and above. It needs a parser module that
       * reads levels only from what the tool printed (descriptor schema 2); with an older module
       * the exit code alone decides, and a run warns once. `--fail-on` raises it for every
       * operation of a run, never lowers it.
       *
       * @example
       *   failOn: "warning";
       */
      failOn?: "error" | "hint" | "info" | "warning";

      /**
       * File glob patterns this tool operates on Uses doublestar glob syntax: `*`, `**`, `?`,
       * `[...]`, `{alt1,alt2}` Note: `!` negation is NOT supported — use `excludeGlobs` for
       * exclusions Optional: omit/empty to match all discovered files
       *
       * @example
       *   ["**\/*.ts", "**\/*.tsx"];
       *
       * @example
       *   ["**\/*.md"];
       */
      globs?: string[];

      /**
       * The smallest set of input files on which this operation's verdict is complete.
       *
       * - "file" — any subset of files is a valid, complete input
       * - "unit" — valid only over a whole project/module/compilation unit
       * - "repo" — valid only over the whole repository
       *
       * Inferred when omitted: "per-file" scope and file-referencing "repository" scope give
       * "file", other "repository" scope gives "repo", and "per-project" gives "unit". The
       * per-project default is deliberately conservative — declaring "file" is a speed decision
       * that is only correct when a file's verdict cannot depend on its siblings.
       *
       * @example
       *   granularity: "file";
       */
      granularity?: "file" | "repo" | "unit";

      /**
       * Host environment variables to hand to the tool even though datamitsu strips them by default
       * (`GITHUB_ACTIONS`, AI agent markers, `FORCE_COLOR`). Names only: the tool sees the host's
       * real value, and nothing when the host has none. The values are part of the operation's
       * cache identity, so a change of value runs the tool again. Use `env` to set a fixed value
       * instead; `env` wins over an inherited value. `NO_COLOR`, `PATH` and `DATAMITSU_*` names are
       * rejected.
       *
       * @example
       *   inheritEnv: ["GITHUB_ACTIONS"];
       */
      inheritEnv?: string[];

      /**
       * How the file content reaches the tool. - "file" (default): pass file paths as arguments via
       * {file}/{files} - "stdin": pipe the target file's content to the tool's standard input (the
       * stdin→stdout formatter contract; use with scope "per-file")
       *
       * @default "file"
       */
      input?: "file" | "stdin";

      /**
       * Additional files that affect a unit- or repository-granularity verdict. Each path is
       * resolved against the task's unit and every ancestor up to the git root, so a package can
       * inherit a root-level config. Missing paths are ignored until they exist.
       *
       * This field does not affect file-granularity cache entries. If a formatter's result for one
       * file depends on a shared config, use unit granularity so that config can be part of the
       * verdict input set.
       *
       * @example
       *   ["eslint.config.js", "tsconfig.json"];
       *
       * @example
       *   [".prettierrc", "package.json"];
       */
      invalidateOn?: string[];

      /**
       * Whether the language server (`datamitsu lsp`) may run this operation on format-on-save.
       * `false` keeps it out of the editor whatever the editor's session policy says — use it for
       * an operation that mutates lock files, reaches the network, or is too slow to run on every
       * save. `true` or unset lets the editor's policy (`format.widenTo`, `format.tools`) decide.
       * Only fix operations run in the editor today; the field is accepted on any operation.
       *
       * @example
       *   lsp: false;
       */
      lsp?: boolean;

      /**
       * How the tool's result is captured. - "inplace" (default): combined stdout+stderr is
       * captured for reporting and the tool mutates files directly - "stdout": capture the tool's
       * stdout separately (kept apart from stderr) as the candidate formatted content for the
       * diff-in-core path
       *
       * @default "inplace"
       */
      output?: "inplace" | "stdout";

      /**
       * Priority/order when tools have overlapping globs Lower number = runs first Tools with same
       * priority and overlapping globs run sequentially in definition order Tools with different
       * globs or no overlap run in parallel
       *
       * @default 0
       */
      priority?: number;

      /**
       * Scope defines the execution area and working directory - "repository": run once from git
       * root for the entire repository - "per-project": run for each detected project in its
       * directory - "per-file": run for each file in its directory
       *
       * @example
       *   // ESLint - runs in each project, skips generated files
       *   {
       *   scope: "per-project",
       *   app: "eslint",
       *   args: ["--quiet", "{files}"],
       *   globs: ["**\/*.ts", "**\/*.js"],
       *   excludeGlobs: ["**\/*.generated.ts"]
       *   }
       *
       * @example
       *   // syncpack - runs once for the entire monorepo
       *   {
       *   scope: "repository",
       *   app: "syncpack",
       *   args: ["lint"],
       *   globs: ["**\/package.json"],
       *   excludeGlobs: ["**\/fixtures/**"]
       *   }
       *
       * @example
       *   // shfmt - formats each shell file separately
       *   {
       *   scope: "per-file",
       *   app: "shfmt",
       *   args: ["-w", "{file}"],
       *   globs: ["**\/*.sh"]
       *   }
       *
       * @default "per-project"
       */
      scope: ToolScope;
    }

    /**
     * Scope defines the execution area and automatically determines the working directory
     */
    type ToolScope =
      | "per-file" // Run for each file in its directory
      | "per-project" // Run for each detected project in its directory
      | "repository"; // Run once from git root for the entire repository

    // ========================================
    // Main Config (ENHANCED)
    // ========================================
  }

  namespace BinManager {
    interface App {
      /**
       * Named archives to extract into the app's install directory. Archive names can be referenced
       * in Links to create symlinks. Archives are extracted before Files are written, allowing
       * Files to override. Valid for Bun, UV, Node, and Go apps (a Go app's archives carry its
       * module source — the source-blob form); using this field on a binary, JVM, or shell app is a
       * configuration error.
       */
      archives?: Record<string, ArchiveSpec>;
      binary?: AppConfigBinary;
      bun?: AppConfigBun;
      /**
       * Named isolated execution cache slots. `{toolCache}` selects the implicit `default` slot;
       * `{toolCache:name}` selects a declared name. The slots are siblings beneath the existing
       * checkout/app/install-identity cache parent. Names match `[a-z_]{1,255}`. Windows device
       * names and `default` are reserved; duplicates and unknown references are errors. Slots are
       * execution-only and do not affect installation or prepared identity. Declared named slots
       * are created before execution, including through source-mode shims; read-only resolution
       * never creates them.
       *
       * @example
       *   caches: ["providers"],
       *   runtimeEnv: { TF_PLUGIN_CACHE_DIR: "{toolCache:providers}" },
       */
      caches?: string[];
      /**
       * Managed apps required at run time, installed transitively even when lazy or optional. Each
       * entry is an app name, or an object that also names the role under which this app refers to
       * the dependency in `${APP_BIN:<alias>}` bindings. The alias defaults to the app name and
       * must be unique among this app's direct dependencies.
       *
       * @example
       *   dependsOn: ["shellcheck", { app: "jsonschema", as: "validator" }];
       */
      dependsOn?: AppDependency[];
      /**
       * Human-readable description of the app, shown in exec listing.
       */
      description?: string;
      /**
       * Custom environment variables for this app, applied to all app kinds (binary, bun, uv, node,
       * jvm, go, shell). Injected both at install time (bun/uv/node/go dependency install) and at
       * run time (every app type).
       *
       * Values support placeholder expansion (done in Go, never written into the committed config):
       *
       * - `${STORE}` → the shared datamitsu store path (cleaned by `datamitsu store clear`).
       * - `${APP_DIR}` → this app's install directory (per-app, config-hashed).
       * - `${APP_BIN:<name>}` is supported only in `runtimeEnv`, never in `env`.
       *
       * Precedence: any key already set by datamitsu or the runtime wins, so a user config can
       * never relocate the pnpm store, uv cache, GOPATH, etc.
       *
       * @example
       *   // Redirect playwright to download browsers into the datamitsu store
       *   env: {
       *     PLAYWRIGHT_BROWSERS_PATH: "${STORE}/.playwright/browsers";
       *   }
       */
      env?: Record<string, string>;
      /**
       * Static file contents to write into the app's install directory before the package manager
       * runs. Keys are filenames; values are file contents. Valid for Bun, UV, Node, and Go apps
       * (for a Go app these stage the module source — the source-blob form); using this field on a
       * binary, JVM, or shell app is a configuration error.
       *
       * Special handling for `pnpm-workspace.yaml` on Bun and Node apps: the entry is NOT written
       * verbatim. Instead, the installer parses it and shallow-merges it on top of the recommended
       * pnpm workspace security defaults, then writes the merged result. User keys override
       * defaults for the same top-level key. Use this to add `allowBuilds` for packages that need
       * build scripts (e.g., puppeteer) without losing the security defaults. See the Supply Chain
       * Security guide for the full default key list and rationale.
       *
       * @example
       *   // Allow puppeteer build scripts; defaults still apply
       *   files: {
       *   "pnpm-workspace.yaml": YAML.stringify({ allowBuilds: { puppeteer: true } }),
       *   }
       */
      files?: Record<string, string>;
      go?: AppConfigGo;
      jvm?: AppConfigJVM;
      /**
       * Defer installation: when true, the app is NOT installed during `datamitsu init` (even if it
       * declares links) and installs only on first `datamitsu exec`, when its `.datamitsu/` links
       * are also materialized. Use for user-invoked CLIs whose deps are heavy and not needed until
       * run (e.g. slidev). Apps consumed by hooks, tools, or generated configs must stay eager
       * (omit or false). Dependencies of selected apps are installed regardless of this flag.
       */
      lazy?: boolean;
      /**
       * Symlinks to create in .datamitsu/ directory, mapping link name to relative path in install
       * directory. Valid for Bun, UV, Node, and Go apps; using this field on a binary, JVM, or
       * shell app is a configuration error.
       */
      links?: Record<string, string>;
      node?: AppConfigNode;
      /**
       * Where a person reads about this app: its documentation, its repository, its package page. A
       * link for people — nothing downloads it, runs it or verifies it, and it never takes part in
       * an install. It must be an absolute `http`/`https` URL, checked for shape only: the URL is
       * never fetched.
       *
       * Leave it out and datamitsu derives one from what the app already declares, marking it
       * `officialUrlDerived` so a reader can tell the two apart:
       *
       * | Declaration                                   | Derived link                           |
       * | --------------------------------------------- | -------------------------------------- |
       * | `binary` whose download URLs are on one forge | that repository's page                 |
       * | `node`, `bun` with a package name             | `https://www.npmjs.com/package/<name>` |
       * | `uv` with a package name                      | `https://pypi.org/project/<name>/`     |
       * | `go` with a module path                       | `https://pkg.go.dev/<module>`          |
       * | `jvm` with a Maven Central JAR                | that artifact's Maven Central page     |
       * | `jvm` with a forge-hosted JAR                 | that repository's page                 |
       * | `shell`, or anything else                     | none                                   |
       *
       * The forges whose release paths name a repository unambiguously are github.com, gitlab.com,
       * codeberg.org and gitea.com. Platforms that point at different repositories derive nothing.
       * Set this field to point somewhere better — eslint at eslint.org, an internal tool at its
       * wiki — and it wins over the derived link.
       *
       * @example
       *   officialUrl: "https://eslint.org/docs/latest/";
       */
      officialUrl?: string;
      /**
       * One-time step that fills this app's prepared state after the app and its whole dependsOn
       * closure are installed. Run time exposes the result as `${APP_PREPARED}` (runtimeEnv). The
       * step is the app's own executable run directly, without a shell.
       */
      prepare?: AppPrepare;
      required?: boolean;
      /**
       * Execution-only env, outside install identity; keys must not overlap `env`. Supports
       * `${STORE}`, `${APP_DIR}`, and `${APP_BIN:<alias>}` for the exact executable of a dependency
       * in direct `dependsOn` (binary, uv, go, Node and Bun apps), and `${APP_PREPARED}` when
       * `prepare` is set. Native Node/Bun launchers preserve the managed runtime arguments and
       * environment. `{toolCache}` selects a writable cache scoped to the checkout, managed app
       * name and install identity. Created on execution, not read-only resolution; removed by
       * `cache clear`. Shell apps cannot use `{toolCache}`. Datamitsu/runtime-owned keys win.
       */
      runtimeEnv?: Record<string, string>;
      shell?: AppConfigShell;
      uv?: AppConfigUV;
      /**
       * Version check configuration for verify-all command. Absent: use default ["--version"] args.
       * { disabled: true }: skip version check. { args: ["version"] }: use custom args.
       */
      versionCheck?: AppVersionCheck;
    }

    interface AppConfigBinary {
      binaries: MapOfBinaries;
      /**
       * Version string for display purposes (e.g. from GitHub release tag).
       */
      version?: string;
    }

    interface AppConfigBun {
      /**
       * JavaScript entrypoint executed by Bun, relative to the app environment. Do not point this
       * at a `node_modules/.bin` shell shim.
       *
       * @example
       *   "node_modules/eslint/bin/eslint.js";
       */
      binPath: string;
      dependencies?: Record<string, string>;
      /**
       * Pnpm-lock.yaml content for reproducible installs. Required for all Bun apps. When prefixed
       * with "br:", the content is brotli-compressed and base64-encoded. Generate via: datamitsu
       * config lockfile <appName>
       */
      lockFile: string;
      packageName: string;
      runtime?: string;
      version: string;
    }

    interface AppConfigGo {
      /**
       * Lock file content for reproducible installs. Required for all Go apps. Validation fails if
       * omitted. Stores a JSON wrapper `{"mod":"<go.mod>","sum":"<go.sum>"}` so that `go build
       * -mod=readonly` fails on any go.sum mismatch (supply chain protection). When prefixed with
       * "br:", the content is brotli-compressed and base64-encoded. Generate via: datamitsu config
       * lockfile <appName>
       */
      lockFile: string;
      /**
       * Go package import path to build.
       *
       * @example
       *   "golang.org/x/vuln/cmd/govulncheck";
       */
      packageName: string;
      runtime?: string;
      /**
       * Module version to pin (Go module query).
       *
       * @example
       *   "v1.3.0";
       */
      version: string;
    }

    interface AppConfigJVM {
      /**
       * Canonical SHA-256 digest of the JAR: "sha256:<64 lowercase hex>".
       */
      jarHash: string;
      jarUrl: string;
      /**
       * Optional main class for JARs that aren't executable.
       */
      mainClass?: string;
      runtime?: string;
      version: string;
    }

    interface AppConfigNode {
      binPath: string;
      dependencies?: Record<string, string>;
      /**
       * Lock file content for reproducible installs. Required for all node apps. Validation fails
       * if omitted. When prefixed with "br:", the content is brotli-compressed and base64-encoded.
       * Plain text is also accepted for backward compatibility. Generate via: datamitsu config
       * lockfile <appName>
       */
      lockFile: string;
      packageName: string;
      runtime?: string;
      version: string;
    }

    interface AppConfigShell {
      args?: string[];
      name: string;
    }

    interface AppConfigUV {
      /**
       * Additional pinned Python requirements installed with the primary package. Names must be
       * distinct after Python package-name normalization. Regenerate lockFile after any change; the
       * requirements participate in the app installation identity.
       */
      dependencies?: Record<string, string>;
      /**
       * Lock file content for reproducible installs. Required for all UV apps. Validation fails if
       * omitted. When prefixed with "br:", the content is brotli-compressed and base64-encoded.
       * Plain text is also accepted for backward compatibility. Generate via: datamitsu config
       * lockfile <appName>
       */
      lockFile: string;
      packageName: string;
      /**
       * Python version constraint for pyproject.toml requires-python field. If not set, defaults to
       * ">=3.12".
       *
       * @example
       *   ">=3.10";
       */
      requiresPython?: string;
      runtime?: string;
      version: string;
    }

    /**
     * An edge of `dependsOn`: an app name, or an object that also names the role under which this
     * app refers to the dependency in `${APP_BIN:<alias>}` bindings.
     */
    type AppDependency =
      | string
      | {
          /**
           * App name in `apps`.
           */
          app: string;
          /**
           * Alias for bindings. Default: `app`. Unique among this app's direct edges
           * (case-insensitive).
           */
          as?: string;
        };

    /**
     * One-time step that fills this app's prepared state.
     */
    interface AppPrepare {
      /**
       * Arguments of the step. Supports `${APP_PREPARED}` (the directory the step fills),
       * `${APP_DIR}` (this app's install directory) and `${APP_BIN:<alias>}` (a direct dependency).
       * Rejected: `${STORE}` and every tool placeholder ({root}, {cwd}, {file}, {files}, {target},
       * {toolCache}) — the prepared state is shared by every project. May be empty.
       */
      args: string[];
      /**
       * Another executable of this app's own installation to run instead of the app's main command,
       * relative to the install directory. Node, bun and uv apps, and binary apps with extractDir.
       * Default: the app itself.
       */
      binPath?: string;
      /**
       * Environment for the step only; same placeholders as `args`. `PATH` and the temporary
       * directories (TMPDIR, TEMP, TMP, XDG_CACHE_HOME, XDG_DATA_HOME, XDG_STATE_HOME) are owned by
       * datamitsu during the step and rejected here.
       */
      env?: Record<string, string>;
      /**
       * Whether the step needs the network. Required: under DATAMITSU_OFFLINE an unprepared step
       * that needs it is refused before the process starts.
       */
      network: boolean;
      /**
       * What the step finds on PATH. "declared" (default): the runtime's own directories and the
       * binaries of this app's dependsOn closure only. "inherit": additionally the inherited host
       * PATH.
       */
      path?: "declared" | "inherit";
    }

    interface AppVersionCheck {
      /**
       * Custom arguments for version check. Defaults to ["--version"] if absent.
       */
      args?: string[];
      /**
       * Skip version check for this app.
       */
      disabled?: boolean;
    }

    /**
     * Archive specification for bundling directory trees with apps. Supports inline
     * (brotli-compressed tar) and external (URL) formats. Archives are extracted before Files are
     * written, allowing Files to override.
     */
    interface ArchiveSpec {
      /**
       * Archive format (tar-based only)
       */
      format?: "tar" | "tar.bz2" | "tar.gz" | "tar.xz" | "tar.zst";

      /**
       * Canonical SHA-256 digest ("sha256:<64 lowercase hex>"). Required for external archives per
       * security policy.
       */
      hash?: string;

      /**
       * Inline archive: brotli-compressed tar + base64 with "tar.br:" prefix. Maximum decompressed
       * size: 50 MiB.
       *
       * @example
       *   "tar.br:GxsAACBdU6xBxGN0YXIg...";
       */
      inline?: string;

      /**
       * External archive URL (requires hash and format). Downloaded and SHA-256 verified before
       * extraction.
       */
      url?: string;
    }

    interface BinaryOsArchInfo {
      /**
       * Host-scoped credential reference; the token value is never stored in configuration.
       */
      auth?: {
        accept?: "application/octet-stream";
        header: "Authorization" | "PRIVATE-TOKEN";
        origin: string;
        scheme?: "Bearer" | "token";
        tokenEnv: string;
      };
      /**
       * Path of the binary inside the archive, such as "tool-1.2.3/bin/tool". With `extractDir` it
       * is the command inside the extracted directory, and required.
       */
      binaryPath?: string;
      contentType: BinContentType;
      /**
       * When true, extracts the entire archive to a directory instead of a single binary: for
       * runtimes like JDK that need the full directory tree (bin/, lib/, etc.), and for tools like
       * protoc that read files beside their binary (include/). What runs is `binaryPath` inside
       * that directory; the contentType must be a tar or zip archive.
       */
      extractDir?: boolean;

      /**
       * Canonical SHA-256 digest of the artifact: "sha256:<64 lowercase hex>".
       */
      hash: string;
      url: string;
    }

    type BinContentType =
      | "binary"
      | "bz2"
      | "gz"
      | "tar"
      | "tar.bz2"
      | "tar.gz"
      | "tar.xz"
      | "tar.zst"
      | "xz"
      | "zip"
      | "zst";

    interface Bundle {
      /**
       * Named archives to extract into the bundle's install directory. Supports inline
       * (brotli-compressed tar) and external (URL with hash) formats.
       */
      archives?: Record<string, ArchiveSpec>;

      /**
       * Static file contents to write into the bundle's install directory.
       */
      files?: Record<string, string>;

      /**
       * Symlinks to create in .datamitsu/ directory, mapping link name to relative path in install
       * directory. Values can point to files or directories within the bundle. Use "." to link the
       * entire bundle directory.
       */
      links?: Record<string, string>;

      /**
       * Version string for cache invalidation. Changing this produces a new hash directory.
       */
      version?: string;
    }

    type LibcType = "glibc" | "musl" | "unknown";

    type MapOfApps = Record<string, App>;

    type MapOfBinaries = Partial<
      Record<
        SysList.OsType,
        Partial<Record<SysList.ArchType, Partial<Record<LibcType, BinaryOsArchInfo>>>>
      >
    >;

    type MapOfBundles = Record<string, Bundle>;

    type MapOfRuntimes = Record<string, RuntimeConfig>;

    interface PythonDownload {
      arch: PythonDownloadArch;
      build: string;
      hash: string;
      libc: string;
      major: number;
      minor: number;
      name: "cpython";
      os: string;
      patch: number;
      prerelease: string;
      url: string;
      variant: string;
    }

    interface PythonDownloadArch {
      family: string;
      variant: string;
    }

    interface RuntimeConfig {
      /**
       * Bun-specific runtime configuration (bunVersion, pnpmRuntime). Required when kind is "bun".
       * The referenced pnpm runtime installs dependencies while Bun executes the installed app and
       * the `node` of lifecycle scripts.
       */
      bun?: RuntimeConfigBun;
      /**
       * Go-specific runtime configuration (goVersion). Required when kind is "go".
       */
      go?: RuntimeConfigGo;
      /**
       * JVM-specific runtime configuration (javaVersion). Required when kind is "jvm".
       */
      jvm?: RuntimeConfigJVM;
      kind: RuntimeKind;
      managed?: RuntimeConfigManaged;
      mode: RuntimeMode;
      /**
       * Node-specific runtime configuration (nodeVersion, pnpmRuntime). Required when kind is
       * "node". Node is acquired as a direct, hash-pinned archive (url + hash), like the jvm
       * runtime.
       */
      node?: RuntimeConfigNode;
      /**
       * Pnpm-specific runtime configuration (pnpmVersion). Required when kind is "pnpm". pnpm 12 is
       * a native binary, so it is acquired like any runtime (per-platform `managed.binaries`, each
       * SHA-256-pinned) and referenced by Node and Bun runtimes through `pnpmRuntime`. No app runs
       * on it.
       */
      pnpm?: RuntimeConfigPNPM;
      system?: RuntimeConfigSystem;
      /**
       * UV-specific runtime configuration (pythonVersion). Optional when kind is "uv".
       */
      uv?: RuntimeConfigUV;
    }

    interface RuntimeConfigBun {
      bunVersion: string;
      /**
       * Name of the runtime of kind "pnpm" that installs this runtime's apps.
       *
       * @example
       *   "pnpm";
       */
      pnpmRuntime: string;
    }

    interface RuntimeConfigGo {
      /**
       * Go SDK version to build with.
       *
       * @example
       *   "1.22.3";
       */
      goVersion: string;
    }

    interface RuntimeConfigJVM {
      javaVersion: string;
    }

    interface RuntimeConfigManaged {
      binaries: MapOfBinaries;
    }

    interface RuntimeConfigNode {
      nodeVersion: string;
      /**
       * Name of the runtime of kind "pnpm" that installs this runtime's apps.
       *
       * @example
       *   "pnpm";
       */
      pnpmRuntime: string;
    }

    interface RuntimeConfigPNPM {
      /**
       * Pinned pnpm version. Optional in system mode, where it only feeds cache invalidation.
       *
       * @example
       *   "12.3.4";
       */
      pnpmVersion?: string;
    }

    interface RuntimeConfigSystem {
      command: string;
      /**
       * Optional version string for manual cache invalidation when system runtime version changes.
       */
      systemVersion?: string;
    }

    interface RuntimeConfigUV {
      pythonDownloads?: Record<string, PythonDownload>;
      pythonVersion?: string;
    }

    type RuntimeKind = "bun" | "go" | "jvm" | "node" | "pnpm" | "uv";

    type RuntimeMode = "managed" | "system";
  }

  /**
   * `facts().ci`: which CI runs the job, and the identifiers of the change it builds.
   */
  interface CIFacts {
    /**
     * The branch a pull or merge request targets, when the vendor says; empty otherwise.
     */
    baseRef: string;

    /**
     * Whether any CI was detected: a vendor's own marker, or `CI` set to anything but `false` or
     * `0`.
     */
    isCI: boolean;

    /**
     * Whether the job builds a pull or merge request.
     */
    isPR: boolean;

    /**
     * The pull or merge request number, when the vendor says; empty otherwise.
     */
    prNumber: string;

    /**
     * The ref the job builds, as the vendor names it (`refs/pull/42/merge`, `main`).
     */
    ref: string;

    /**
     * The commit the job builds; on a GitHub pull request, the merge commit.
     */
    sha: string;

    /**
     * The CI, from its own variables; `generic` when only `CI` is set, empty outside CI. Gitea and
     * Forgejo read as `gitea` although they set `GITHUB_ACTIONS` too.
     */
    vendor:
      | ""
      | "azure"
      | "bitbucket"
      | "buildkite"
      | "circleci"
      | "generic"
      | "gitea"
      | "github"
      | "gitlab"
      | "jenkins"
      | "teamcity";
  }

  /**
   * Facts about the project environment. Collected automatically on engine initialization.
   *
   * Path-related fields have been removed. Use template placeholders in tool operation args
   * instead: - `{cwd}` - current working directory - `{root}` - git repository root (or cwd if not
   * in git) - `{toolCache}` - per-project, per-tool cache directory
   * (cache/{projectPath}/{toolName}/)
   */
  interface Facts {
    /**
     * CPU architecture (amd64, arm64, aarch64)
     */
    arch: SysList.ArchType;

    /**
     * Command to run this binary: the --binary-command flag (wrappers inject it), then
     * DATAMITSU_BINARY_COMMAND, then the launcher marker `datamitsu init` wrote to
     * .datamitsu/launcher.json (how this repository's init was invoked), then `datamitsu` if PATH
     * resolves it to the running executable, otherwise the binary's absolute path. Useful for npm
     * package wrappers and for hook commands that must invoke datamitsu the way the project
     * installed it
     */
    binaryCommand: string;

    /**
     * Absolute path to the currently running binary
     */
    binaryPath: string;

    /**
     * The continuous-integration system the process runs under, detected from the variables each
     * vendor sets for its jobs. Every field is empty or false outside CI. It is read from the same
     * environment as `env`, so the config-evaluation cache already tells two values apart.
     *
     * @example
     *   skip: !facts().ci.isCI;
     */
    ci: CIFacts;

    /**
     * The process environment available to configuration code, except observation-only datamitsu
     * variables (`DATAMITSU_TRACE`, `DATAMITSU_TRACE_DIR`, and `DATAMITSU_CONFIG_CACHE`). The
     * config-evaluation cache hashes this same observable environment, so branching on a value
     * cannot reuse a result produced under a different value.
     *
     * @example
     *   { "CI": "true", "NODE_OPTIONS": "--max-old-space-size=4096" }
     */
    env: Record<string, string>;

    /**
     * Whether we're inside a git repository
     */
    isInGitRepo: boolean;

    /**
     * Whether we're in a subdirectory of git root (potential monorepo)
     */
    isMonorepo: boolean;

    /**
     * Libc implementation on the host system. "glibc" or "musl" on Linux, "unknown" on non-Linux
     * systems.
     */
    libc: "glibc" | "musl" | "unknown";

    /**
     * Operating system (darwin, linux, windows, freebsd, openbsd)
     */
    os: SysList.OsType;

    /**
     * Package name from ldflags
     */
    packageName: string;

    /**
     * Running build's version string, verbatim: a release tag, "dev" for a plain `go build`, or
     * "0.0.0-unstable.*" for a prerelease. Diagnostics only: declare a minimum core with
     * getMinVersion(), which is enforced for stable releases.
     */
    version: string;
  }

  /**
   * Function that returns Facts object Facts are collected once during engine initialization
   */
  const facts: () => Facts;

  interface IgnoreStringifyOptions {
    blankLinesBetweenGroups?: boolean;
    groupOrder?: string[];
    lineEnding?: "crlf" | "lf";
  }

  interface INIStringifyOptions {
    align?: boolean;
    blankLinesBetweenSections?: boolean;
    defaultHeader?: boolean;
    delimiter?: ":" | "=";
    indent?: string;
    lineEnding?: "crlf" | "lf";
    spaceAroundDelimiter?: boolean;
  }

  interface JSON {
    stringify(value: any, options: JSONStringifyOptions): string;
  }

  interface JSONStringifyOptions {
    indent?: number | string;
  }

  interface TOMLStringifyOptions {
    indent?: string;
    indentTables?: boolean;
    inlineTables?: boolean;
    multilineArrays?: boolean;
    quoteStyle?: "double" | "single";
  }

  interface YAMLStringifyOptions {
    flow?: boolean;
    indent?: number;
    indentSequence?: boolean;
    literalStyleIfMultiline?: boolean;
    quoteStyle?: "double" | "single";
  }

  /**
   * YAML parser and stringifier
   */
  namespace YAML {
    /**
     * Parse YAML string to JavaScript object
     *
     * @param text - YAML string to parse
     * @returns Parsed object
     * @throws Error if YAML is invalid
     */
    function parse(text: string): any;

    /**
     * Convert JavaScript object to YAML string
     *
     * @param value - Object to stringify
     * @returns YAML string
     * @throws Error if object cannot be serialized
     */
    function stringify(value: any, options?: YAMLStringifyOptions): string;
  }

  /**
   * TOML parser and stringifier
   */
  namespace TOML {
    /**
     * Parse TOML string to JavaScript object
     *
     * @param text - TOML string to parse
     * @returns Parsed object
     * @throws Error if TOML is invalid
     */
    function parse(text: string): any;

    /**
     * Convert JavaScript object to TOML string
     *
     * @param value - Object to stringify
     * @returns TOML string
     * @throws Error if object cannot be serialized
     */
    function stringify(value: any, options?: TOMLStringifyOptions): string;
  }

  /**
   * INI parser and stringifier
   */
  namespace INI {
    /**
     * INI section structure
     */
    type Section = Record<string, string>;

    /**
     * INI section entry with name and properties
     */
    interface SectionEntry {
      name: string;
      properties: Section;
    }

    /**
     * Parse INI string to array of sections
     *
     * @example
     *   const ini = INI.parse(`
     * [database]
     * host = localhost
     * port = 5432
     * [*.py]
     * indent_size = 4
     * [*.py]
     * indent_size = 2
     * `);
     *   // Returns: [
     *   //   { name: "database", properties: { host: "localhost", port: "5432" } },
     *   //   { name: "*.py", properties: { indent_size: "4" } },
     *   //   { name: "*.py", properties: { indent_size: "2" } }
     *   // ]
     *
     * @param text - INI string to parse
     * @returns Array of sections (preserves order and allows duplicate section names)
     * @throws Error if INI is invalid
     */
    function parse(text: string): Array<SectionEntry>;

    /**
     * Convert array of sections to INI string
     *
     * @example
     *   const sections = [
     *     { name: "database", properties: { host: "localhost", port: "5432" } },
     *     { name: "*.py", properties: { indent_size: "2" } },
     *   ];
     *   console.log(INI.stringify(sections));
     *
     * @param sections - Array of section entries
     * @returns INI string
     * @throws Error if object cannot be serialized
     */
    function stringify(sections: Array<SectionEntry>, options?: INIStringifyOptions): string;

    /**
     * Convert array of sections to a record, merging sections with the same name
     *
     * @example
     *   const sections = INI.parse(`
     * [*.py]
     * indent_size = 4
     * [*.py]
     * indent_size = 2
     * `);
     *   const record = INI.toRecord(sections);
     *   // Returns: { "*.py": { indent_size: "2" } }
     *   // Later values override earlier ones for the same section name
     *
     * @param sections - Array of section entries from INI.parse
     * @returns Record mapping section names to their merged properties
     */
    function toRecord(sections: Array<SectionEntry>): Record<string, Section>;
  }
}

export {};
