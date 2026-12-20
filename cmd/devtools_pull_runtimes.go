package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/detector"
	"github.com/datamitsu/datamitsu/internal/digest"
	"github.com/datamitsu/datamitsu/internal/exitcode"
	"github.com/datamitsu/datamitsu/internal/github"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/datamitsu/datamitsu/internal/jsonsort"
	"github.com/datamitsu/datamitsu/internal/nodekeys"
	"github.com/datamitsu/datamitsu/internal/registry"
	"github.com/datamitsu/datamitsu/internal/runtimeconfig"
	"github.com/datamitsu/datamitsu/internal/syslist"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/spf13/cobra"
)

var (
	pullRuntimesUpdateFlag  bool
	pullRuntimesDryRunFlag  bool
	pullRuntimesRuntimeFlag string
	pullRuntimesMinAge      *int
)

var validRuntimeNames = []string{"bun", "uv", "jvm", "node", "go", "pnpm"}

// defaultPNPMRuntimeName is the runtime pull-runtimes writes pnpm under and
// points the Node and Bun runtimes at.
const defaultPNPMRuntimeName = "pnpm"

func init() {
	devtoolsCmd.AddCommand(pullRuntimesCmd)
	pullRuntimesCmd.Flags().BoolVar(&pullRuntimesUpdateFlag, "update", false,
		"Fetch latest versions from upstream before updating")
	pullRuntimesCmd.Flags().BoolVar(&pullRuntimesDryRunFlag, "dry-run", false,
		"Show what would be updated without writing files")
	pullRuntimesCmd.Flags().StringVar(&pullRuntimesRuntimeFlag, "runtime", "",
		"Update only the specified runtime (bun, uv, jvm, node, go, or pnpm)")
	pullRuntimesMinAge = addMinAgeFlag(pullRuntimesCmd)
}

var pullRuntimesCmd = &cobra.Command{
	Aliases:                    nil,
	SuggestFor:                 nil,
	GroupID:                    "",
	Example:                    "",
	ValidArgs:                  nil,
	ValidArgsFunction:          nil,
	ArgAliases:                 nil,
	BashCompletionFunction:     "",
	Deprecated:                 "",
	Annotations:                nil,
	Version:                    "",
	PersistentPreRun:           nil,
	PersistentPreRunE:          nil,
	PreRun:                     nil,
	PreRunE:                    nil,
	Run:                        nil,
	PostRun:                    nil,
	PostRunE:                   nil,
	PersistentPostRun:          nil,
	PersistentPostRunE:         nil,
	FParseErrWhitelist:         cobra.FParseErrWhitelist{UnknownFlags: false, UnknownFlagsHandling: 0},
	CompletionOptions:          cobra.CompletionOptions{DisableDefaultCmd: false, DisableNoDescFlag: false, DisableDescriptions: false, HiddenDefaultCmd: false, DefaultShellCompDirective: nil},
	TraverseChildren:           false,
	Hidden:                     false,
	SilenceErrors:              false,
	SilenceUsage:               false,
	DisableFlagParsing:         false,
	DisableAutoGenTag:          false,
	DisableFlagsInUseLine:      false,
	DisableSuggestions:         false,
	SuggestionsMinimumDistance: 0,
	Use:                        "pull-runtimes <file>",
	Short:                      "Pull runtime configurations from upstream releases",
	Long: `Pull runtime configurations (Bun, UV, JVM, Node, Go, pnpm) with latest versions from upstream.

Fetches latest releases from GitHub, computes SHA-256 hashes, and writes
the result to the specified file. The Node runtime is pulled as a direct
archive (url + hash) from nodejs.org (glibc/darwin/windows, GPG-verified) and
unofficial-builds.nodejs.org (musl, unsigned). The Go runtime is pulled as a
direct archive from go.dev/dl with its published SHA-256 (HTTPS, no GPG).
The pnpm runtime, which the Node and Bun runtimes install their apps with,
takes its version from npm (so the minimum release age applies) and its
archives from the matching pnpm/pnpm GitHub release.

Requires --update flag to fetch releases (safety guard).
With --runtime: updates only the specified runtime (bun, uv, jvm, node, go, or pnpm)
With --dry-run: shows what would be updated without writing

Example:
  datamitsu devtools pull-runtimes --update config/src/runtimes.json
  datamitsu devtools pull-runtimes --update --runtime bun config/src/runtimes.json
  datamitsu devtools pull-runtimes --update --runtime uv config/src/runtimes.json
  datamitsu devtools pull-runtimes --update --runtime node config/src/runtimes.json
  datamitsu devtools pull-runtimes --update --runtime go config/src/runtimes.json
  datamitsu devtools pull-runtimes --update --runtime pnpm config/src/runtimes.json
  datamitsu devtools pull-runtimes --update --dry-run config/src/runtimes.json`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: runPullRuntimes,
}

type runtimePullResult struct {
	name       string
	oldVersion string
	newVersion string
	updated    bool
	err        error
}

func runPullRuntimes(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	if !pullRuntimesUpdateFlag {
		return exitcode.UsageError{Err: errors.New("--update flag is required to fetch releases from upstream")}
	}

	runtimeFilter := pullRuntimesRuntimeFlag
	if runtimeFilter != "" {
		if !isValidRuntime(runtimeFilter) {
			return exitcode.UsageErrorf("invalid runtime %q: must be one of %s", runtimeFilter, strings.Join(validRuntimeNames, ", "))
		}
	}

	outputPath := args[0]

	// Resolve the effective minimum release age from runtime config + flag.
	// Age filtering applies to specific-version sources (GitHub binary releases,
	// Node.js distribution index, npm pnpm) but NOT to major-version-line lookups (endoflife.date, adoptium).
	eff, err := runtimeconfig.Get()
	if err != nil {
		return fmt.Errorf("failed to read runtime config: %w", err)
	}
	minAge := resolveMinAge(*pullRuntimesMinAge, eff)
	fmt.Printf("Minimum release age: %s\n", minAgeBanner(minAge))
	enableRetryNotices()

	existing, err := readRuntimesJSON(outputPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to read existing %s: %w", outputPath, err)
		}
		existing = make(RuntimesJSON)
	}

	runtimes := make(RuntimesJSON)
	maps.Copy(runtimes, existing)

	runtimesToUpdate := runtimesToPull(runtimeFilter)

	// Every runtime is attempted. One whose entry changes is saved before the
	// next starts, so a later failure or an interrupted run costs nothing
	// already pulled; one that fails keeps its previous entry.
	var results []runtimePullResult
	saved := false
	for i, name := range runtimesToUpdate {
		fmt.Printf("\n=== Updating %s [%d/%d] ===\n", name, i+1, len(runtimesToUpdate))

		result := runtimePullResult{oldVersion: "", newVersion: "", updated: false, err: nil, name: name}
		old := runtimes[name]
		runtimeJSON, err := pullOneRuntime(ctx, name, minAge)
		if err == nil {
			preservePNPMRuntimeRef(old, runtimeJSON)
			err = validatePNPMRuntimeRef(runtimes, name, runtimeJSON)
		}
		if err != nil {
			result.err = err
			fmt.Fprintf(os.Stderr, "✗ %s: %v\n", name, err)
			results = append(results, result)
			continue
		}

		result.oldVersion = runtimeVersion(old)
		result.newVersion = runtimeVersion(runtimeJSON)
		result.updated = result.oldVersion != result.newVersion
		results = append(results, result)
		if reflect.DeepEqual(old, runtimeJSON) {
			continue
		}
		runtimes[name] = runtimeJSON

		if pullRuntimesDryRunFlag {
			continue
		}
		fmt.Printf("Saving %s...\n", outputPath)
		if err := writeRuntimesJSON(outputPath, runtimes); err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: save: %v\n", name, err)
			fmt.Fprintf(os.Stderr, "The run stopped at %s; the runtimes after it were not attempted.\n", name)
			return fmt.Errorf("failed to write %s after %s: %w", outputPath, name, err)
		}
		saved = true
	}

	printPullSummary(results)

	switch {
	case pullRuntimesDryRunFlag:
		fmt.Printf("\nDry run - no files written\n")
	case saved:
		fmt.Printf("\nWritten to %s\n", outputPath)
	default:
		fmt.Printf("\nNothing changed in %s\n", outputPath)
	}

	return reportFailedRuntimes(outputPath, results)
}

// pullOneRuntime is the injectable seam that pulls one runtime's entry; tests
// replace it to drive runPullRuntimes without network.
var pullOneRuntime = pullRuntime

// pullRuntime fetches the named runtime from upstream and builds its entry.
func pullRuntime(ctx context.Context, name string, minAge int) (*RuntimeJSON, error) {
	switch name {
	case "bun":
		data, binaries, err := pullBunRuntime(ctx, minAge)
		return runtimeEntry(data, binaries, err, buildBunRuntimeJSON)
	case "uv":
		data, binaries, err := pullUVRuntime(ctx, minAge)
		return runtimeEntry(data, binaries, err, buildUVRuntimeJSON)
	case "jvm":
		data, binaries, err := pullJVMRuntime(ctx, minAge)
		return runtimeEntry(data, binaries, err, buildJVMRuntimeJSON)
	case "node":
		data, binaries, err := pullNodeRuntime(ctx, minAge)
		return runtimeEntry(data, binaries, err, buildNodeRuntimeJSON)
	case "go":
		data, binaries, err := pullGoRuntime(ctx)
		return runtimeEntry(data, binaries, err, buildGoRuntimeJSON)
	case "pnpm":
		data, binaries, err := pullPNPMRuntime(ctx, minAge)
		return runtimeEntry(data, binaries, err, buildPNPMRuntimeJSON)
	}
	return nil, fmt.Errorf("unknown runtime %q", name)
}

// runtimeEntry builds the entry of a runtime that was pulled, or passes on
// the error of one that was not.
func runtimeEntry[D any](data D, binaries binmanager.MapOfBinaries, err error, build func(D, binmanager.MapOfBinaries) *RuntimeJSON) (*RuntimeJSON, error) {
	if err != nil {
		return nil, err
	}
	return build(data, binaries), nil
}

// runtimesToPull is the list a run works through: the one runtime asked for,
// or pnpm and then every other runtime in alphabetical order, so two runs read
// the same way and a counter says how far along the run is. pnpm leads because
// the Node and Bun entries name it, and an entry is saved only once the
// runtime it names is in the file.
func runtimesToPull(filter string) []string {
	if filter != "" {
		return []string{filter}
	}
	rest := slices.DeleteFunc(slices.Clone(validRuntimeNames), func(name string) bool { return name == defaultPNPMRuntimeName })
	return append([]string{defaultPNPMRuntimeName}, slices.Sorted(slices.Values(rest))...)
}

func isValidRuntime(name string) bool {
	return slices.Contains(validRuntimeNames, name)
}

// preservePNPMRuntimeRef keeps the pnpm runtime an existing Node or Bun entry
// already names. A filtered `--runtime node` pull rewrites that entry alone, so
// resetting its reference to the default name would point a config whose pnpm
// runtime is named something else at a runtime that is not there.
func preservePNPMRuntimeRef(existing, updated *RuntimeJSON) {
	if existing == nil || updated == nil {
		return
	}
	if existing.Node != nil && updated.Node != nil && existing.Node.PNPMRuntime != "" {
		updated.Node.PNPMRuntime = existing.Node.PNPMRuntime
	}
	if existing.Bun != nil && updated.Bun != nil && existing.Bun.PNPMRuntime != "" {
		updated.Bun.PNPMRuntime = existing.Bun.PNPMRuntime
	}
}

// validatePNPMRuntimeRef refuses to record a Node or Bun entry that names a
// pnpm runtime the file does not define: every later config load would fail
// validation, and a filtered pull into a file without a pnpm entry is the easy
// way to produce one. The runtime then fails and keeps its previous entry.
func validatePNPMRuntimeRef(runtimes RuntimesJSON, name string, entry *RuntimeJSON) error {
	var ref string
	switch {
	case entry.Node != nil:
		ref = entry.Node.PNPMRuntime
	case entry.Bun != nil:
		ref = entry.Bun.PNPMRuntime
	}
	if ref == "" {
		return nil
	}
	target, ok := runtimes[ref]
	if !ok || target == nil {
		return fmt.Errorf("runtime %q names pnpm runtime %q, which this file does not define; pull it too (--runtime pnpm, or drop --runtime to update every runtime)", name, ref)
	}
	if target.Kind != "pnpm" {
		return fmt.Errorf("runtime %q names pnpm runtime %q, which is kind %q", name, ref, target.Kind)
	}
	return nil
}

func runtimeVersion(r *RuntimeJSON) string {
	if r == nil {
		return ""
	}
	var parts []string
	if r.UV != nil {
		parts = append(parts, "python="+r.UV.PythonVersion)
	}
	if r.Bun != nil {
		parts = append(parts, "bun="+r.Bun.BunVersion)
	}
	if r.JVM != nil {
		parts = append(parts, "java="+r.JVM.JavaVersion)
	}
	if r.Node != nil {
		parts = append(parts, "node="+r.Node.NodeVersion)
	}
	if r.Go != nil {
		parts = append(parts, "go="+r.Go.GoVersion)
	}
	if r.PNPM != nil {
		parts = append(parts, "pnpm="+r.PNPM.PNPMVersion)
	}
	if r.Managed != nil {
		binCount := 0
		for _, archMap := range r.Managed.Binaries {
			for _, libcMap := range archMap {
				binCount += len(libcMap)
			}
		}
		parts = append(parts, fmt.Sprintf("binaries=%d", binCount))
	}
	return strings.Join(parts, ",")
}

// reportFailedRuntimes lists every runtime that failed with its error and
// returns an error naming them, so the command exits non-zero. Each failed
// runtime keeps its previous entry; the ones that succeeded are already saved.
func reportFailedRuntimes(outputPath string, results []runtimePullResult) error {
	var failed []runtimePullResult
	rateLimited := false
	for _, r := range results {
		if r.err != nil {
			failed = append(failed, r)
			rateLimited = rateLimited || isRateLimited(r.err)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	fmt.Fprintf(os.Stderr, "\n✗ %d of %d runtimes failed and are left as they were in %s:\n", len(failed), len(results), outputPath)
	names := make([]string, 0, len(failed))
	for _, r := range failed {
		fmt.Fprintf(os.Stderr, "  %s: %v\n", r.name, r.err)
		names = append(names, r.name)
	}
	if rateLimited {
		fmt.Fprintf(os.Stderr, "Hint: set GITHUB_TOKEN to raise the GitHub API rate limit, then run the command again.\n")
	}
	return fmt.Errorf("%d of %d runtimes failed: %s", len(failed), len(results), strings.Join(names, ", "))
}

func printPullSummary(results []runtimePullResult) {
	fmt.Printf("\n--- Summary ---\n")
	for _, r := range results {
		switch {
		case r.err != nil:
			fmt.Printf("  %s: FAILED (%v)\n", r.name, r.err)
		case r.updated:
			if r.oldVersion != "" {
				fmt.Printf("  %s: updated (%s -> %s)\n", r.name, r.oldVersion, r.newVersion)
			} else {
				fmt.Printf("  %s: added (%s)\n", r.name, r.newVersion)
			}
		default:
			fmt.Printf("  %s: unchanged\n", r.name)
		}
	}
}

func readRuntimesJSON(path string) (RuntimesJSON, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var runtimes RuntimesJSON
	if err := json.Unmarshal(data, &runtimes); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return runtimes, nil
}

// RuntimeJSON represents a single runtime entry in the JSON output.
type RuntimeJSON struct {
	Kind    string              `json:"kind"`
	Mode    string              `json:"mode"`
	Managed *RuntimeManagedJSON `json:"managed,omitempty"`
	Bun     *BunConfigJSON      `json:"bun,omitempty"`
	UV      *UVConfigJSON       `json:"uv,omitempty"`
	JVM     *JVMConfigJSON      `json:"jvm,omitempty"`
	Node    *NodeConfigJSON     `json:"node,omitempty"`
	Go      *GoConfigJSON       `json:"go,omitempty"`
	PNPM    *PNPMConfigJSON     `json:"pnpm,omitempty"`
}

// BunConfigJSON holds Bun-specific configuration in the JSON output.
type BunConfigJSON struct {
	BunVersion  string `json:"bunVersion"`
	PNPMRuntime string `json:"pnpmRuntime"`
}

// RuntimeManagedJSON holds the managed binary configuration for a runtime.
type RuntimeManagedJSON struct {
	Binaries binmanager.MapOfBinaries `json:"binaries"`
}

// UVConfigJSON holds UV-specific configuration in the JSON output.
type UVConfigJSON struct {
	PythonVersion   string                           `json:"pythonVersion"`
	PythonDownloads map[string]config.PythonDownload `json:"pythonDownloads,omitempty"`
}

// JVMConfigJSON holds JVM-specific configuration in the JSON output.
type JVMConfigJSON struct {
	JavaVersion string `json:"javaVersion"`
}

// NodeConfigJSON holds Node-specific configuration in the JSON output.
type NodeConfigJSON struct {
	NodeVersion string `json:"nodeVersion"`
	PNPMRuntime string `json:"pnpmRuntime"`
}

// PNPMConfigJSON holds pnpm-specific configuration in the JSON output.
type PNPMConfigJSON struct {
	PNPMVersion string `json:"pnpmVersion"`
}

// GoConfigJSON holds Go-specific configuration in the JSON output.
type GoConfigJSON struct {
	GoVersion string `json:"goVersion"`
}

// RuntimesJSON is the top-level structure for runtimes.json.
type RuntimesJSON map[string]*RuntimeJSON

// writeRuntimesJSON marshals the runtimes map to JSON with 2-space indentation
// and writes it atomically (temp file + rename) to the given path.
func writeRuntimesJSON(path string, runtimes RuntimesJSON) error {
	data, err := jsonsort.MarshalIndent(runtimes, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling runtimes JSON: %w", err)
	}
	data = append(data, '\n')

	tmpFile, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("writing temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("closing temp file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("renaming temp file: %w", err)
	}
	return nil
}

// buildUVRuntimeJSON constructs a RuntimeJSON from UV updater results.
func buildUVRuntimeJSON(data *UVRuntimeData, binaries binmanager.MapOfBinaries) *RuntimeJSON {
	return &RuntimeJSON{
		Bun:  nil,
		JVM:  nil,
		Node: nil,
		Go:   nil,
		PNPM: nil,
		Kind: "uv",
		Mode: "managed",
		Managed: &RuntimeManagedJSON{
			Binaries: binaries,
		},
		UV: &UVConfigJSON{
			PythonVersion:   data.PythonVersion,
			PythonDownloads: data.PythonDownloads,
		},
	}
}

// buildBunRuntimeJSON constructs a RuntimeJSON from Bun updater results.
func buildBunRuntimeJSON(data *BunRuntimeData, binaries binmanager.MapOfBinaries) *RuntimeJSON {
	return &RuntimeJSON{
		UV:   nil,
		JVM:  nil,
		Node: nil,
		Go:   nil,
		PNPM: nil,
		Kind: "bun",
		Mode: "managed",
		Managed: &RuntimeManagedJSON{
			Binaries: binaries,
		},
		Bun: &BunConfigJSON{
			BunVersion:  data.BunVersion,
			PNPMRuntime: defaultPNPMRuntimeName,
		},
	}
}

// buildJVMRuntimeJSON constructs a RuntimeJSON from JVM updater results.
func buildJVMRuntimeJSON(data *JVMRuntimeData, binaries binmanager.MapOfBinaries) *RuntimeJSON {
	return &RuntimeJSON{
		Bun:  nil,
		UV:   nil,
		Node: nil,
		Go:   nil,
		PNPM: nil,
		Kind: "jvm",
		Mode: "managed",
		Managed: &RuntimeManagedJSON{
			Binaries: binaries,
		},
		JVM: &JVMConfigJSON{
			JavaVersion: data.JavaVersion,
		},
	}
}

// buildNodeRuntimeJSON constructs a RuntimeJSON from Node updater results.
func buildNodeRuntimeJSON(data *NodeRuntimeData, binaries binmanager.MapOfBinaries) *RuntimeJSON {
	return &RuntimeJSON{
		Bun:  nil,
		UV:   nil,
		JVM:  nil,
		Go:   nil,
		PNPM: nil,
		Kind: "node",
		Mode: "managed",
		Managed: &RuntimeManagedJSON{
			Binaries: binaries,
		},
		Node: &NodeConfigJSON{
			NodeVersion: data.NodeVersion,
			PNPMRuntime: defaultPNPMRuntimeName,
		},
	}
}

// buildPNPMRuntimeJSON constructs a RuntimeJSON from pnpm updater results.
func buildPNPMRuntimeJSON(data *PNPMRuntimeData, binaries binmanager.MapOfBinaries) *RuntimeJSON {
	return &RuntimeJSON{
		Bun:  nil,
		UV:   nil,
		JVM:  nil,
		Node: nil,
		Go:   nil,
		Kind: "pnpm",
		Mode: "managed",
		Managed: &RuntimeManagedJSON{
			Binaries: binaries,
		},
		PNPM: &PNPMConfigJSON{
			PNPMVersion: data.PNPMVersion,
		},
	}
}

// buildGoRuntimeJSON constructs a RuntimeJSON from Go updater results.
func buildGoRuntimeJSON(data *GoRuntimeData, binaries binmanager.MapOfBinaries) *RuntimeJSON {
	return &RuntimeJSON{
		Bun:  nil,
		UV:   nil,
		JVM:  nil,
		Node: nil,
		PNPM: nil,
		Kind: "go",
		Mode: "managed",
		Managed: &RuntimeManagedJSON{
			Binaries: binaries,
		},
		Go: &GoConfigJSON{
			GoVersion: data.GoVersion,
		},
	}
}

// pnpmHTTPClient fetches the Node release manifests during the pull-runtimes
// devtools flow over the shared hardened transport. The 2-minute budget is
// shorter than the runtime-install clients because this only reads metadata.
var pnpmHTTPClient = httpx.NewHardenedClient(2 * time.Minute)

// BunRuntimeData holds the Bun-specific runtime configuration data.
type BunRuntimeData struct {
	BunVersion string
}

type bunArchiveSpec struct {
	os       syslist.OsType
	arch     syslist.ArchType
	libc     string
	filename string
}

func bunArchiveSpecs() []bunArchiveSpec {
	return []bunArchiveSpec{
		{syslist.OsTypeDarwin, syslist.ArchTypeAmd64, "unknown", "bun-darwin-x64.zip"},
		{syslist.OsTypeDarwin, syslist.ArchTypeArm64, "unknown", "bun-darwin-aarch64.zip"},
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "glibc", "bun-linux-x64.zip"},
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "musl", "bun-linux-x64-musl.zip"},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "glibc", "bun-linux-aarch64.zip"},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "musl", "bun-linux-aarch64-musl.zip"},
		{syslist.OsTypeWindows, syslist.ArchTypeAmd64, "unknown", "bun-windows-x64.zip"},
		{syslist.OsTypeWindows, syslist.ArchTypeArm64, "unknown", "bun-windows-aarch64.zip"},
	}
}

func bunBinaryPath(spec bunArchiveSpec) string {
	dir := strings.TrimSuffix(spec.filename, ".zip")
	name := "bun"
	if spec.os == syslist.OsTypeWindows {
		name = "bun.exe"
	}
	return dir + "/" + name
}

func detectBunBinaries(release *github.Release) (binmanager.MapOfBinaries, error) {
	assets := make(map[string]github.Asset, len(release.Assets))
	for _, asset := range release.Assets {
		assets[asset.Name] = asset
	}

	binaries := make(binmanager.MapOfBinaries)
	for _, spec := range bunArchiveSpecs() {
		asset, ok := assets[spec.filename]
		if !ok {
			return nil, fmt.Errorf("bun %s: release asset %s not found", release.TagName, spec.filename)
		}
		hash, err := parseArtifactHash(asset.Digest)
		if err != nil {
			return nil, fmt.Errorf("bun %s asset %s: %w", release.TagName, spec.filename, err)
		}

		bp := bunBinaryPath(spec)
		info := binmanager.BinaryOsArchInfo{
			Auth:        nil,
			URL:         asset.BrowserDownloadURL,
			Hash:        hash,
			ContentType: binmanager.BinContentTypeZip,
			BinaryPath:  &bp,
			ExtractDir:  true,
		}
		if binaries[spec.os] == nil {
			binaries[spec.os] = make(map[syslist.ArchType]map[string]binmanager.BinaryOsArchInfo)
		}
		if binaries[spec.os][spec.arch] == nil {
			binaries[spec.os][spec.arch] = make(map[string]binmanager.BinaryOsArchInfo)
		}
		binaries[spec.os][spec.arch][spec.libc] = info
	}

	fmt.Printf("  bun: %d archives detected (sha256 from GitHub release metadata)\n", len(bunArchiveSpecs()))
	return binaries, nil
}

func pullBunRuntime(ctx context.Context, minAge int) (*BunRuntimeData, binmanager.MapOfBinaries, error) {
	client := newGitHubClient()
	release, err := client.GetLatestReleaseWithMinAge(ctx, "oven-sh", "bun", minAge)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch Bun release: %w", err)
	}
	if release == nil {
		return nil, nil, noReleaseOldEnoughErr("oven-sh/bun", minAge)
	}

	version := strings.TrimPrefix(release.TagName, "bun-v")
	if version == release.TagName || version == "" {
		return nil, nil, fmt.Errorf("unexpected Bun release tag %q", release.TagName)
	}
	fmt.Printf("Bun release: %s (%d assets)\n", release.TagName, len(release.Assets))

	binaries, err := detectBunBinaries(release)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to detect Bun binaries: %w", err)
	}
	return &BunRuntimeData{BunVersion: version}, binaries, nil
}

type pnpmArchiveSpec struct {
	os       syslist.OsType
	arch     syslist.ArchType
	libc     string
	filename string
}

// pnpmArchiveSpecs lists the pnpm release archives datamitsu pins, keyed the
// way the other runtimes are. pnpm also publishes freebsd, android, riscv64,
// ppc64 and s390x builds, which no other runtime here covers.
func pnpmArchiveSpecs() []pnpmArchiveSpec {
	return []pnpmArchiveSpec{
		{syslist.OsTypeDarwin, syslist.ArchTypeAmd64, "unknown", "pnpm-darwin-x64.tar.gz"},
		{syslist.OsTypeDarwin, syslist.ArchTypeArm64, "unknown", "pnpm-darwin-arm64.tar.gz"},
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "glibc", "pnpm-linux-x64.tar.gz"},
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "musl", "pnpm-linux-x64-musl.tar.gz"},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "glibc", "pnpm-linux-arm64.tar.gz"},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "musl", "pnpm-linux-arm64-musl.tar.gz"},
		{syslist.OsTypeWindows, syslist.ArchTypeAmd64, "unknown", "pnpm-win32-x64.zip"},
		{syslist.OsTypeWindows, syslist.ArchTypeArm64, "unknown", "pnpm-win32-arm64.zip"},
	}
}

// detectPNPMBinaries maps a pnpm GitHub release to per-platform archive
// entries, pinned by the SHA-256 digests GitHub publishes for each asset. The
// archives hold the binary at their root beside dist/, the node-gyp pnpm uses
// to build native dependencies, so the whole archive is extracted.
func detectPNPMBinaries(release *github.Release) (binmanager.MapOfBinaries, error) {
	assets := make(map[string]github.Asset, len(release.Assets))
	for _, asset := range release.Assets {
		assets[asset.Name] = asset
	}

	binaries := make(binmanager.MapOfBinaries)
	for _, spec := range pnpmArchiveSpecs() {
		asset, ok := assets[spec.filename]
		if !ok {
			return nil, fmt.Errorf("pnpm %s: release asset %s not found", release.TagName, spec.filename)
		}
		hash, err := parseArtifactHash(asset.Digest)
		if err != nil {
			return nil, fmt.Errorf("pnpm %s asset %s: %w", release.TagName, spec.filename, err)
		}

		binaryPath := "pnpm"
		contentType := binmanager.BinContentTypeTarGz
		if spec.os == syslist.OsTypeWindows {
			binaryPath = "pnpm.exe"
			contentType = binmanager.BinContentTypeZip
		}
		info := binmanager.BinaryOsArchInfo{
			Auth:        nil,
			URL:         asset.BrowserDownloadURL,
			Hash:        hash,
			ContentType: contentType,
			BinaryPath:  &binaryPath,
			ExtractDir:  true,
		}
		if binaries[spec.os] == nil {
			binaries[spec.os] = make(map[syslist.ArchType]map[string]binmanager.BinaryOsArchInfo)
		}
		if binaries[spec.os][spec.arch] == nil {
			binaries[spec.os][spec.arch] = make(map[string]binmanager.BinaryOsArchInfo)
		}
		binaries[spec.os][spec.arch][spec.libc] = info
	}

	fmt.Printf("  pnpm: %d archives detected (sha256 from GitHub release metadata)\n", len(pnpmArchiveSpecs()))
	return binaries, nil
}

// UVRuntimeData holds the UV-specific runtime configuration data.
type UVRuntimeData struct {
	PythonVersion   string
	PythonDownloads map[string]config.PythonDownload
}

// getLatestPythonStableVersion is the injectable seam for resolving the latest
// stable Python version; tests override it to exercise the failure path without
// network. registry.GetLatestPythonStableVersion returns a hardcoded fallback
// alongside the error, which pullUVRuntime deliberately discards (see below).
var getLatestPythonStableVersion = registry.GetLatestPythonStableVersion

// getUVSupportedPythonVersions is the injectable seam for resolving which
// CPython versions a uv release can install; tests override it to exercise the
// reconciliation paths without network.
var getUVSupportedPythonVersions = registry.GetUVSupportedPythonVersions

var getUVPythonDownloads = registry.GetUVPythonDownloads

func selectUVPythonDownloads(entries map[string]registry.UVPythonDownload, version string) (map[string]config.PythonDownload, error) {
	selected := make(map[string]config.PythonDownload)
	for key, entry := range entries {
		if entry.Name != "cpython" || entry.Version() != version || entry.Prerelease != "" || entry.Variant != "" || entry.Arch.Variant != "" || !supportedPythonCatalogPlatform(entry) {
			continue
		}
		if entry.URL == "" || entry.SHA256 == "" {
			return nil, fmt.Errorf("uv Python catalog entry %q is missing its URL or SHA-256 hash", key)
		}
		hash, err := digest.ParseSHA256Loose(entry.SHA256)
		if err != nil {
			return nil, fmt.Errorf("uv Python catalog entry %q has invalid SHA-256 hash: %w", key, err)
		}
		selected[key] = config.PythonDownload{
			Name: entry.Name,
			Arch: config.PythonDownloadArch{Family: entry.Arch.Family, Variant: entry.Arch.Variant},
			OS:   entry.OS, LibC: entry.Libc, Major: entry.Major, Minor: entry.Minor, Patch: entry.Patch,
			Prerelease: entry.Prerelease, URL: entry.URL, Variant: entry.Variant, Build: entry.Build, Hash: hash.String(),
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("uv Python catalog has no stable default-GIL entries for Python %s", version)
	}
	return selected, nil
}

func supportedPythonCatalogPlatform(entry registry.UVPythonDownload) bool {
	arch := entry.Arch.Family
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	libc := entry.Libc
	if libc == "" {
		libc = "none"
	}
	for _, platform := range buildPlatformTuples() {
		platformLibc := platform.libc
		if platform.os == syslist.OsTypeLinux && platformLibc == "glibc" {
			platformLibc = "gnu"
		} else if platformLibc == "unknown" {
			platformLibc = "none"
		}
		platformArch := string(platform.arch)
		switch platformArch {
		case "amd64":
			platformArch = "x86_64"
		case "arm64":
			platformArch = "aarch64"
		}
		if string(platform.os) == entry.OS && platformArch == arch && platformLibc == libc {
			return true
		}
	}
	return false
}

// reconcilePythonWithUV lowers pythonVersion to something the pinned uv release
// can actually install.
//
// The two lookups in pullUVRuntime have independent release cadences and are
// free to disagree: endoflife.date reports a CPython patch the moment python.org
// ships it, whereas uv only gains it in a later uv release, which the
// minimum-release-age gate then holds back for a week on top. Pinning the gap
// produces a config that installs nothing — every managed Python tool dies with
// "No interpreter found for Python <version>" — so the Python pin follows uv
// rather than the other way round.
func reconcilePythonWithUV(ctx context.Context, pythonVersion, uvVersion string) (string, error) {
	supported, err := getUVSupportedPythonVersions(ctx, uvVersion)
	if err != nil {
		return "", fmt.Errorf("failed to look up Python versions installable by uv %s: %w", uvVersion, err)
	}
	if supported[pythonVersion] {
		return pythonVersion, nil
	}

	// Only same-line downgrades are safe to make silently; if uv does not know
	// the minor line at all, pinning a different line is a call for a human.
	downgraded := registry.LatestSupportedPythonPatch(supported, pythonVersion)
	if downgraded == "" {
		return "", fmt.Errorf(
			"uv %s cannot install Python %s and has no older patch on that line; "+
				"wait for a uv release that supports it or lower --min-age",
			uvVersion, pythonVersion)
	}

	fmt.Printf("Python %s is not installable by uv %s; pinning %s instead\n",
		pythonVersion, uvVersion, downgraded)

	return downgraded, nil
}

func pullUVRuntime(ctx context.Context, minAge int) (*UVRuntimeData, binmanager.MapOfBinaries, error) {
	data := &UVRuntimeData{PythonVersion: "", PythonDownloads: nil}

	// The Python version is a major-version-line selection from endoflife.date,
	// so it is NOT subject to age filtering (see the plan's age-filtering table).
	// Fail loud on a lookup error rather than baking the registry's hardcoded
	// fallback into the generated config: a stale-but-fresh-looking pin is worse
	// than aborting the pull (same rationale as resolveLatestNodeLTS).
	pythonVersion, err := getLatestPythonStableVersion(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to look up latest Python version: %w", err)
	}
	data.PythonVersion = pythonVersion

	// The UV binary is a specific GitHub release, so age filtering applies.
	client := newGitHubClient()
	release, err := client.GetLatestReleaseWithMinAge(ctx, "astral-sh", "uv", minAge)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch UV release: %w", err)
	}
	if release == nil {
		return nil, nil, noReleaseOldEnoughErr("astral-sh/uv", minAge)
	}

	fmt.Printf("UV release: %s (%d assets)\n", release.TagName, len(release.Assets))

	// Both versions are resolved by now, so reconcile them before either reaches
	// the generated config.
	data.PythonVersion, err = reconcilePythonWithUV(ctx, data.PythonVersion, release.TagName)
	if err != nil {
		return nil, nil, err
	}
	entries, _, err := getUVPythonDownloads(ctx, release.TagName)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch Python downloads for uv %s: %w", release.TagName, err)
	}
	data.PythonDownloads, err = selectUVPythonDownloads(entries, data.PythonVersion)
	if err != nil {
		return nil, nil, err
	}

	binaries, err := detectRuntimeBinaries("uv", release)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to detect UV binaries: %w", err)
	}

	return data, binaries, nil
}

// JVMRuntimeData holds the JVM-specific runtime configuration data.
type JVMRuntimeData struct {
	JavaVersion string
}

// getTemurinMajorVersions is the injectable seam for resolving the Temurin
// (Java) feature releases, newest first; tests override it to exercise the
// failure and fallback paths without network.
var getTemurinMajorVersions = registry.GetTemurinMajorVersions

func pullJVMRuntime(ctx context.Context, minAge int) (*JVMRuntimeData, binmanager.MapOfBinaries, error) {
	// The Java major version is a major-version selection from the adoptium API,
	// so it is NOT subject to age filtering (see the plan's age-filtering table).
	// Fail loud on a lookup error rather than guessing a major: it is
	// interpolated into the upstream repo name ("temurin<ver>-binaries") below,
	// so a stale guess would pin the generated config to an outdated JDK major
	// (same rationale as resolveLatestNodeLTS).
	majors, err := getTemurinMajorVersions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to look up latest Temurin (Java) version: %w", err)
	}

	// The JDK binary is a specific GitHub release, so age filtering applies. In
	// the days after a feature release ships, its only GA build is younger than
	// the window; the previous feature release is then the newest JDK allowed.
	client := newGitHubClient()
	for i, major := range majors {
		repo := fmt.Sprintf("temurin%s-binaries", major)
		release, err := client.GetLatestReleaseWithMinAge(ctx, "adoptium", repo, minAge)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to fetch JVM release from adoptium/%s: %w", repo, err)
		}
		if release == nil {
			if i+1 < len(majors) {
				fmt.Printf("No Java %s release is at least %d minutes old; trying Java %s\n", major, minAge, majors[i+1])
			}
			continue
		}

		fmt.Printf("JVM release: %s (%d assets)\n", release.TagName, len(release.Assets))

		binaries, err := detectJVMBinaries(release)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to detect JVM binaries: %w", err)
		}
		return &JVMRuntimeData{JavaVersion: major}, binaries, nil
	}
	return nil, nil, noReleaseOldEnoughErr("Temurin (Java "+strings.Join(majors, ", ")+")", minAge)
}

// jvmBinaryPath returns the path to the java binary within the extracted JDK tree.
// macOS: {tag}/Contents/Home/bin/java, Linux/others: {tag}/bin/java
func jvmBinaryPath(tagName string, osType syslist.OsType) string {
	if osType == syslist.OsTypeDarwin {
		return tagName + "/Contents/Home/bin/java"
	}
	if osType == syslist.OsTypeWindows {
		return tagName + "/bin/java.exe"
	}
	return tagName + "/bin/java"
}

// filterJDKAssets returns only assets that are JDK product type, identified
// by the "-jdk_" pattern in Temurin's naming convention:
// OpenJDK{ver}U-{type}_{arch}_{os}_hotspot_{version}.{ext}
// This rejects jre, debugimage, static-libs, static-libs-glibc, jmods, sbom,
// sources, and other non-runtime asset types.
func filterJDKAssets(assets []github.Asset) []github.Asset {
	filtered := make([]github.Asset, 0, len(assets))
	for _, asset := range assets {
		if strings.Contains(strings.ToLower(asset.Name), "-jdk_") {
			filtered = append(filtered, asset)
		}
	}
	return filtered
}

// detectJVMBinaries detects JDK binaries from a Temurin release.
// Sets ExtractDir=true and computes OS-specific binaryPath for each entry.
func detectJVMBinaries(release *github.Release) (binmanager.MapOfBinaries, error) {
	platforms := buildPlatformTuples()
	binaries := make(binmanager.MapOfBinaries)

	jdkAssets := filterJDKAssets(release.Assets)

	type seenAsset struct {
		url  string
		hash string
	}
	seenByOsArch := make(map[syslist.OsType]map[syslist.ArchType]*seenAsset)

	successCount := 0
	deduplicatedCount := 0

	for _, platform := range platforms {
		asset, err := detector.DetectBinary("jdk", jdkAssets, platform.os, platform.arch, platform.libc)
		if err != nil {
			continue
		}

		if platform.libc != "unknown" {
			detectedLibc := detector.DetectLibcFromFilename(asset.Name)
			if detectedLibc != "" && detectedLibc != platform.libc {
				continue
			}
		}

		contentType := detector.DetectContentType(asset.Name)

		hash, err := parseArtifactHash(asset.Digest)
		if err != nil {
			return nil, fmt.Errorf("platform %s/%s/%s: %w", platform.os, platform.arch, platform.libc, err)
		}

		if platform.libc == "musl" {
			if osMap, ok := seenByOsArch[platform.os]; ok {
				if seen, ok := osMap[platform.arch]; ok {
					if seen.url == asset.BrowserDownloadURL && seen.hash == hash {
						fmt.Printf("  Skipping musl for %s/%s: same binary as glibc\n", platform.os, platform.arch)
						deduplicatedCount++
						continue
					}
				}
			}
		}

		bp := jvmBinaryPath(release.TagName, platform.os)
		binInfo := binmanager.BinaryOsArchInfo{
			Auth:        nil,
			URL:         asset.BrowserDownloadURL,
			Hash:        hash,
			ContentType: contentType,
			BinaryPath:  &bp,
			ExtractDir:  true,
		}

		if binaries[platform.os] == nil {
			binaries[platform.os] = make(map[syslist.ArchType]map[string]binmanager.BinaryOsArchInfo)
		}
		if binaries[platform.os][platform.arch] == nil {
			binaries[platform.os][platform.arch] = make(map[string]binmanager.BinaryOsArchInfo)
		}
		binaries[platform.os][platform.arch][platform.libc] = binInfo

		if platform.libc == "glibc" {
			if seenByOsArch[platform.os] == nil {
				seenByOsArch[platform.os] = make(map[syslist.ArchType]*seenAsset)
			}
			seenByOsArch[platform.os][platform.arch] = &seenAsset{
				url:  asset.BrowserDownloadURL,
				hash: hash,
			}
		}

		successCount++
	}

	if successCount == 0 {
		return nil, errors.New("no JDK binaries were detected")
	}

	if deduplicatedCount > 0 {
		fmt.Printf("  jvm: %d detected, %d deduplicated\n", successCount, deduplicatedCount)
	} else {
		fmt.Printf("  jvm: %d detected\n", successCount)
	}

	return binaries, nil
}

// Node archive registry sources. Node is acquired as a direct, hash-pinned
// archive (jvm-style):
//   - glibc / darwin / windows archives live on nodejs.org, whose
//     SHASUMS256.txt manifest is GPG-signed by the Node release team.
//   - musl archives live on unofficial-builds.nodejs.org, whose SHASUMS256.txt
//     is unsigned (no Node release signature — same trust model as node:alpine).
const (
	nodeDistBaseURL = "https://nodejs.org/dist"
	nodeMuslBaseURL = "https://unofficial-builds.nodejs.org/download/release"

	// maxShasumsSize caps SHASUMS manifest downloads (real manifests are a few KiB).
	maxShasumsSize = 1 << 20 // 1 MiB
)

// NodeRuntimeData holds the Node-specific runtime configuration data.
type NodeRuntimeData struct {
	NodeVersion string
}

// PNPMRuntimeData holds the pnpm-specific runtime configuration data.
type PNPMRuntimeData struct {
	PNPMVersion string
}

const supportedPNPMMajor = 12

// pullPNPMRuntime picks the pnpm version by its npm publish date, so the
// minimum release age gates it like any npm package, then pins that version's
// per-platform archives from the matching GitHub release.
func pullPNPMRuntime(ctx context.Context, minAge int) (*PNPMRuntimeData, binmanager.MapOfBinaries, error) {
	pnpmInfo, err := registry.GetNPMPackageInfoWithMinAgeMajor(ctx, "pnpm", supportedPNPMMajor, minAge)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch pnpm %d version: %w", supportedPNPMMajor, err)
	}
	if pnpmInfo == nil {
		return nil, nil, noReleaseOldEnoughErr(fmt.Sprintf("pnpm %d", supportedPNPMMajor), minAge)
	}

	release, err := newGitHubClient().GetRelease(ctx, "pnpm", "pnpm", "v"+pnpmInfo.Version)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch pnpm %s GitHub release: %w", pnpmInfo.Version, err)
	}
	fmt.Printf("pnpm release: %s (%d assets)\n", release.TagName, len(release.Assets))
	binaries, err := detectPNPMBinaries(release)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to detect pnpm binaries: %w", err)
	}
	return &PNPMRuntimeData{PNPMVersion: pnpmInfo.Version}, binaries, nil
}

// nodePullConfig configures Node binary detection so tests can inject mock
// SHASUMS hosts and a test keyring instead of reaching nodejs.org.
type nodePullConfig struct {
	version     string
	distBaseURL string
	muslBaseURL string
	keyring     openpgp.KeyRing
	client      *http.Client
}

// nodeArchiveSpec describes one os/arch/libc Node archive tuple.
type nodeArchiveSpec struct {
	os          syslist.OsType
	arch        syslist.ArchType
	libc        string
	filename    string
	contentType binmanager.BinContentType
	musl        bool
}

// nodeArchSuffix maps a datamitsu arch to Node's release filename arch token.
func nodeArchSuffix(arch syslist.ArchType) string {
	if arch == syslist.ArchTypeAmd64 {
		return "x64"
	}
	return string(arch) // arm64
}

// nodeArchiveSpecs enumerates the os/arch/libc tuples datamitsu ships Node for,
// with the upstream archive filename for each (see the plan's naming table).
func nodeArchiveSpecs(version string) []nodeArchiveSpec {
	base := "node-v" + version
	amd64, arm64 := nodeArchSuffix(syslist.ArchTypeAmd64), nodeArchSuffix(syslist.ArchTypeArm64)
	return []nodeArchiveSpec{
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "glibc", base + "-linux-" + amd64 + ".tar.xz", binmanager.BinContentTypeTarXz, false},
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "musl", base + "-linux-" + amd64 + "-musl.tar.xz", binmanager.BinContentTypeTarXz, true},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "glibc", base + "-linux-" + arm64 + ".tar.xz", binmanager.BinContentTypeTarXz, false},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "musl", base + "-linux-" + arm64 + "-musl.tar.xz", binmanager.BinContentTypeTarXz, true},
		{syslist.OsTypeDarwin, syslist.ArchTypeAmd64, "unknown", base + "-darwin-" + amd64 + ".tar.xz", binmanager.BinContentTypeTarXz, false},
		{syslist.OsTypeDarwin, syslist.ArchTypeArm64, "unknown", base + "-darwin-" + arm64 + ".tar.xz", binmanager.BinContentTypeTarXz, false},
		{syslist.OsTypeWindows, syslist.ArchTypeAmd64, "unknown", base + "-win-" + amd64 + ".zip", binmanager.BinContentTypeZip, false},
		{syslist.OsTypeWindows, syslist.ArchTypeArm64, "unknown", base + "-win-" + arm64 + ".zip", binmanager.BinContentTypeZip, false},
	}
}

// nodeBinaryPath returns the path to the node executable within the extracted
// archive tree (extractDir layout): "<dir>/bin/node" for tar.xz archives,
// "<dir>/node.exe" for the windows zip.
func nodeBinaryPath(spec nodeArchiveSpec) string {
	if spec.contentType == binmanager.BinContentTypeZip {
		return strings.TrimSuffix(spec.filename, ".zip") + "/node.exe"
	}
	return strings.TrimSuffix(spec.filename, ".tar.xz") + "/bin/node"
}

// parseSHASUMS parses a SHASUMS256.txt manifest ("<hex>  <filename>" per line,
// the filename optionally prefixed with "*" for binary mode) into a
// filename→hash map.
func parseSHASUMS(content string) map[string]string {
	out := make(map[string]string)
	for line := range strings.SplitSeq(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		out[name] = fields[0]
	}
	return out
}

// fetchVerifiedShasums downloads the clearsigned SHASUMS256.txt.asc, verifies
// its GPG signature against keyring, and parses the verified plaintext.
func fetchVerifiedShasums(ctx context.Context, client *http.Client, baseURL, version string, keyring openpgp.KeyRing) (map[string]string, error) {
	url := fmt.Sprintf("%s/v%s/SHASUMS256.txt.asc", baseURL, version)
	body, err := httpGetLimited(ctx, client, url, maxShasumsSize)
	if err != nil {
		return nil, err
	}
	plain, err := nodekeys.VerifyClearsigned(body, keyring)
	if err != nil {
		return nil, fmt.Errorf("provenance check failed for %s: %w", url, err)
	}
	return parseSHASUMS(string(plain)), nil
}

// fetchPlainShasums downloads an unsigned SHASUMS256.txt and parses it.
func fetchPlainShasums(ctx context.Context, client *http.Client, baseURL, version string) (map[string]string, error) {
	url := fmt.Sprintf("%s/v%s/SHASUMS256.txt", baseURL, version)
	body, err := httpGetLimited(ctx, client, url, maxShasumsSize)
	if err != nil {
		return nil, err
	}
	return parseSHASUMS(string(body)), nil
}

// buildNodeBinaries assembles the MapOfBinaries for every Node archive tuple,
// looking each archive's SHA-256 up in the appropriate (verified) SHASUMS map
// and recording extractDir entries with computed binaryPaths. A missing or
// malformed hash is a hard error (security policy: no hash, no entry).
func buildNodeBinaries(cfg nodePullConfig, distShasums, muslShasums map[string]string) (binmanager.MapOfBinaries, error) {
	binaries := make(binmanager.MapOfBinaries)
	for _, spec := range nodeArchiveSpecs(cfg.version) {
		baseURL, shasums := cfg.distBaseURL, distShasums
		if spec.musl {
			baseURL, shasums = cfg.muslBaseURL, muslShasums
		}

		hash, ok := shasums[spec.filename]
		if !ok {
			return nil, fmt.Errorf("node %s: SHA-256 hash not found for %s in %s SHASUMS",
				cfg.version, spec.filename, libcLabel(spec))
		}
		// Normalize to the canonical form the generated manifest records
		// ("sha256:<64 lowercase hex>"); anything non-SHA-256 is refused.
		pin, err := digest.ParseSHA256Loose(hash)
		if err != nil {
			return nil, fmt.Errorf("node %s: invalid SHA-256 hash %q for %s", cfg.version, hash, spec.filename)
		}
		hash = pin.String()

		bp := nodeBinaryPath(spec)
		binInfo := binmanager.BinaryOsArchInfo{
			Auth:        nil,
			URL:         fmt.Sprintf("%s/v%s/%s", baseURL, cfg.version, spec.filename),
			Hash:        hash,
			ContentType: spec.contentType,
			BinaryPath:  &bp,
			ExtractDir:  true,
		}

		if binaries[spec.os] == nil {
			binaries[spec.os] = make(map[syslist.ArchType]map[string]binmanager.BinaryOsArchInfo)
		}
		if binaries[spec.os][spec.arch] == nil {
			binaries[spec.os][spec.arch] = make(map[string]binmanager.BinaryOsArchInfo)
		}
		binaries[spec.os][spec.arch][spec.libc] = binInfo
	}
	return binaries, nil
}

// libcLabel describes which SHASUMS source a spec comes from, for error text.
func libcLabel(spec nodeArchiveSpec) string {
	if spec.musl {
		return "musl (unofficial-builds)"
	}
	return "dist (nodejs.org)"
}

// detectNodeBinaries fetches and verifies the Node release manifests and builds
// the per-tuple archive map. glibc/darwin/windows hashes come from the
// GPG-verified nodejs.org manifest; musl hashes come from the unsigned
// unofficial-builds manifest (logged as such).
func detectNodeBinaries(ctx context.Context, cfg nodePullConfig) (binmanager.MapOfBinaries, error) {
	distShasums, err := fetchVerifiedShasums(ctx, cfg.client, cfg.distBaseURL, cfg.version, cfg.keyring)
	if err != nil {
		return nil, fmt.Errorf("nodejs.org dist manifest: %w", err)
	}

	muslShasums, err := fetchPlainShasums(ctx, cfg.client, cfg.muslBaseURL, cfg.version)
	if err != nil {
		return nil, fmt.Errorf("unofficial-builds musl manifest: %w", err)
	}
	fmt.Printf("  node: musl SHASUMS from unofficial-builds.nodejs.org is unsigned " +
		"(no Node release signature; pinned by sha256 in git, matching node:alpine)\n")

	binaries, err := buildNodeBinaries(cfg, distShasums, muslShasums)
	if err != nil {
		return nil, err
	}

	count := 0
	for _, archMap := range binaries {
		for _, libcMap := range archMap {
			count += len(libcMap)
		}
	}
	fmt.Printf("  node: %d archives detected (glibc verified via GPG, musl unsigned)\n", count)
	return binaries, nil
}

// getLatestNodeLTSVersion is the injectable seam for resolving the latest Node
// LTS version; tests override it to exercise the failure path without network.
var getLatestNodeLTSVersion = registry.GetLatestNodeLTSVersion

// resolveLatestNodeLTS returns the latest Node LTS version, failing loudly on a
// lookup error. registry.GetLatestNodeLTSVersion returns a hardcoded fallback
// version alongside the error so the runtime stays resilient at exec time, but
// silently pinning that stale fallback into a generated config is worse than
// aborting the pull — so here we discard the fallback and surface the error.
func resolveLatestNodeLTS(ctx context.Context) (string, error) {
	version, err := getLatestNodeLTSVersion(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to look up latest Node LTS version: %w", err)
	}
	return version, nil
}

// pullNodeRuntime resolves the latest Node LTS version, then fetches and
// verifies the Node release manifests to build the archive registry entry.
func pullNodeRuntime(ctx context.Context, minAge int) (*NodeRuntimeData, binmanager.MapOfBinaries, error) {
	nodeVersion, err := resolveLatestNodeLTS(ctx)
	if err != nil {
		return nil, nil, err
	}
	keyring, err := nodekeys.ReleaseKeyring()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load Node release keys: %w", err)
	}
	return pullNodeLTS(ctx, minAge, nodePullConfig{
		version:     nodeVersion,
		distBaseURL: nodeDistBaseURL,
		muslBaseURL: nodeMuslBaseURL,
		keyring:     keyring,
		client:      pnpmHTTPClient,
	})
}

func pullNodeLTS(ctx context.Context, minAge int, cfg nodePullConfig) (*NodeRuntimeData, binmanager.MapOfBinaries, error) {
	nodeVersion, err := registry.NodeLTSRelease(ctx, cfg.client, cfg.distBaseURL, cfg.version, minAge)
	if err != nil {
		return nil, nil, err
	}
	data := &NodeRuntimeData{NodeVersion: nodeVersion}

	fmt.Printf("Node version: v%s\n", data.NodeVersion)

	cfg.version = nodeVersion
	binaries, err := detectNodeBinaries(ctx, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to detect Node binaries: %w", err)
	}

	return data, binaries, nil
}

// Go archive registry source. Go is acquired as a direct, hash-pinned archive
// (jvm/node-style) from go.dev/dl, whose per-file SHA-256 hashes are published
// over HTTPS without a GPG signature. The published SHA-256, pinned by hash in
// git, is the integrity anchor — the same trust model as the musl Node path.
const goDistBaseURL = "https://go.dev/dl"

// GoRuntimeData holds the Go-specific runtime configuration data.
type GoRuntimeData struct {
	GoVersion string
}

// goArchiveSpec describes one os/arch Go archive tuple.
type goArchiveSpec struct {
	os          syslist.OsType
	arch        syslist.ArchType
	libc        string
	filename    string
	contentType binmanager.BinContentType
}

// goArchiveSpecs enumerates the os/arch tuples datamitsu ships Go for, with the
// upstream go.dev archive filename for each. Go binaries are statically linked,
// so the libc key matches the committed config and the runtime resolver's
// lookup (glibc on linux, unknown elsewhere) rather than a per-libc archive.
func goArchiveSpecs(version string) []goArchiveSpec {
	base := "go" + version
	amd64, arm64 := string(syslist.ArchTypeAmd64), string(syslist.ArchTypeArm64)
	return []goArchiveSpec{
		{syslist.OsTypeDarwin, syslist.ArchTypeAmd64, "unknown", base + ".darwin-" + amd64 + ".tar.gz", binmanager.BinContentTypeTarGz},
		{syslist.OsTypeDarwin, syslist.ArchTypeArm64, "unknown", base + ".darwin-" + arm64 + ".tar.gz", binmanager.BinContentTypeTarGz},
		{syslist.OsTypeLinux, syslist.ArchTypeAmd64, "glibc", base + ".linux-" + amd64 + ".tar.gz", binmanager.BinContentTypeTarGz},
		{syslist.OsTypeLinux, syslist.ArchTypeArm64, "glibc", base + ".linux-" + arm64 + ".tar.gz", binmanager.BinContentTypeTarGz},
		{syslist.OsTypeWindows, syslist.ArchTypeAmd64, "unknown", base + ".windows-" + amd64 + ".zip", binmanager.BinContentTypeZip},
		{syslist.OsTypeWindows, syslist.ArchTypeArm64, "unknown", base + ".windows-" + arm64 + ".zip", binmanager.BinContentTypeZip},
	}
}

// goBinaryPath returns the path to the go executable within the extracted
// archive tree (extractDir layout): "go/bin/go" for tar.gz archives,
// "go/bin/go.exe" for the windows zip.
func goBinaryPath(spec goArchiveSpec) string {
	if spec.contentType == binmanager.BinContentTypeZip {
		return "go/bin/go.exe"
	}
	return "go/bin/go"
}

// goPullConfig configures Go binary detection so tests can inject a mock host
// and a synthetic file→hash map instead of reaching go.dev.
type goPullConfig struct {
	version string
	baseURL string
	files   map[string]string // filename → SHA-256, from go.dev/dl?mode=json
}

// buildGoBinaries assembles the MapOfBinaries for every Go archive tuple,
// looking each archive's SHA-256 up in the published go.dev file map and
// recording extractDir entries with computed binaryPaths. A missing or
// malformed hash is a hard error (security policy: no hash, no entry).
func buildGoBinaries(cfg goPullConfig) (binmanager.MapOfBinaries, error) {
	binaries := make(binmanager.MapOfBinaries)
	for _, spec := range goArchiveSpecs(cfg.version) {
		hash, ok := cfg.files[spec.filename]
		if !ok {
			return nil, fmt.Errorf("go %s: SHA-256 hash not found for %s in go.dev release files",
				cfg.version, spec.filename)
		}
		// Normalize to the canonical form the generated manifest records
		// ("sha256:<64 lowercase hex>"); anything non-SHA-256 is refused.
		pin, err := digest.ParseSHA256Loose(hash)
		if err != nil {
			return nil, fmt.Errorf("go %s: invalid SHA-256 hash %q for %s", cfg.version, hash, spec.filename)
		}
		hash = pin.String()

		bp := goBinaryPath(spec)
		binInfo := binmanager.BinaryOsArchInfo{
			Auth:        nil,
			URL:         fmt.Sprintf("%s/%s", cfg.baseURL, spec.filename),
			Hash:        hash,
			ContentType: spec.contentType,
			BinaryPath:  &bp,
			ExtractDir:  true,
		}

		if binaries[spec.os] == nil {
			binaries[spec.os] = make(map[syslist.ArchType]map[string]binmanager.BinaryOsArchInfo)
		}
		if binaries[spec.os][spec.arch] == nil {
			binaries[spec.os][spec.arch] = make(map[string]binmanager.BinaryOsArchInfo)
		}
		binaries[spec.os][spec.arch][spec.libc] = binInfo
	}
	return binaries, nil
}

// getLatestGoRelease is the injectable seam for resolving the latest stable Go
// release; tests override it to exercise success/failure paths without network.
var getLatestGoRelease = registry.GetLatestGoRelease

// pullGoRuntime resolves the latest stable Go release from go.dev and builds the
// per-tuple archive map using the published SHA-256 hashes. Unlike node there is
// no GPG signature: the published SHA-256, pinned in git, is the integrity
// anchor (same documented trust posture as the musl node path).
func pullGoRuntime(ctx context.Context) (*GoRuntimeData, binmanager.MapOfBinaries, error) {
	release, err := getLatestGoRelease(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to look up latest Go release: %w", err)
	}

	fmt.Printf("Go version: %s\n", release.Version)
	fmt.Printf("  go: SHASUMS from go.dev are HTTPS-published without a GPG signature " +
		"(pinned by sha256 in git, matching the musl node trust model)\n")

	binaries, err := buildGoBinaries(goPullConfig{
		version: release.Version,
		baseURL: goDistBaseURL,
		files:   release.Files,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build Go binaries: %w", err)
	}

	count := 0
	for _, archMap := range binaries {
		for _, libcMap := range archMap {
			count += len(libcMap)
		}
	}
	fmt.Printf("  go: %d archives detected (sha256-verified via go.dev)\n", count)

	return &GoRuntimeData{GoVersion: release.Version}, binaries, nil
}

// detectRuntimeBinaries detects binaries from a GitHub release for a runtime,
// using the same platform tuples and deduplication logic as pull-github.
func detectRuntimeBinaries(name string, release *github.Release) (binmanager.MapOfBinaries, error) {
	platforms := buildPlatformTuples()
	binaries := make(binmanager.MapOfBinaries)

	type seenAsset struct {
		url  string
		hash string
	}
	seenByOsArch := make(map[syslist.OsType]map[syslist.ArchType]*seenAsset)

	successCount := 0
	deduplicatedCount := 0

	for _, platform := range platforms {
		asset, err := detector.DetectBinary(name, release.Assets, platform.os, platform.arch, platform.libc)
		if err != nil {
			continue
		}

		// Reject libc mismatches
		if platform.libc != "unknown" {
			detectedLibc := detector.DetectLibcFromFilename(asset.Name)
			if detectedLibc != "" && detectedLibc != platform.libc {
				continue
			}
		}

		contentType := detector.DetectContentType(asset.Name)

		binaryPath := detector.DetectBinaryPathWithHistory(
			name,
			asset.Name,
			contentType,
			platform.os,
			platform.arch,
			platform.libc,
			nil,
		)

		hash, err := parseArtifactHash(asset.Digest)
		if err != nil {
			return nil, fmt.Errorf("platform %s/%s/%s: %w", platform.os, platform.arch, platform.libc, err)
		}

		// Deduplicate: musl with same URL+hash as glibc → skip
		if platform.libc == "musl" {
			if osMap, ok := seenByOsArch[platform.os]; ok {
				if seen, ok := osMap[platform.arch]; ok {
					if seen.url == asset.BrowserDownloadURL && seen.hash == hash {
						fmt.Printf("  Skipping musl for %s/%s: same binary as glibc\n", platform.os, platform.arch)
						deduplicatedCount++
						continue
					}
				}
			}
		}

		binInfo := binmanager.BinaryOsArchInfo{
			Auth:        nil,
			ExtractDir:  false,
			URL:         asset.BrowserDownloadURL,
			Hash:        hash,
			ContentType: contentType,
			BinaryPath:  binaryPath,
		}

		if binaries[platform.os] == nil {
			binaries[platform.os] = make(map[syslist.ArchType]map[string]binmanager.BinaryOsArchInfo)
		}
		if binaries[platform.os][platform.arch] == nil {
			binaries[platform.os][platform.arch] = make(map[string]binmanager.BinaryOsArchInfo)
		}
		binaries[platform.os][platform.arch][platform.libc] = binInfo

		if platform.libc == "glibc" {
			if seenByOsArch[platform.os] == nil {
				seenByOsArch[platform.os] = make(map[syslist.ArchType]*seenAsset)
			}
			seenByOsArch[platform.os][platform.arch] = &seenAsset{
				url:  asset.BrowserDownloadURL,
				hash: hash,
			}
		}

		successCount++
	}

	if successCount == 0 {
		return nil, fmt.Errorf("no binaries were detected for %s", name)
	}

	if deduplicatedCount > 0 {
		fmt.Printf("  %s: %d detected, %d deduplicated\n", name, successCount, deduplicatedCount)
	} else {
		fmt.Printf("  %s: %d detected\n", name, successCount)
	}

	return binaries, nil
}
