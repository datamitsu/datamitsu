package sourcefarm

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/env"
)

// farmFixture is a cache root, a fake content-addressed store and a fake
// datamitsu executable — everything a bake needs that is not the plan itself.
type farmFixture struct {
	cacheRoot  string
	farmDir    string
	parent     string
	shimTarget string
	storeDir   string
}

func newFarmFixture(t *testing.T) farmFixture {
	t.Helper()
	base := t.TempDir()

	fx := farmFixture{
		farmDir:    "",
		parent:     "",
		shimTarget: "",
		cacheRoot:  filepath.Join(base, "cache"),
		storeDir:   filepath.Join(base, "store"),
	}
	fx.parent = filepath.Join(fx.cacheRoot, "projects", "abc123")
	fx.farmDir = filepath.Join(fx.parent, "bin")
	if err := os.MkdirAll(fx.storeDir, 0o755); err != nil {
		t.Fatalf("create store dir: %v", err)
	}
	// Resolved because Materialize records the symlink-resolved executable path,
	// and t.TempDir hands out a path under a symlinked /var on macOS.
	shim := fx.executable(t, "datamitsu")
	resolved, err := filepath.EvalSymlinks(shim)
	if err != nil {
		t.Fatalf("resolve shim target: %v", err)
	}
	fx.shimTarget = resolved
	return fx
}

// executable writes an executable file into the fake store and returns its path.
func (fx farmFixture) executable(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(fx.storeDir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", name, err)
	}
	return path
}

func (fx farmFixture) options() Options {
	return Options{
		ManifestPath: "",
		LockPath:     "",
		ShimTarget:   fx.shimTarget,
		CacheRoot:    fx.cacheRoot,
		LockTimeout:  2 * time.Second,
		PollInterval: time.Millisecond,
		Warn:         func(string) {},
	}
}

func (fx farmFixture) manifestPath() string {
	return filepath.Join(fx.parent, env.ProjectManifestFileName)
}

// plan builds a plan whose symlink entries point at freshly created store files.
func (fx farmFixture) plan(t *testing.T, symlinked []string, shimmed []string) Plan {
	t.Helper()
	plan := Plan{RepositoryKind: "", Entries: nil, Excluded: nil, Shadowed: nil, Root: "/repo", FarmDir: fx.farmDir}
	for _, name := range symlinked {
		plan.Entries = append(plan.Entries, Entry{
			Provider:       "",
			Args:           nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Env:            nil,
			Name:           name,
			Kind:           "binary",
			Strategy:       StrategySymlink,
			Command:        fx.executable(t, name+".bin"),
			Installed:      true,
		})
	}
	for _, name := range shimmed {
		plan.Entries = append(plan.Entries, Entry{Provider: "", Command: "", Args: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Env: nil, Installed: false, Name: name, Kind: "node", Strategy: StrategyShim})
	}
	sort.Slice(plan.Entries, func(i, j int) bool { return plan.Entries[i].Name < plan.Entries[j].Name })
	return plan
}

func manifestFor(plan Plan, key string) Manifest {
	return Manifest{
		RepositoryKind:   "",
		ConfigPaths:      nil,
		ShimTarget:       "",
		Watch:            nil,
		ConfigArgs:       nil,
		Excluded:         nil,
		Shadowed:         nil,
		FormatVersion:    ManifestFormatVersion,
		Origin:           OriginGitRoot,
		Root:             plan.Root,
		FarmDir:          plan.FarmDir,
		DatamitsuVersion: "test",
		OS:               "linux",
		Arch:             "arm64",
		StalenessKey:     key,
		Entries:          plan.Entries,
	}
}

// listFarm returns the sorted entry names plus their link targets.
func listFarm(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read farm dir %s: %v", dir, err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("readlink %s: %v", e.Name(), err)
		}
		out = append(out, e.Name()+" -> "+target)
	}
	sort.Strings(out)
	return out
}

func TestMaterializeCreatesEntries(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, []string{"prettier"})

	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}

	got := listFarm(t, fx.farmDir)
	want := []string{
		"prettier -> " + fx.shimTarget,
		"tofu -> " + filepath.Join(fx.storeDir, "tofu.bin"),
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("farm listing = %v, want %v", got, want)
	}

	m, err := Load(fx.manifestPath())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if m.StalenessKey != "k1" || len(m.Entries) != 2 {
		t.Errorf("manifest = %+v, want staleness key k1 and 2 entries", m)
	}
}

// TestMaterializeRecordsShimTarget closes the loop between the two halves of
// the moved-binary repair: materialization is the only place that knows which
// executable the entries point at, and Validate can only stat what was written
// down. A bake that forgets to record it leaves the farm reporting fresh forever
// after a `mv` of the datamitsu binary.
func TestMaterializeRecordsShimTarget(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, []string{"prettier"})

	// The caller never fills the field in; it is materialization's to write.
	m := manifestFor(plan, "k1")
	if m.ShimTarget != "" {
		t.Fatalf("fixture manifest already carries a shim target %q", m.ShimTarget)
	}
	if err := MaterializeWithOptions(plan, m, fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}

	loaded, err := Load(fx.manifestPath())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.ShimTarget != fx.shimTarget {
		t.Errorf("manifest shim target = %q, want %q", loaded.ShimTarget, fx.shimTarget)
	}

	// And the recorded path is one a moved binary invalidates.
	if !shimTargetUsable(loaded.ShimTarget) {
		t.Fatal("recorded shim target is not usable straight after the bake")
	}
	if err := os.Remove(fx.shimTarget); err != nil {
		t.Fatalf("remove shim target: %v", err)
	}
	if shimTargetUsable(loaded.ShimTarget) {
		t.Error("recorded shim target still reported usable after the executable moved away")
	}
}

// TestManifestMatchesRejectsMovedShimTarget pins the contended-bake half of the
// repair. The staleness key deliberately excludes the shim target, so a peer's
// manifest can carry an identical key while naming an executable that is gone;
// treating that as "the peer already baked what I would have" would return
// success over a farm of dangling symlinks.
func TestManifestMatchesRejectsMovedShimTarget(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}

	if !manifestMatches(fx.manifestPath(), manifestFor(plan, "k1")) {
		t.Fatal("manifestMatches = false for the manifest just written, want true")
	}
	if err := os.Remove(fx.shimTarget); err != nil {
		t.Fatalf("remove shim target: %v", err)
	}
	if manifestMatches(fx.manifestPath(), manifestFor(plan, "k1")) {
		t.Error("manifestMatches = true after the datamitsu executable moved away, want false")
	}
}

func TestMaterializeRemovesStaleEntries(t *testing.T) {
	fx := newFarmFixture(t)
	first := fx.plan(t, []string{"tofu", "kubectl"}, []string{"prettier"})
	if err := MaterializeWithOptions(first, manifestFor(first, "k1"), fx.options()); err != nil {
		t.Fatalf("first Materialize() error = %v", err)
	}

	second := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(second, manifestFor(second, "k2"), fx.options()); err != nil {
		t.Fatalf("second Materialize() error = %v", err)
	}

	got := listFarm(t, fx.farmDir)
	if len(got) != 1 {
		t.Fatalf("farm listing = %v, want exactly the one entry still in the plan", got)
	}
	if _, err := os.Lstat(filepath.Join(fx.farmDir, "kubectl")); !os.IsNotExist(err) {
		t.Errorf("kubectl still present after it left the plan: err = %v", err)
	}
}

func TestMaterializeModes(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, []string{"prettier"})
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}

	info, err := os.Stat(fx.farmDir)
	if err != nil {
		t.Fatalf("stat farm dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("farm directory mode = %04o, want 0700", perm)
	}

	for _, name := range []string{"tofu", "prettier"} {
		path := filepath.Join(fx.farmDir, name)
		link, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("lstat %s: %v", name, err)
		}
		if link.Mode()&os.ModeSymlink == 0 {
			t.Errorf("farm entry %s is not a symlink", name)
		}
		// The effective mode of an entry is its target's: the kernel never
		// consults a symlink's own permission bits.
		target, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s through the link: %v", name, err)
		}
		if perm := target.Mode().Perm(); perm != 0o755 {
			t.Errorf("farm entry %s effective mode = %04o, want 0755", name, perm)
		}
	}
}

func TestMaterializeRejectsNonExecutableTarget(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := os.Chmod(plan.Entries[0].Command, 0o644); err != nil {
		t.Fatalf("chmod target: %v", err)
	}

	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err == nil {
		t.Fatal("Materialize() = nil, want an error for a non-executable target")
	}
}

// TestMaterializeRejectsUnusableShimTarget is the all-shim counterpart to the
// symlink-target checks above, and it covers the shape production actually
// bakes: strategyFor returns StrategyShim unconditionally, so every real entry
// points at the datamitsu executable and its mode is the only one that matters.
//
// The message must name that executable rather than an arbitrary entry, because
// the fix is to the binary's permissions, not to any app.
func TestMaterializeRejectsUnusableShimTarget(t *testing.T) {
	tests := []struct {
		name string
		mode os.FileMode
	}{
		{"not executable", 0o644},
		{"group-writable", 0o775},
		{"world-writable", 0o707},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFarmFixture(t)
			plan := fx.plan(t, nil, []string{"tofu", "prettier"})
			if err := os.Chmod(fx.shimTarget, tt.mode); err != nil {
				t.Fatalf("chmod shim target: %v", err)
			}

			err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options())
			if err == nil {
				t.Fatal("Materialize() = nil, want an error for an unusable shim target")
			}
			if !strings.Contains(err.Error(), fx.shimTarget) {
				t.Errorf("error does not name the datamitsu executable %q: %v", fx.shimTarget, err)
			}
			if _, statErr := os.Stat(fx.farmDir); statErr == nil {
				t.Error("a failed bake created a farm directory")
			}
		})
	}
}

// TestMaterializeShimFailureKeepsPreviousFarm is TestMaterializeFailureKeepsPreviousFarm
// for the production entry shape. The previous farm must survive a failed
// rebake: replacing a working toolchain with nothing turns every declared name
// into an exit-127 in every shell on the machine.
func TestMaterializeShimFailureKeepsPreviousFarm(t *testing.T) {
	fx := newFarmFixture(t)
	good := fx.plan(t, nil, []string{"tofu", "prettier"})
	if err := MaterializeWithOptions(good, manifestFor(good, "k1"), fx.options()); err != nil {
		t.Fatalf("first Materialize() error = %v", err)
	}
	before := listFarm(t, fx.farmDir)
	manifestBefore, err := os.ReadFile(fx.manifestPath())
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	// The datamitsu executable goes missing between the first bake and the
	// second — the update-in-place case.
	if err := os.Remove(fx.shimTarget); err != nil {
		t.Fatalf("remove shim target: %v", err)
	}

	broken := fx.plan(t, nil, []string{"kubectl", "helm"})
	var warned []string
	opts := fx.options()
	opts.Warn = func(line string) { warned = append(warned, line) }
	if err := MaterializeWithOptions(broken, manifestFor(broken, "k2"), opts); err == nil {
		t.Fatal("Materialize() = nil, want an error")
	}
	if len(warned) != 1 {
		t.Errorf("warnings = %d, want exactly 1: %v", len(warned), warned)
	}
	// "keeping the previous one" must be true, not just printed.
	if got := listFarm(t, fx.farmDir); !slices.Equal(got, before) {
		t.Errorf("farm changed after a failed bake: %v, want %v", got, before)
	}
	manifestAfter, err := os.ReadFile(fx.manifestPath())
	if err != nil {
		t.Fatalf("read manifest after: %v", err)
	}
	if !slices.Equal(manifestAfter, manifestBefore) {
		t.Error("manifest changed after a failed bake")
	}
}

func TestMaterializeRejectsPathOutsideCacheRoot(t *testing.T) {
	fx := newFarmFixture(t)
	outside := filepath.Join(t.TempDir(), "elsewhere", "bin")

	tests := []struct {
		name    string
		farmDir string
	}{
		{"outside the cache root", outside},
		{"traversal out of the cache root", filepath.Join(fx.cacheRoot, "..", "escape", "bin")},
		{"the cache root itself", fx.cacheRoot},
		{"relative", "relative/bin"},
		{"empty", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan := Plan{RepositoryKind: "", Entries: nil, Excluded: nil, Shadowed: nil, Root: "/repo", FarmDir: tt.farmDir}
			if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err == nil {
				t.Errorf("Materialize(%q) = nil, want an error", tt.farmDir)
			}
			if _, err := os.Stat(tt.farmDir); tt.farmDir != "" && err == nil {
				t.Errorf("Materialize(%q) created the directory anyway", tt.farmDir)
			}
		})
	}
}

func TestMaterializeUsesDefaultCacheRoot(t *testing.T) {
	base := t.TempDir()
	t.Setenv("DATAMITSU_CACHE_DIR", filepath.Join(base, "cache"))

	farmDir, err := env.GetProjectBinPath("/repo")
	if err != nil {
		t.Fatalf("GetProjectBinPath() error = %v", err)
	}
	shim := filepath.Join(base, "datamitsu")
	if err := os.WriteFile(shim, []byte("x"), 0o755); err != nil {
		t.Fatalf("write shim target: %v", err)
	}

	plan := Plan{RepositoryKind: "", Excluded: nil, Shadowed: nil, Root: "/repo", FarmDir: farmDir, Entries: []Entry{{Provider: "", Command: "", Args: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Env: nil, Installed: false, Name: "prettier", Kind: "node", Strategy: StrategyShim}}}
	opts := Options{CacheRoot: "", ManifestPath: "", LockPath: "", ShimTarget: shim, LockTimeout: time.Second, PollInterval: time.Millisecond, Warn: func(string) {}}
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), opts); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(farmDir, "prettier")); err != nil {
		t.Errorf("entry missing from the default-cache-root farm: %v", err)
	}
}

func TestMaterializeIsRepeatable(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu", "kubectl"}, []string{"prettier"})
	m := manifestFor(plan, "k1")

	if err := MaterializeWithOptions(plan, m, fx.options()); err != nil {
		t.Fatalf("first Materialize() error = %v", err)
	}
	first := listFarm(t, fx.farmDir)
	firstManifest, err := os.ReadFile(fx.manifestPath())
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	if err := MaterializeWithOptions(plan, m, fx.options()); err != nil {
		t.Fatalf("second Materialize() error = %v", err)
	}
	second := listFarm(t, fx.farmDir)
	secondManifest, err := os.ReadFile(fx.manifestPath())
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	if len(first) != len(second) {
		t.Fatalf("listings differ in length: %v vs %v", first, second)
	}
	for i := range first {
		if first[i] != second[i] {
			t.Errorf("listing entry %d = %q, want %q", i, second[i], first[i])
		}
	}
	if string(firstManifest) != string(secondManifest) {
		t.Error("manifest bytes differ between two identical bakes")
	}
}

func TestMaterializeNeverLeavesDanglingSymlink(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, []string{"prettier", "spectral"})
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}

	entries, err := os.ReadDir(fx.farmDir)
	if err != nil {
		t.Fatalf("read farm dir: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("farm has %d entries, want 3", len(entries))
	}
	for _, e := range entries {
		path := filepath.Join(fx.farmDir, e.Name())
		if _, err := os.Stat(path); err != nil {
			t.Errorf("farm entry %s is dangling: %v", e.Name(), err)
		}
	}
}

func TestMaterializeRefusesDanglingSymlinkTarget(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := os.Remove(plan.Entries[0].Command); err != nil {
		t.Fatalf("remove target: %v", err)
	}

	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err == nil {
		t.Fatal("Materialize() = nil, want an error for a vanished symlink target")
	}
	if _, err := os.Stat(fx.farmDir); !os.IsNotExist(err) {
		t.Errorf("failed bake created a farm directory anyway: err = %v", err)
	}
}

func TestMaterializeFailureKeepsPreviousFarm(t *testing.T) {
	fx := newFarmFixture(t)
	good := fx.plan(t, []string{"tofu"}, []string{"prettier"})
	if err := MaterializeWithOptions(good, manifestFor(good, "k1"), fx.options()); err != nil {
		t.Fatalf("first Materialize() error = %v", err)
	}
	before := listFarm(t, fx.farmDir)
	manifestBefore, err := os.ReadFile(fx.manifestPath())
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	// A bake that fails midway: the second entry's target vanished from the
	// store between planning and baking.
	broken := fx.plan(t, []string{"kubectl", "helm"}, nil)
	if err := os.Remove(broken.Entries[1].Command); err != nil {
		t.Fatalf("remove target: %v", err)
	}

	var warned []string
	opts := fx.options()
	opts.Warn = func(line string) { warned = append(warned, line) }
	if err := MaterializeWithOptions(broken, manifestFor(broken, "k2"), opts); err == nil {
		t.Fatal("Materialize() = nil, want an error")
	}
	if len(warned) != 1 {
		t.Errorf("warn lines = %v, want exactly one", warned)
	}

	after := listFarm(t, fx.farmDir)
	if len(after) != len(before) {
		t.Fatalf("farm after the failed bake = %v, want the previous %v", after, before)
	}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("farm entry %d = %q, want the previous %q", i, after[i], before[i])
		}
	}
	manifestAfter, err := os.ReadFile(fx.manifestPath())
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if string(manifestAfter) != string(manifestBefore) {
		t.Error("failed bake advanced the manifest; it must keep the previous one")
	}
	if leftovers := stagingDirs(t, fx.parent); len(leftovers) != 0 {
		t.Errorf("failed bake left staging directories behind: %v", leftovers)
	}
}

// stagingDirs returns any leftover staging directories in the per-root dir.
func stagingDirs(t *testing.T, parent string) []string {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatalf("read %s: %v", parent, err)
	}
	var out []string
	for _, e := range entries {
		if len(e.Name()) > 6 && e.Name()[:7] == ".stage-" {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestMaterializeRefusesUnsafeExistingFarm(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if err := os.Chmod(fx.farmDir, 0o777); err != nil {
		t.Fatalf("chmod farm dir: %v", err)
	}

	err := MaterializeWithOptions(plan, manifestFor(plan, "k2"), fx.options())
	if err == nil {
		t.Fatal("Materialize() = nil, want an error for a world-writable farm directory")
	}
	if _, statErr := os.Stat(filepath.Join(fx.farmDir, "tofu")); statErr != nil {
		t.Errorf("refused bake disturbed the existing farm: %v", statErr)
	}
}

// TestFarmUsableAppliesTheMaterializationSafetyRule pins the property that makes
// the refusal above worth anything: a farm materialization will not replace must
// not be activated either. Without it the refusal is only a refusal to rewrite,
// and the unsafe farm goes on PATH through the fallback path.
func TestFarmUsableAppliesTheMaterializationSafetyRule(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if !FarmUsable(fx.farmDir, fx.cacheRoot) {
		t.Fatal("FarmUsable() = false for a farm this bake just wrote")
	}

	if err := os.Chmod(fx.farmDir, 0o777); err != nil {
		t.Fatalf("chmod farm dir: %v", err)
	}
	if FarmUsable(fx.farmDir, fx.cacheRoot) {
		t.Error("FarmUsable() = true for a world-writable farm directory")
	}

	if FarmUsable(filepath.Join(fx.parent, "no-such-farm"), fx.cacheRoot) {
		t.Error("FarmUsable() = true for a farm directory that does not exist")
	}
}

// TestMaterializeRefusesAnUnsafePerRootDirectory covers the level above the
// farm. The farm's own 0700 keeps other accounts out of it, but PATH names the
// farm by path and every exec re-resolves that path: an account that can write
// {cache}/projects/{hash} can rename bin aside and leave its own directory
// there, and it can rewrite the manifest the shim execs from. Neither needs a
// single write inside the farm.
func TestMaterializeRefusesAnUnsafePerRootDirectory(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if err := os.Chmod(fx.parent, 0o777); err != nil {
		t.Fatalf("chmod per-root dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(fx.parent, 0o700) })

	if err := MaterializeWithOptions(plan, manifestFor(plan, "k2"), fx.options()); err == nil {
		t.Fatal("Materialize() = nil, want an error for a world-writable per-root directory")
	}
	if FarmUsable(fx.farmDir, fx.cacheRoot) {
		t.Error("FarmUsable() = true for a farm under a world-writable per-root directory")
	}

	// And the refusal is about that directory alone: restoring it makes both
	// answers correct again, so the check cannot be a blanket failure.
	if err := os.Chmod(fx.parent, 0o700); err != nil {
		t.Fatalf("restore per-root dir: %v", err)
	}
	if !FarmUsable(fx.farmDir, fx.cacheRoot) {
		t.Error("FarmUsable() = false once the per-root directory is owner-only again")
	}
}

// TestMaterializeRefusesAnUnsafeCacheAncestor covers the levels above the
// per-root directory. Checking only {cache}/projects/{hash} moves the hijack one
// component up instead of closing it: an account that can write {cache}/projects
// renames {hash} aside and substitutes bin and manifest together, and an account
// that can write the cache root does the same to projects. The walk therefore
// runs up to and including the cache root, which is the last directory
// datamitsu creates.
func TestMaterializeRefusesAnUnsafeCacheAncestor(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  func(fx farmFixture) string
	}{
		{"the projects directory", func(fx farmFixture) string { return filepath.Dir(fx.parent) }},
		{"the cache root", func(fx farmFixture) string { return fx.cacheRoot }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFarmFixture(t)
			plan := fx.plan(t, []string{"tofu"}, nil)
			if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
				t.Fatalf("Materialize() error = %v", err)
			}

			dir := tc.dir(fx)
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatalf("chmod %s: %v", dir, err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

			if err := MaterializeWithOptions(plan, manifestFor(plan, "k2"), fx.options()); err == nil {
				t.Fatalf("Materialize() = nil, want an error for a world-writable %s", tc.name)
			}
			if FarmUsable(fx.farmDir, fx.cacheRoot) {
				t.Errorf("FarmUsable() = true for a farm under a world-writable %s", tc.name)
			}

			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatalf("restore %s: %v", dir, err)
			}
			if !FarmUsable(fx.farmDir, fx.cacheRoot) {
				t.Errorf("FarmUsable() = false once %s is owner-only again", tc.name)
			}
		})
	}
}

// TestFarmUsableStopsAtTheCacheRoot pins the other half of the walk: it must not
// keep climbing past the cache root into $HOME or a sticky world-writable /tmp,
// where the mode is not datamitsu's to have an opinion about.
func TestFarmUsableStopsAtTheCacheRoot(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}

	above := filepath.Dir(fx.cacheRoot)
	if err := os.Chmod(above, 0o777); err != nil {
		t.Fatalf("chmod %s: %v", above, err)
	}
	t.Cleanup(func() { _ = os.Chmod(above, 0o700) })

	if !FarmUsable(fx.farmDir, fx.cacheRoot) {
		t.Error("FarmUsable() = false for a cache root under a world-writable directory the user owns")
	}
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k2"), fx.options()); err != nil {
		t.Errorf("Materialize() error = %v, want the walk to stop at the cache root", err)
	}
}

func TestMaterializeRefusesNonDirectoryFarmPath(t *testing.T) {
	fx := newFarmFixture(t)
	if err := os.MkdirAll(fx.parent, 0o700); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if err := os.WriteFile(fx.farmDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write file at farm path: %v", err)
	}

	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err == nil {
		t.Fatal("Materialize() = nil, want an error when the farm path is a file")
	}
}

func TestMaterializeRejectsMissingShimTarget(t *testing.T) {
	fx := newFarmFixture(t)
	opts := fx.options()
	opts.ShimTarget = filepath.Join(fx.storeDir, "does-not-exist")

	plan := fx.plan(t, nil, []string{"prettier"})
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), opts); err == nil {
		t.Fatal("Materialize() = nil, want an error for a missing shim target")
	}
}

func TestMaterializeRejectsEntryNameEscapingFarm(t *testing.T) {
	fx := newFarmFixture(t)
	plan := Plan{
		RepositoryKind: "",
		Excluded:       nil,
		Shadowed:       nil,
		Root:           "/repo",
		FarmDir:        fx.farmDir,
		Entries:        []Entry{{Provider: "", Command: "", Args: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Env: nil, Installed: false, Name: "../escaped", Kind: "node", Strategy: StrategyShim}},
	}
	if err := MaterializeWithOptions(plan, manifestFor(plan, "k1"), fx.options()); err == nil {
		t.Fatal("Materialize() = nil, want an error for an escaping entry name")
	}
	if _, err := os.Lstat(filepath.Join(fx.parent, "escaped")); !os.IsNotExist(err) {
		t.Errorf("escaping entry was written outside the farm: err = %v", err)
	}
}

func TestMaterializeConcurrent(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu", "kubectl"}, []string{"prettier"})
	m := manifestFor(plan, "k1")

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Go(func() {
			<-start
			errs[i] = MaterializeWithOptions(plan, m, fx.options())
		})
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("worker %d: Materialize() error = %v", i, err)
		}
	}

	got := listFarm(t, fx.farmDir)
	if len(got) != 3 {
		t.Fatalf("farm listing = %v, want 3 entries", got)
	}
	for _, name := range []string{"tofu", "kubectl", "prettier"} {
		if _, err := os.Stat(filepath.Join(fx.farmDir, name)); err != nil {
			t.Errorf("entry %s missing or dangling after concurrent bakes: %v", name, err)
		}
	}
	if leftovers := stagingDirs(t, fx.parent); len(leftovers) != 0 {
		t.Errorf("concurrent bakes left staging directories behind: %v", leftovers)
	}
	if _, err := os.Stat(filepath.Join(fx.parent, env.ProjectLockFileName)); err != nil {
		t.Errorf("lock file must survive the bake, not be unlinked: %v", err)
	}
}

func TestMaterializePeerWinSkipsRebake(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	m := manifestFor(plan, "k1")

	// Bake once so the manifest a waiting peer would find is already on disk.
	if err := MaterializeWithOptions(plan, m, fx.options()); err != nil {
		t.Fatalf("initial Materialize() error = %v", err)
	}
	info, err := os.Lstat(filepath.Join(fx.farmDir, "tofu"))
	if err != nil {
		t.Fatalf("lstat entry: %v", err)
	}

	// Hold the lock from another open file description, exactly as a peer
	// process would.
	lockPath := filepath.Join(fx.parent, env.ProjectLockFileName)
	held, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock: %v", err)
	}
	defer func() { _ = held.Close() }()
	if err := lockFile(held); err != nil {
		t.Fatalf("lock: %v", err)
	}

	opts := fx.options()
	opts.LockTimeout = 200 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- MaterializeWithOptions(plan, m, opts) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Materialize() error = %v, want a clean peer-won skip", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Materialize() blocked on the lock instead of noticing the peer's manifest")
	}

	after, err := os.Lstat(filepath.Join(fx.farmDir, "tofu"))
	if err != nil {
		t.Fatalf("lstat entry after peer win: %v", err)
	}
	if !os.SameFile(info, after) {
		t.Error("peer-won bake replaced the farm entry instead of leaving it alone")
	}
	unlockFile(held)
}

func TestMaterializeBlocksWhenPeerProducesNothing(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)

	lockPath := filepath.Join(fx.parent, env.ProjectLockFileName)
	if err := os.MkdirAll(fx.parent, 0o700); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	held, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock: %v", err)
	}
	if err := lockFile(held); err != nil {
		t.Fatalf("lock: %v", err)
	}

	opts := fx.options()
	opts.LockTimeout = 50 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- MaterializeWithOptions(plan, manifestFor(plan, "k1"), opts) }()

	// Nothing appears while the lock is held, so the waiter must fall through to
	// blocking and bake as soon as the lock is released.
	time.Sleep(150 * time.Millisecond)
	if _, err := os.Stat(fx.farmDir); !os.IsNotExist(err) {
		t.Errorf("farm baked while a peer held the lock: err = %v", err)
	}
	unlockFile(held)
	_ = held.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Materialize() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Materialize() never completed after the lock was released")
	}
	if _, err := os.Stat(filepath.Join(fx.farmDir, "tofu")); err != nil {
		t.Errorf("entry missing after the blocking path baked: %v", err)
	}
}

func TestMaterializeDefaultWarnWritesOneStderrLine(t *testing.T) {
	fx := newFarmFixture(t)
	plan := fx.plan(t, []string{"tofu"}, nil)
	if err := os.Remove(plan.Entries[0].Command); err != nil {
		t.Fatalf("remove target: %v", err)
	}

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	original := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = original }()

	opts := fx.options()
	opts.Warn = nil
	bakeErr := MaterializeWithOptions(plan, manifestFor(plan, "k1"), opts)
	_ = write.Close()
	os.Stderr = original

	if bakeErr == nil {
		t.Fatal("Materialize() = nil, want an error")
	}
	buf := make([]byte, 4096)
	n, _ := read.Read(buf)
	out := string(buf[:n])
	if n == 0 {
		t.Fatal("default Warn wrote nothing to stderr")
	}
	if count := countNewlines(out); count != 1 {
		t.Errorf("default Warn wrote %d lines to stderr, want exactly 1: %q", count, out)
	}
}

func countNewlines(s string) int {
	n := 0
	for _, r := range s {
		if r == '\n' {
			n++
		}
	}
	return n
}

// The bake must stay silent: the caller's stdout is a shell script being piped
// into eval, and any package-level UI primitive can put a byte on it. Asserting
// on the import graph is what makes that structural rather than a convention.
func TestPackageDoesNotImportUI(t *testing.T) {
	sources, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	fileSet := token.NewFileSet()
	for _, source := range sources {
		name := source.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if strings.HasSuffix(path, "/internal/ui") || strings.Contains(path, "/internal/ui/") {
				t.Errorf("%s imports %s; the farm bake must be silent", name, path)
			}
		}
	}
}
