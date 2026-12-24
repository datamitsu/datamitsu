package ocibundle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/syslist"
	"github.com/datamitsu/datamitsu/internal/target"

	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestLayoutSource_BlobPathRejectsBadDigests(t *testing.T) {
	s := newLayoutSource(t.TempDir())
	for _, bad := range []string{
		"md5:" + strings.Repeat("ab", 16),
		"sha256:short",
		"sha256:" + strings.Repeat("zz", 32), // not hex
	} {
		if _, err := s.blobPath(bad); err == nil {
			t.Errorf("blobPath(%q) = nil, want error", bad)
		}
	}
	good := "sha256:" + strings.Repeat("ab", 32)
	if _, err := s.blobPath(good); err != nil {
		t.Errorf("blobPath(%q) = %v, want nil", good, err)
	}
}

func TestLayoutSource_ManifestMissingFile(t *testing.T) {
	s := newLayoutSource(t.TempDir())
	_, err := s.manifest(context.Background(), sha256DigestOf([]byte("absent")))
	if err == nil {
		t.Fatal("expected error reading an absent manifest blob")
	}
}

func TestLayoutSource_ManifestVerifiesAndOversize(t *testing.T) {
	dir := t.TempDir()
	blobDir := filepath.Join(dir, "blobs", "sha256")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"schemaVersion":2}`)
	digest := sha256DigestOf(body)
	if err := os.WriteFile(filepath.Join(blobDir, sha256Hex(body)), body, 0o644); err != nil {
		t.Fatal(err)
	}

	s := newLayoutSource(dir)
	got, err := s.manifest(context.Background(), digest)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if string(got) != string(body) {
		t.Errorf("manifest = %q, want %q", got, body)
	}

	// Bytes stored under a digest they do not hash to must be rejected.
	wrongDigest := sha256DigestOf([]byte("different"))
	if err := os.WriteFile(filepath.Join(blobDir, sha256Hex([]byte("different"))), body, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.manifest(context.Background(), wrongDigest); err == nil {
		t.Error("manifest with mismatched content must fail verification")
	}
}

func TestLayoutSource_BlobMissingFile(t *testing.T) {
	s := newLayoutSource(t.TempDir())
	desc := ocispec.Descriptor{MediaType: "", URLs: nil, Annotations: nil, Data: nil, Platform: nil, ArtifactType: "", Digest: godigest.Digest("sha256:" + strings.Repeat("ab", 32)), Size: 1}
	if _, err := s.blob(context.Background(), desc, t.TempDir(), "x"); err == nil {
		t.Fatal("expected error reading an absent blob file")
	}
}

func TestLayoutSource_BlobSizeMismatch(t *testing.T) {
	dir := t.TempDir()
	blobDir := filepath.Join(dir, "blobs", "sha256")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("payload bytes")
	if err := os.WriteFile(filepath.Join(blobDir, sha256Hex(payload)), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	s := newLayoutSource(dir)
	desc := ocispec.Descriptor{MediaType: "", URLs: nil, Annotations: nil, Data: nil, Platform: nil, ArtifactType: "", Digest: godigest.Digest("sha256:" + sha256Hex(payload)), Size: int64(len(payload)) + 99}
	if _, err := s.blob(context.Background(), desc, t.TempDir(), "x"); err == nil {
		t.Fatal("expected size-mismatch error")
	}
}

func TestSeedFromLayout_MissingDirectory(t *testing.T) {
	testStore(t)
	err := SeedFromLayout(context.Background(), &config.Config{Name: "", Version: "", Apps: nil, Bundles: nil, AI: nil, Runtimes: nil, ManagedConfigs: nil, EjectConfigs: nil, ProjectTypes: nil, Tools: nil, Execution: nil, InitCommands: nil, IgnoreRules: nil, SharedStorage: nil, OCI: nil, Parsers: nil, Lsp: nil},
		filepath.Join(t.TempDir(), "does-not-exist"), sha256DigestOf([]byte("x")), nil, Options{Needed: nil, NeededRuntimes: nil, RequireRequested: false})
	if err == nil {
		t.Fatal("expected error for a missing layout directory")
	}
}

func TestSeedFromLayout_PathIsNotADirectory(t *testing.T) {
	testStore(t)
	file := filepath.Join(t.TempDir(), "regular.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := SeedFromLayout(context.Background(), &config.Config{Name: "", Version: "", Apps: nil, Bundles: nil, AI: nil, Runtimes: nil, ManagedConfigs: nil, EjectConfigs: nil, ProjectTypes: nil, Tools: nil, Execution: nil, InitCommands: nil, IgnoreRules: nil, SharedStorage: nil, OCI: nil, Parsers: nil, Lsp: nil}, file, sha256DigestOf([]byte("x")), nil, Options{Needed: nil, NeededRuntimes: nil, RequireRequested: false})
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("expected not-a-directory error, got %v", err)
	}
}

func TestPlaceSubtree_DestinationAlreadyExistsDropsStaged(t *testing.T) {
	root := t.TempDir()
	identity := ".bin/tool/" + strings.Repeat("a", 32)
	staged := filepath.Join(root, "tmp", "staged")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, filepath.FromSlash(identity))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := placeSubtree(staged, dest, identity, root, nil); err != nil {
		t.Fatalf("placeSubtree: %v", err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Error("staged copy should have been removed after losing the race")
	}
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("destination should remain: %v", err)
	}
}

func TestPlaceSubtree_RenamesIntoFreshDest(t *testing.T) {
	root := t.TempDir()
	identity := ".bin/tool/" + strings.Repeat("b", 32)
	staged := filepath.Join(root, "tmp", "staged")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "f"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, filepath.FromSlash(identity))
	if err := placeSubtree(staged, dest, identity, root, nil); err != nil {
		t.Fatalf("placeSubtree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "f")); err != nil {
		t.Errorf("renamed content missing: %v", err)
	}
}

func TestRemoveStaged(t *testing.T) {
	staged := filepath.Join(t.TempDir(), "staged")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := removeStaged(staged); err != nil {
		t.Fatalf("removeStaged: %v", err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Error("removeStaged did not remove the directory")
	}
}

func TestWriteMarker_MkdirFailure(t *testing.T) {
	// A regular file where the store root must hold the marker directory makes
	// MkdirAll fail.
	base := t.TempDir()
	storeRoot := filepath.Join(base, "store")
	if err := os.WriteFile(storeRoot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeMarker(storeRoot, "ref", sha256DigestOf([]byte("x")), []string{".bin/x"})
	if err == nil {
		t.Fatal("expected marker mkdir failure when the store root is a file")
	}
}

func TestRuntimeAppKind(t *testing.T) {
	cases := []struct {
		name    string
		app     binmanager.App
		wantOK  bool
		wantRef config.RuntimeKind
	}{
		{"bun", binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Bun: &binmanager.AppConfigBun{PackageName: "", Version: "", BinPath: "", LockFile: "", Dependencies: nil, Runtime: "bun"}}, true, config.RuntimeKindBun},
		{"uv", binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Uv: &binmanager.AppConfigUV{Dependencies: nil, PackageName: "", Version: "", LockFile: "", RequiresPython: "", Runtime: "uv"}}, true, config.RuntimeKindUV},
		{"node", binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Node: &binmanager.AppConfigNode{PackageName: "", Version: "", BinPath: "", LockFile: "", Dependencies: nil, Runtime: "node"}}, true, config.RuntimeKindNode},
		{"jvm", binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Jvm: &binmanager.AppConfigJVM{JarURL: "", JarHash: "", Version: "", MainClass: "", Runtime: "jvm"}}, true, config.RuntimeKindJVM},
		{"go", binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Go: &binmanager.AppConfigGo{PackageName: "", Version: "", LockFile: "", Runtime: "go"}}, true, config.RuntimeKindGo},
		{"binary not a runtime app", binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Binary: &binmanager.AppConfigBinary{Binaries: nil, Version: ""}}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, _, ok := runtimeAppKind(tc.app)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && kind != tc.wantRef {
				t.Errorf("kind = %q, want %q", kind, tc.wantRef)
			}
		})
	}
}

func TestSubtreeRel_OutsideStoreRootRejected(t *testing.T) {
	store := filepath.Join(t.TempDir(), "store")
	if _, err := subtreeRel(store, store); err == nil {
		t.Error("subtreeRel of the store root itself should fail")
	}
	if _, err := subtreeRel(store, filepath.Join(filepath.Dir(store), "elsewhere")); err == nil {
		t.Error("subtreeRel of a sibling path should fail")
	}
	rel, err := subtreeRel(store, filepath.Join(store, ".bin", "tool", "hash"))
	if err != nil {
		t.Fatalf("subtreeRel of an in-store path: %v", err)
	}
	if rel != ".bin/tool/hash" {
		t.Errorf("rel = %q, want .bin/tool/hash", rel)
	}
}

// binaryReVerifyConfig builds a config with one single-file binary app for the
// host target so buildReVerifyIndex can resolve and index it.
func binaryReVerifyConfig(t *testing.T) *config.Config {
	t.Helper()
	host := target.HostTarget()
	return &config.Config{
		Name:           "",
		Version:        "",
		Bundles:        nil,
		AI:             nil,
		Runtimes:       nil,
		ManagedConfigs: nil,
		EjectConfigs:   nil,
		ProjectTypes:   nil,
		Tools:          nil,
		Execution:      nil,
		InitCommands:   nil,
		IgnoreRules:    nil,
		SharedStorage:  nil,
		OCI:            nil,
		Parsers:        nil,
		Lsp:            nil,
		Apps: binmanager.MapOfApps{
			"tool": {
				Lazy:               false,
				Description:        "",
				VersionCheck:       nil,
				DependsOn:          nil,
				OfficialURL:        "",
				OfficialURLDerived: false,
				Bun:                nil,
				Uv:                 nil,
				Node:               nil,
				Jvm:                nil,
				Go:                 nil,
				Shell:              nil,
				Env:                nil,
				RuntimeEnv:         nil,
				Caches:             nil,
				Files:              nil,
				Links:              nil,
				Archives:           nil,
				Prepare:            nil,
				Required:           true,
				Binary: &binmanager.AppConfigBinary{
					Version: "",
					Binaries: binmanager.MapOfBinaries{
						syslist.OsType(host.OS): {
							syslist.ArchType(host.Arch): {
								string(host.Libc): binmanager.BinaryOsArchInfo{
									Auth:        nil,
									BinaryPath:  nil,
									ExtractDir:  false,
									URL:         "https://example.invalid/tool",
									Hash:        sha256Hex([]byte("tool payload")),
									ContentType: binmanager.BinContentTypeBinary,
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestBuildSubtreeIndex_IndexesBinaryApp(t *testing.T) {
	storeRoot := testStore(t)
	cfg := binaryReVerifyConfig(t)

	index := buildSubtreeIndex(cfg, storeRoot)
	if len(index) != 1 {
		t.Fatalf("index entries = %d, want 1 (the single-file binary)", len(index))
	}
	for _, spec := range index {
		if spec.owner != "tool" {
			t.Errorf("owner = %q, want tool", spec.owner)
		}
		if spec.sha256 != sha256Hex([]byte("tool payload")) {
			t.Errorf("sha256 = %q, want the published hash", spec.sha256)
		}
		if !spec.executable || !spec.verifyHash || spec.relPath != singleFileCommand("tool") {
			t.Errorf("unexpected readiness and verification requirements: %+v", spec)
		}
	}
}

func TestExpectedSubtrees_BinaryAppPath(t *testing.T) {
	storeRoot := testStore(t)
	cfg := binaryReVerifyConfig(t)

	expected := expectedSubtrees(cfg, storeRoot, []string{"tool"}, nil)
	if len(expected) != 1 {
		t.Fatalf("expected subtrees = %v, want exactly one for the binary app", expected)
	}
	for subtree, owner := range expected {
		if owner != "tool" {
			t.Errorf("owner = %q, want tool", owner)
		}
		if !strings.HasPrefix(subtree, ".bin/tool/") {
			t.Errorf("subtree = %q, want a .bin/tool/ path", subtree)
		}
	}
}

func TestExpectedSubtrees_UnknownAndShellAppsContributeNothing(t *testing.T) {
	storeRoot := testStore(t)
	cfg := &config.Config{
		Name:           "",
		Version:        "",
		Bundles:        nil,
		AI:             nil,
		Runtimes:       nil,
		ManagedConfigs: nil,
		EjectConfigs:   nil,
		ProjectTypes:   nil,
		Tools:          nil,
		Execution:      nil,
		InitCommands:   nil,
		IgnoreRules:    nil,
		SharedStorage:  nil,
		OCI:            nil,
		Parsers:        nil,
		Lsp:            nil,
		Apps: binmanager.MapOfApps{
			"shellapp": {Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Shell: &binmanager.AppConfigShell{Name: "", Args: nil}},
		},
	}
	// "unknown" is not in cfg.Apps; "shellapp" is a shell app — both skipped.
	expected := expectedSubtrees(cfg, storeRoot, []string{"unknown", "shellapp"}, nil)
	if len(expected) != 0 {
		t.Errorf("expected = %v, want empty (unknown + shell apps contribute nothing)", expected)
	}
}

func TestExecuteSeedClassifiesLocalLayoutErrors(t *testing.T) {
	result := ExecuteSeed(context.Background(), SeedRequest{StoreRoot: "", CacheRoot: "", Config: nil, Ref: nil, Options: Options{Needed: nil, NeededRuntimes: nil, RequireRequested: false}, Digest: "", Signer: nil, Layout: filepath.Join(t.TempDir(), "missing")})
	if result.Error == "" || result.Changed || result.Fatal || result.NoPlatform || result.Incomplete {
		t.Fatalf("missing layout result = %+v", result)
	}
}
