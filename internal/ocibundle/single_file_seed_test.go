package ocibundle

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// fullSeedOptions is a full pull: no needed set, nothing required.
func fullSeedOptions() Options {
	return Options{Needed: nil, NeededRuntimes: nil, RequireRequested: false}
}

func TestSeed_SingleFileRejectsUnexpectedSiblings(t *testing.T) {
	payload := []byte("the published binary")
	cases := []struct {
		name    string
		skip    bool
		sibling func(dir, command string) tarEntry
	}{
		{
			name: "text file",
			skip: false,
			sibling: func(dir, _ string) tarEntry {
				return fileEntry(dir+"/NOTES.txt", []byte("harmless text\n"))
			},
		},
		{
			name: "empty directory",
			skip: false,
			sibling: func(dir, _ string) tarEntry {
				return dirEntry(dir + "/extra/")
			},
		},
		{
			name: "symlink to the executable",
			skip: runtime.GOOS == "windows",
			sibling: func(dir, command string) tarEntry {
				return tarEntry{content: nil, linkname: command, name: dir + "/alias", typeflag: tar.TypeSymlink, mode: 0o777}
			},
		},
		{
			name: "hard link to the executable",
			skip: false,
			sibling: func(dir, command string) tarEntry {
				return tarEntry{content: nil, linkname: dir + "/" + command, name: dir + "/copy", typeflag: tar.TypeLink, mode: 0o755}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skip("symlinks need privileges on this platform")
			}
			storeRoot := testStore(t)
			cfg, subtrees := testBinaryConfig(t, map[string][]byte{"tool": payload})
			subtree := subtrees["tool"]
			command := testBinaryCommandRel(subtree)
			dir := strings.TrimPrefix(testBuilderRoot, "/") + "/" + subtree

			// The executable itself is valid: it matches the published SHA-256.
			layer := subtreeLayer(t, subtree, []tarEntry{
				fileEntry(dir+"/"+command, payload),
				tc.sibling(dir, command),
			})
			src := newFakeSource()
			digest := src.addManifest(t, []ocispec.Descriptor{src.addLayer(layer, subtree)}, nil)

			_, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil, fullSeedOptions())
			if err == nil {
				t.Fatal("expected an integrity error for an entry beside the executable, got nil")
			}
			if !errors.Is(err, errIntegrity) {
				t.Errorf("errors.Is(%v, errIntegrity) = false, want true", err)
			}
			if !IsFatalSeedError(err) {
				t.Errorf("IsFatalSeedError(%v) = false, want true", err)
			}
			if _, statErr := os.Lstat(filepath.Join(storeRoot, filepath.FromSlash(subtree))); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("rejected layer must not be published; Lstat error = %v", statErr)
			}
			if markerExists(storeRoot, digest) {
				t.Error("failed pull must not write the marker")
			}
		})
	}
}

func TestSeed_SingleFileReadinessRejectsStoredSiblings(t *testing.T) {
	storeRoot := testStore(t)
	payload := []byte("the published binary")
	cfg, subtrees := testBinaryConfig(t, map[string][]byte{"tool": payload})
	subtree := subtrees["tool"]

	src := newFakeSource()
	digest := src.addManifest(t, []ocispec.Descriptor{
		src.addLayer(binaryLayer(t, subtree, payload), subtree),
	}, nil)
	if _, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil, fullSeedOptions()); err != nil {
		t.Fatalf("initial seed: %v", err)
	}

	index := buildSubtreeIndex(cfg, storeRoot)
	if !index[subtree].executable {
		t.Fatalf("subtree %q is not indexed as a single-file executable", subtree)
	}
	if !index.subtreeReady(storeRoot, subtree) {
		t.Fatal("a freshly seeded single-file installation should be ready")
	}

	dest := filepath.Join(storeRoot, filepath.FromSlash(subtree))
	sibling := filepath.Join(dest, "NOTES.txt")
	if err := os.WriteFile(sibling, []byte("planted after seeding\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if index.subtreeReady(storeRoot, subtree) {
		t.Error("an installation holding an extra entry must not be ready")
	}
	if index.markerSatisfied(storeRoot, digest) {
		t.Error("the full-pull marker must not mask an installation holding an extra entry")
	}
	if allSubtreesPresent(storeRoot, map[string]string{subtree: "tool"}, index) {
		t.Error("the demand-driven fast path must not mask an installation holding an extra entry")
	}

	before := src.blobCalls.Load()
	opts := Options{Needed: []string{"tool"}, NeededRuntimes: nil, RequireRequested: true}
	if _, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil, opts); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	if got := src.blobCalls.Load(); got != before+1 {
		t.Fatalf("blob calls after planting a sibling = %d, want %d", got, before+1)
	}
	if _, err := os.Lstat(sibling); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("planted sibling must be gone after reseeding; Lstat error = %v", err)
	}
	restored, err := os.ReadFile(filepath.Join(dest, testBinaryCommandRel(subtree)))
	if err != nil || string(restored) != string(payload) {
		t.Fatalf("restored executable = %q, err = %v", restored, err)
	}
	if !index.subtreeReady(storeRoot, subtree) {
		t.Error("the reseeded installation should be ready")
	}
}

// legacySingleFileSubtree is the store target where cores before the named single-file layout
// published app: the bare file .bin/<app>/<configHash>, a sibling of the current target.
func legacySingleFileSubtree(t *testing.T, cfg *config.Config, storeRoot, app, current string) string {
	t.Helper()
	abs, ok, err := binmanager.New(cfg.Apps, nil, nil).LegacySingleFileStorePath(app)
	if err != nil || !ok {
		t.Fatalf("LegacySingleFileStorePath(%s) = %v, %v", app, ok, err)
	}
	rel, err := subtreeRel(storeRoot, abs)
	if err != nil {
		t.Fatal(err)
	}
	if rel == current || path.Dir(rel) != path.Dir(current) {
		t.Fatalf("legacy target %q must be a distinct sibling of the current target %q", rel, current)
	}
	if err := validateSubtree(rel); err != nil {
		t.Fatalf("legacy target %q is not a valid layer annotation: %v", rel, err)
	}
	return rel
}

// legacyLayer builds a layer the way bundles for the older layout carried a single-file binary:
// the executable as a bare file at the subtree itself.
func legacyLayer(t *testing.T, subtree string, payload []byte) []byte {
	t.Helper()
	prefix := strings.TrimPrefix(testBuilderRoot, "/")
	return subtreeLayer(t, subtree, []tarEntry{fileEntry(prefix+"/"+subtree, payload)})
}

// binEntries lists what the store holds under .bin/<app>.
func binEntries(t *testing.T, storeRoot, app string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(storeRoot, ".bin", app))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestSeed_LegacySingleFileLayerIsNeverInstalled(t *testing.T) {
	storeRoot := testStore(t)
	payload := []byte("the published binary")
	otherPayload := []byte("another published binary")
	cfg, subtrees := testBinaryConfig(t, map[string][]byte{"tool": payload, "other": otherPayload})
	legacy := legacySingleFileSubtree(t, cfg, storeRoot, "tool", subtrees["tool"])

	src := newFakeSource()
	digest := src.addManifest(t, []ocispec.Descriptor{
		annotateApp(src.addLayer(legacyLayer(t, legacy, payload), legacy), "tool"),
		annotateApp(src.addLayer(binaryLayer(t, subtrees["other"], otherPayload), subtrees["other"]), "other"),
	}, nil)

	// A full pull refuses the bundle before fetching any layer, and says how to fix it.
	_, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil, fullSeedOptions())
	if !errors.Is(err, errIncomplete) {
		t.Fatalf("full seed error = %v, want errIncomplete", err)
	}
	if IsFatalSeedError(err) {
		t.Error("a bundle built for an older core is not an integrity violation")
	}
	for _, want := range []string{"tool", legacy, "rebuild", "re-pin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("full seed error %q does not mention %q", err, want)
		}
	}
	if got := src.blobCalls.Load(); got != 0 {
		t.Errorf("blob calls = %d, want 0", got)
	}
	if names := binEntries(t, storeRoot, "tool"); len(names) != 0 {
		t.Errorf(".bin/tool holds %v, want nothing written", names)
	}
	if names := binEntries(t, storeRoot, "other"); len(names) != 0 {
		t.Errorf(".bin/other holds %v, want nothing written", names)
	}
	if markerExists(storeRoot, digest) {
		t.Error("a refused full pull must not write the marker")
	}

	// An automatic pull for the app ignores the old layer and leaves the app to the network path.
	changed, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil,
		Options{Needed: []string{"tool"}, NeededRuntimes: nil, RequireRequested: false})
	if err != nil || changed {
		t.Fatalf("automatic pull = changed %v, err %v; want an unchanged store and no error", changed, err)
	}
	if got := src.blobCalls.Load(); got != 0 {
		t.Errorf("blob calls = %d, want 0", got)
	}
	if names := binEntries(t, storeRoot, "tool"); len(names) != 0 {
		t.Errorf(".bin/tool holds %v, want the old layer never installed", names)
	}

	// An explicit request names the old layer and the rebuild it needs.
	_, err = seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil,
		Options{Needed: []string{"tool"}, NeededRuntimes: nil, RequireRequested: true})
	if !errors.Is(err, errIncomplete) {
		t.Fatalf("explicit request error = %v, want errIncomplete", err)
	}
	for _, want := range []string{subtrees["tool"], legacy, "older", "rebuild"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("explicit request error %q does not mention %q", err, want)
		}
	}
	if got := src.blobCalls.Load(); got != 0 {
		t.Errorf("blob calls = %d, want 0", got)
	}

	// A current layer of another app in the same bundle still seeds on demand.
	if _, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil,
		Options{Needed: []string{"other"}, NeededRuntimes: nil, RequireRequested: true}); err != nil {
		t.Fatalf("seeding the unrelated app: %v", err)
	}
	if got := src.blobCalls.Load(); got != 1 {
		t.Errorf("blob calls = %d, want 1", got)
	}
	index := buildSubtreeIndex(cfg, storeRoot)
	if !index.subtreeReady(storeRoot, subtrees["other"]) {
		t.Error("the unrelated app should be ready")
	}
	if names := binEntries(t, storeRoot, "tool"); len(names) != 0 {
		t.Errorf(".bin/tool holds %v, want the old layer never installed", names)
	}
}

func TestSeed_DemandDrivenSeedsCurrentLayerBesideLegacyDuplicate(t *testing.T) {
	storeRoot := testStore(t)
	payload := []byte("the published binary")
	cfg, subtrees := testBinaryConfig(t, map[string][]byte{"tool": payload})
	current := subtrees["tool"]
	legacy := legacySingleFileSubtree(t, cfg, storeRoot, "tool", current)

	src := newFakeSource()
	digest := src.addManifest(t, []ocispec.Descriptor{
		src.addLayer(legacyLayer(t, legacy, payload), legacy),
		src.addLayer(binaryLayer(t, current, payload), current),
	}, nil)

	if _, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil,
		Options{Needed: []string{"tool"}, NeededRuntimes: nil, RequireRequested: true}); err != nil {
		t.Fatalf("demand-driven seed: %v", err)
	}
	if got := src.blobCalls.Load(); got != 1 {
		t.Errorf("blob calls = %d, want 1 (the current layer only)", got)
	}
	index := buildSubtreeIndex(cfg, storeRoot)
	if !index.subtreeReady(storeRoot, current) {
		t.Error("the current layer should be seeded and ready")
	}
	if names := binEntries(t, storeRoot, "tool"); len(names) != 1 || names[0] != path.Base(current) {
		t.Errorf(".bin/tool holds %v, want only %s", names, path.Base(current))
	}

	// A full pull of the same bundle still refuses it: its marker would record the old layer.
	_, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil, fullSeedOptions())
	if !errors.Is(err, errIncomplete) || !strings.Contains(err.Error(), legacy) {
		t.Fatalf("full seed error = %v, want errIncomplete naming %s", err, legacy)
	}
	if got := src.blobCalls.Load(); got != 1 {
		t.Errorf("blob calls = %d, want 1", got)
	}
	if markerExists(storeRoot, digest) {
		t.Error("a refused full pull must not write the marker")
	}
}

// writeLegacyState leaves behind what an older core's full pull of an old bundle did: the bare
// executable at the old target and the marker recording it.
func writeLegacyState(t *testing.T, storeRoot, legacy, digest string, payload []byte) (legacyFile string, marker []byte) {
	t.Helper()
	legacyFile = filepath.Join(storeRoot, filepath.FromSlash(legacy))
	if err := os.MkdirAll(filepath.Dir(legacyFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyFile, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(storeRoot, "test/bundle", digest, []string{legacy}); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(markerPath(storeRoot, digest))
	if err != nil {
		t.Fatal(err)
	}
	return legacyFile, marker
}

func TestSeed_LegacySeedMarkerDoesNotClaimReadiness(t *testing.T) {
	storeRoot := testStore(t)
	payload := []byte("the published binary")
	cfg, subtrees := testBinaryConfig(t, map[string][]byte{"tool": payload})
	legacy := legacySingleFileSubtree(t, cfg, storeRoot, "tool", subtrees["tool"])

	src := newFakeSource()
	digest := src.addManifest(t, []ocispec.Descriptor{
		src.addLayer(legacyLayer(t, legacy, payload), legacy),
	}, nil)
	legacyFile, markerBefore := writeLegacyState(t, storeRoot, legacy, digest, payload)

	index := buildSubtreeIndex(cfg, storeRoot)
	if index.subtreeReady(storeRoot, legacy) {
		t.Error("a target in the older single-file layout must never be ready")
	}
	if index.markerSatisfied(storeRoot, digest) {
		t.Error("a marker recording the older layout must not claim the bundle is seeded")
	}

	_, err := seedFromChanged(context.Background(), cfg, src, "test/bundle", digest, nil, fullSeedOptions())
	if !errors.Is(err, errIncomplete) {
		t.Fatalf("re-run of the full seed = %v, want errIncomplete", err)
	}
	for _, want := range []string{legacy, "rebuild", "re-pin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if got := src.blobCalls.Load(); got != 0 {
		t.Errorf("blob calls = %d, want 0", got)
	}
	if markerAfter, err := os.ReadFile(markerPath(storeRoot, digest)); err != nil || string(markerAfter) != string(markerBefore) {
		t.Errorf("marker changed: %q, %v", markerAfter, err)
	}
	if got, err := os.ReadFile(legacyFile); err != nil || string(got) != string(payload) {
		t.Errorf("old entry changed: %q, %v", got, err)
	}
	if names := binEntries(t, storeRoot, "tool"); len(names) != 1 || names[0] != path.Base(legacy) {
		t.Errorf(".bin/tool holds %v, want only the old entry %s", names, path.Base(legacy))
	}
	if index.subtreeReady(storeRoot, subtrees["tool"]) {
		t.Error("the current target must not appear ready")
	}
}

func TestBundleStatus_LegacySeedMarkerIsNotSeeded(t *testing.T) {
	storeRoot := testStore(t)
	payload := []byte("the published binary")
	cfg, subtrees := testBinaryConfig(t, map[string][]byte{"tool": payload})
	legacy := legacySingleFileSubtree(t, cfg, storeRoot, "tool", subtrees["tool"])

	manifest := ocispec.Manifest{
		SchemaVersion: 0,
		ArtifactType:  "",
		Config:        ocispec.Descriptor{MediaType: "", Digest: "", Size: 0, URLs: nil, Annotations: nil, Data: nil, Platform: nil, ArtifactType: ""},
		Subject:       nil,
		MediaType:     ocispec.MediaTypeImageManifest,
		Annotations:   map[string]string{AnnotationStoreRoot: testBuilderRoot},
		Layers: []ocispec.Descriptor{{
			URLs:         nil,
			Data:         nil,
			Platform:     nil,
			ArtifactType: "",
			MediaType:    mediaTypeOCILayerGzip,
			Digest:       godigest.Digest(sha256DigestOf(payload)),
			Size:         int64(len(payload)),
			Annotations: map[string]string{
				AnnotationSubtree: legacy,
				AnnotationKind:    "binary",
				AnnotationApp:     "tool",
			},
		}},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256DigestOf(raw)
	seedManifestCache(t, digest, raw)
	writeLegacyState(t, storeRoot, legacy, digest, payload)
	cfg.OCI = &config.OCIRef{Signer: nil, Ref: "registry.invalid/owner/repo", Digest: digest}

	status, err := BundleStatus(context.Background(), cfg)
	if err != nil {
		t.Fatalf("BundleStatus: %v", err)
	}
	if status.Seeded {
		t.Error("Seeded = true for a marker recording the older single-file layout")
	}
	if len(status.Layers) != 1 || status.Layers[0].Subtree != legacy || status.Layers[0].Present {
		t.Errorf("Layers = %+v, want the old layer reported not present", status.Layers)
	}
	for _, app := range status.Apps {
		if app.App == "tool" && (app.Covered || app.Present) {
			t.Errorf("tool coverage = %+v, want neither covered nor present", app)
		}
	}
}
