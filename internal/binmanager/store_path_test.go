package binmanager

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/datamitsu/datamitsu/internal/digest"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/datamitsu/datamitsu/internal/syslist"
	"github.com/datamitsu/datamitsu/internal/target"
)

const (
	helperProcessEnv    = "BINMANAGER_TEST_HELPER_PROCESS"
	helperProcessMarker = "binmanager helper process ran"
	helperExecutableTag = "binmanager helper executable: "
)

func TestBinaryStorePath(t *testing.T) {
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	install := binaryStorePath("tool", "abc123")
	if filepath.Base(install) != "abc123" || filepath.Base(filepath.Dir(install)) != "tool" {
		t.Fatalf("installation = %q, want .bin/tool/abc123", install)
	}
	tests := []struct {
		goos       string
		extractDir bool
		want       string
	}{
		{goos: "linux", extractDir: false, want: filepath.Join(install, "tool")},
		{goos: "darwin", extractDir: false, want: filepath.Join(install, "tool")},
		{goos: "windows", extractDir: false, want: filepath.Join(install, "tool.exe")},
		{goos: "linux", extractDir: true, want: filepath.Join(install, "bin", "tool")},
		{goos: "windows", extractDir: true, want: filepath.Join(install, "bin", "tool")},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/extractDir=%v", tt.goos, tt.extractDir), func(t *testing.T) {
			info := BinaryOsArchInfo{Auth: nil, URL: "", Hash: "", ContentType: "", BinaryPath: new("bin/tool"), ExtractDir: tt.extractDir}
			got, err := installedCommandPath("tool", install, info, tt.goos)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("installedCommandPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

// singleFileFixture serves content as the host platform's build of a single-file binary app.
func singleFileFixture(t *testing.T, app string, content []byte, contentType BinContentType, binaryPath *string) *BinManager {
	t.Helper()
	bm, _ := singleFileFixtureRequests(t, app, content, contentType, binaryPath)
	return bm
}

// singleFileFixtureRequests is singleFileFixture that also counts the requests its server receives,
// so a test can tell that nothing was downloaded.
func singleFileFixtureRequests(t *testing.T, app string, content []byte, contentType BinContentType, binaryPath *string) (*BinManager, *atomic.Int64) {
	t.Helper()
	requests := new(atomic.Int64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(content)
	}))
	t.Cleanup(server.Close)
	return singleFileFixtureForURL(t, app, server.URL, content, contentType, binaryPath), requests
}

func singleFileFixtureForURL(t *testing.T, app, url string, content []byte, contentType BinContentType, binaryPath *string) *BinManager {
	t.Helper()
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	osType, err := syslist.GetOsTypeFromString(runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	archType, err := syslist.GetArchTypeFromString(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	libc := string(target.DetectHost(context.Background()).Libc)
	info := BinaryOsArchInfo{Auth: nil, URL: url, Hash: digest.SHA256Of(content).Hex(), ContentType: contentType, BinaryPath: binaryPath, ExtractDir: false}
	return New(MapOfApps{
		app: App{
			Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false,
			Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil,
			Files: nil, Links: nil, Archives: nil, Prepare: nil, Required: true,
			Binary: &AppConfigBinary{Version: "", Binaries: MapOfBinaries{osType: {archType: {libc: info}}}},
		},
	}, nil, nil)
}

// TestBinaryAppHelperProcess is not a test: TestExecDownloadedBinary downloads this test binary as
// a binary app and runs it with helperProcessEnv set, which lands here. It reports the name of
// the file the kernel started, which no argv[0] can change.
func TestBinaryAppHelperProcess(t *testing.T) {
	if os.Getenv(helperProcessEnv) != "1" {
		t.Skip("helper process for TestExecDownloadedBinary")
	}
	name := "unknown"
	if self, err := os.Executable(); err == nil {
		name = filepath.Base(self)
	}
	fmt.Println(helperProcessMarker)
	fmt.Println(helperExecutableTag + name)
	os.Exit(0)
}

// TestExecDownloadedBinary installs a real executable of the host platform as a binary app and
// runs it through the same path every tool invocation takes. The fixtures elsewhere serve shell
// scripts, which only a POSIX host can execute, so on Windows nothing else starts a binary app.
func TestExecDownloadedBinary(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() = %v", err)
	}
	content, err := os.ReadFile(self)
	if err != nil {
		t.Fatalf("read test binary: %v", err)
	}
	bm := singleFileFixture(t, "helper", content, BinContentTypeBinary, nil)
	t.Setenv(helperProcessEnv, "1")

	out, err := bm.ExecCaptured(context.Background(), "helper", []string{"-test.run=^TestBinaryAppHelperProcess$"})
	if err != nil {
		t.Fatalf("ExecCaptured() = %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, helperProcessMarker) {
		t.Errorf("output = %q, want it to contain %q", out, helperProcessMarker)
	}
	want := BinaryCommandFileName("helper", runtime.GOOS)
	if !strings.Contains(out, helperExecutableTag+want+"\n") {
		t.Errorf("output = %q, want the process started as %q", out, want)
	}

	install, err := bm.ComputeInstallPath("helper")
	if err != nil {
		t.Fatal(err)
	}
	command, err := bm.getBinaryPath("helper")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(command) != install || filepath.Base(command) != want || !isStoreIdentity(filepath.Base(install)) {
		t.Errorf("command = %q, installation = %q; want %s inside a content-addressed directory", command, install, want)
	}
	if info, err := os.Lstat(command); err != nil || !info.Mode().IsRegular() {
		t.Errorf("command %q is not a regular file: %v", command, err)
	}
}

// One file selected from an archive is installed under the app's name, not the archive's.
func TestArchiveSelectedFileRunsUnderAppName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture command is a shell script")
	}
	archive := filepath.Join(t.TempDir(), "tool.tar.gz")
	writeTarGzWithModes(t, archive, []archiveEntry{
		{name: "pkg-1.0/bin/upstream-name", content: "#!/bin/sh\nprintf '%s\\n' \"${0##*/}\"\n", mode: 0o755},
	})
	content, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	bm := singleFileFixture(t, "renamed", content, BinContentTypeTarGz, new("pkg-1.0/bin/upstream-name"))
	out, err := bm.ExecCaptured(context.Background(), "renamed", nil)
	if err != nil {
		t.Fatalf("ExecCaptured() = %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "renamed\n") || strings.Contains(out, "upstream-name") {
		t.Errorf("output = %q, want the command to run as renamed", out)
	}
}

// Installation targets left empty, holding a file, or holding an apparently runnable executable
// with an extra entry beside it are not installed, and are rebuilt from the verified download.
func TestIncompleteSingleFileInstallationIsRebuilt(t *testing.T) {
	payload := []byte("#!/bin/sh\necho rebuilt\n")
	for _, scenario := range []string{"empty directory", "file in place of directory", "runnable file with a sibling"} {
		t.Run(scenario, func(t *testing.T) {
			bm := singleFileFixture(t, "tool", payload, BinContentTypeBinary, nil)
			install, err := bm.ComputeInstallPath("tool")
			if err != nil {
				t.Fatal(err)
			}
			sibling := filepath.Join(install, "NOTES.txt")
			switch scenario {
			case "empty directory":
				err = os.MkdirAll(install, 0o755)
			case "file in place of directory":
				if err := os.MkdirAll(filepath.Dir(install), 0o755); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(install, []byte("stale"), 0o755)
			default:
				// The app-named executable alone would look runnable; the entry beside it
				// is content nothing verified.
				if err := os.MkdirAll(install, 0o755); err != nil {
					t.Fatal(err)
				}
				stale := singleFileCommandPath(install, "tool", runtime.GOOS)
				if err := os.WriteFile(stale, []byte("#!/bin/sh\necho stale\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(sibling, []byte("planted\n"), 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, installed, err := bm.ResolveCommandInfo("tool"); err != nil || installed {
				t.Fatalf("incomplete target reported installed=%v, err=%v", installed, err)
			}
			command, err := bm.getOrInstallBinaryPath(context.Background(), "tool")
			if err != nil {
				t.Fatalf("getOrInstallBinaryPath() = %v", err)
			}
			if got, err := os.ReadFile(command); err != nil || string(got) != string(payload) {
				t.Fatalf("rebuilt command = %q, %v", got, err)
			}
			if _, err := os.Lstat(sibling); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("entry beside the executable must be gone after the rebuild; Lstat error = %v", err)
			}
			if _, installed, err := bm.ResolveCommandInfo("tool"); err != nil || !installed {
				t.Errorf("rebuilt target reported installed=%v, err=%v", installed, err)
			}
		})
	}
}

func TestFailedReplacementKeepsCachedBinary(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		contentType BinContentType
		wantError   string
	}{
		{name: "download failure", status: http.StatusNotFound, contentType: BinContentTypeBinary, wantError: "failed to download and verify"},
		{name: "extraction failure", status: http.StatusOK, contentType: BinContentTypeTarGz, wantError: "failed to extract binary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const malformed = "not an archive"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(malformed))
			}))
			t.Cleanup(server.Close)
			t.Setenv("DATAMITSU_OFFLINE", "")
			bm := singleFileFixtureForURL(t, "tool", server.URL, []byte(malformed), tc.contentType, nil)
			command, err := bm.getBinaryPath("tool")
			if err != nil {
				t.Fatal(err)
			}
			install := filepath.Dir(command)
			if err := os.MkdirAll(install, 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{command: "cached executable", filepath.Join(install, "NOTES.txt"): "user note"}
			for path, content := range files {
				if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := bm.downloadInternal(t.Context(), "tool"); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("repair error = %v, want %q", err, tc.wantError)
			}
			for path, want := range files {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Errorf("cached %s = %q, %v; want %q", path, got, err, want)
				}
			}
		})
	}
}

// Offline, a cached installation that fails its shape check cannot be rebuilt. It is kept as it
// is, nothing is downloaded, and the error names the app and the failed check instead of a
// generic blocked download, while still reporting offline mode.
func TestOfflineIncompleteSingleFileInstallationIsKept(t *testing.T) {
	payload := []byte("#!/bin/sh\necho cached\n")
	bm, requests := singleFileFixtureRequests(t, "tool", payload, BinContentTypeBinary, nil)
	install, err := bm.ComputeInstallPath("tool")
	if err != nil {
		t.Fatal(err)
	}
	command := singleFileCommandPath(install, "tool", runtime.GOOS)
	sibling := filepath.Join(install, "NOTES.txt")
	if err := os.MkdirAll(install, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(command, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("harmless text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATAMITSU_OFFLINE", "1")
	downloadsBefore := NetworkDownloads()

	assertKept := func(t *testing.T) {
		t.Helper()
		if got, err := os.ReadFile(command); err != nil || string(got) != string(payload) {
			t.Errorf("cached executable changed: %q, %v", got, err)
		}
		if got, err := os.ReadFile(sibling); err != nil || string(got) != "harmless text\n" {
			t.Errorf("entry beside the executable changed: %q, %v", got, err)
		}
		if got := requests.Load(); got != 0 {
			t.Errorf("server received %d requests offline, want 0", got)
		}
		if got := NetworkDownloads(); got != downloadsBefore {
			t.Errorf("downloads started = %d, want %d", got, downloadsBefore)
		}
	}
	wantInMessage := []string{"tool", `unexpected entry "NOTES.txt"`, "offline mode", "store import"}

	// The installer path: the target lock is taken and the target inspected under it.
	err = bm.downloadInternal(context.Background(), "tool")
	if err == nil {
		t.Fatal("downloadInternal() = nil offline with an incomplete installation")
	}
	if !errors.Is(err, httpx.ErrOffline) {
		t.Errorf("errors.Is(%v, httpx.ErrOffline) = false, want true", err)
	}
	for _, want := range wantInMessage {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("installer error %q does not mention %q", err, want)
		}
	}
	assertKept(t)

	// The tool-run path reaches the same decision.
	_, err = bm.getOrInstallBinaryPath(context.Background(), "tool")
	if err == nil {
		t.Fatal("getOrInstallBinaryPath() = nil offline with an incomplete installation")
	}
	for _, want := range wantInMessage {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("run error %q does not mention %q", err, want)
		}
	}
	assertKept(t)

	if _, installed, err := bm.ResolveCommandInfo("tool"); err != nil || installed {
		t.Errorf("incomplete target reported installed=%v, err=%v", installed, err)
	}

	// The offline recovery the error names: with the unexpected entry removed, the cached
	// executable is the whole installation again and runs without the network.
	if err := os.Remove(sibling); err != nil {
		t.Fatal(err)
	}
	got, err := bm.getOrInstallBinaryPath(context.Background(), "tool")
	if err != nil {
		t.Fatalf("getOrInstallBinaryPath() after removing the entry = %v", err)
	}
	if got != command {
		t.Errorf("command = %q, want %q", got, command)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("server received %d requests offline, want 0", n)
	}
	if n := NetworkDownloads(); n != downloadsBefore {
		t.Errorf("downloads started = %d, want %d", n, downloadsBefore)
	}
}

// A file in the layout older cores published never counts as an installation of this one.
func TestLegacySingleFileEntryIsNotInstalled(t *testing.T) {
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	t.Setenv("DATAMITSU_OFFLINE", "1")
	bm := New(binaryAppFixture(t, "tofu"), nil, nil)
	resolved, info, err := bm.getBinaryInfo("tofu")
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(env.GetBinPath(), "tofu", calculateConfigHash(info, *resolved))
	if runtime.GOOS == "windows" {
		legacy += ".exe"
	}
	// The OCI seeder recognizes bundle layers for this entry by the store target it names, which
	// carries no .exe.
	recorded, ok, err := bm.LegacySingleFileStorePath("tofu")
	if err != nil || !ok || recorded != strings.TrimSuffix(legacy, ".exe") {
		t.Fatalf("LegacySingleFileStorePath() = %q, %v, %v; want %q", recorded, ok, err, strings.TrimSuffix(legacy, ".exe"))
	}
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	install, err := bm.getInstallPath("tofu")
	if err != nil {
		t.Fatal(err)
	}
	if install == legacy || strings.HasPrefix(legacy, install+string(filepath.Separator)) {
		t.Fatalf("installation %q coincides with the legacy entry %q", install, legacy)
	}
	if _, installed, err := bm.ResolveCommandInfo("tofu"); err != nil || installed {
		t.Fatalf("legacy entry reported installed=%v, err=%v", installed, err)
	}
	err = bm.WithInstalledBinarySource(context.Background(), "tofu", func(string) error {
		t.Fatal("legacy entry reached the source callback")
		return nil
	})
	if err == nil {
		t.Fatal("WithInstalledBinarySource accepted a legacy entry")
	}
	if _, err := bm.getOrInstallBinaryPath(context.Background(), "tofu"); err == nil {
		t.Fatal("offline install succeeded without a download")
	}
	if got, err := os.ReadFile(legacy); err != nil || string(got) != "legacy" {
		t.Fatalf("legacy entry changed: %q, %v", got, err)
	}
}
