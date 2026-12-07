package repository

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gitAcrossFilesystemVar is the variable env.GitDiscoveryAcrossFilesystem reads.
const gitAcrossFilesystemVar = "GIT_DISCOVERY_ACROSS_FILESYSTEM"

// syntheticProbe reads the real temp-directory layout but answers ownership and
// filesystem identity from the test, so neither needs privileges to arrange.
func syntheticProbe(owned func(string) bool, volume func(string) (uint64, bool)) Probe {
	return Probe{Stat: os.Lstat, Lstat: os.Lstat, Volume: volume, Owned: owned}
}

func oneVolume(string) (uint64, bool) { return 1, true }

func ownsEverything(string) bool { return true }

func ownsNothing(string) bool { return false }

func makeDirs(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// within reports whether path is root or lies beneath it.
func within(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

// stubProvider replaces the jj/hg runner with one that reports the workspace it
// was asked about, and records every invocation.
func stubProvider(t *testing.T, backend string) *[]string {
	t.Helper()
	var calls []string
	previous := runProvider
	runProvider = func(_ context.Context, binary string, args ...string) (string, error) {
		calls = append(calls, binary+" "+strings.Join(args, " "))
		if len(args) > 2 && args[2] == "git" {
			return backend, nil
		}
		return args[1], nil
	}
	t.Cleanup(func() { runProvider = previous })
	return &calls
}

func TestNearestStopsBeforeFilesystemTransition(t *testing.T) {
	t.Setenv(gitAcrossFilesystemVar, "")
	outer := t.TempDir()
	mount := filepath.Join(outer, "mnt")
	sub := filepath.Join(mount, "sub")
	makeDirs(t, filepath.Join(outer, ".git"), sub)

	crossing := func(path string) (uint64, bool) {
		if path == mount || strings.HasPrefix(path, mount+string(filepath.Separator)) {
			return 2, true
		}
		return 1, true
	}
	got, err := syntheticProbe(ownsEverything, crossing).Nearest(sub)
	if err != nil || got.Root != "" {
		t.Fatalf("Nearest() across a mount = %+v, %v; want no marker", got, err)
	}

	got, err = syntheticProbe(ownsEverything, oneVolume).Nearest(sub)
	if err != nil || got.Kind != KindGit || got.Root != outer {
		t.Fatalf("Nearest() on one filesystem = %+v, %v; want Git at %s", got, err, outer)
	}
}

func TestNearestGitDiscoveryAcrossFilesystem(t *testing.T) {
	for _, test := range []struct {
		name    string
		setting string
		// markers are directories created relative to the outer directory.
		markers []string
		found   bool
	}{
		{name: "default colocated JJ", setting: "", markers: []string{".git", ".jj"}, found: false},
		{name: "false colocated JJ", setting: "false", markers: []string{".git", ".jj"}, found: false},
		{name: "true colocated JJ", setting: "true", markers: []string{".git", ".jj"}, found: true},
		{name: "true stand-alone Hg", setting: "true", markers: []string{".hg"}, found: false},
		{name: "true Hg below Git", setting: "true", markers: []string{".git", filepath.Join("mid", ".hg")}, found: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(gitAcrossFilesystemVar, test.setting)
			outer := t.TempDir()
			mount := filepath.Join(outer, "mid", "mnt")
			sub := filepath.Join(mount, "sub")
			makeDirs(t, sub)
			for _, marker := range test.markers {
				makeDirs(t, filepath.Join(outer, marker))
			}

			crossing := func(path string) (uint64, bool) {
				if within(path, mount) {
					return 2, true
				}
				return 1, true
			}
			probe := syntheticProbe(ownsEverything, crossing)
			probe.Lstat = func(path string) (fs.FileInfo, error) {
				if !within(path, mount) {
					t.Errorf("inspected %s beyond the filesystem boundary", path)
				}
				return os.Lstat(path)
			}

			got, err := probe.Nearest(sub)
			if err != nil {
				t.Fatalf("Nearest() error = %v", err)
			}
			if !test.found {
				if got.Root != "" {
					t.Fatalf("Nearest() = %+v; want no marker", got)
				}
				return
			}
			want := Marker{Kind: KindGit, Root: outer, Colocated: false}
			if got != want {
				t.Fatalf("Nearest() = %+v; want %+v", got, want)
			}
		})
	}
}

func TestSubmoduleAcrossFilesystemKeepsGitContext(t *testing.T) {
	t.Setenv(gitAcrossFilesystemVar, "1")
	super := physicalTempDir(t)
	sub := filepath.Join(super, "submodule")
	cwd := filepath.Join(sub, "mount")
	makeDirs(t, filepath.Join(super, ".jj"), filepath.Join(super, ".git"), filepath.Join(sub, ".git"), cwd)
	probe := syntheticProbe(ownsEverything, func(path string) (uint64, bool) {
		if path == cwd {
			return 2, true
		}
		return 1, true
	})
	calls := stubProvider(t, super)
	got, err := resolve(context.Background(), cwd, func(context.Context, string) (string, error) { return super, nil }, probe)
	if err != nil || got.Kind != KindGit || got.Root != super || len(*calls) != 0 {
		t.Fatalf("resolve() = %+v, %v; provider calls %v; want Git superproject", got, err, *calls)
	}
}

func TestNearestRefusesUnknownFilesystemIdentity(t *testing.T) {
	outer := t.TempDir()
	sub := filepath.Join(outer, "sub")
	makeDirs(t, filepath.Join(outer, ".git"), sub)

	unknownAbove := func(path string) (uint64, bool) {
		if path == outer {
			return 0, false
		}
		return 1, true
	}
	if got, err := syntheticProbe(ownsEverything, unknownAbove).Nearest(sub); err == nil {
		t.Fatalf("Nearest() = %+v; want an error when the parent's filesystem is unknown", got)
	}
}

func TestNearestDoesNotSkipInaccessibleNearestMarker(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "inner")
	makeDirs(t, filepath.Join(outer, ".git"), inner)

	blocked := filepath.Join(inner, ".jj")
	probe := syntheticProbe(ownsEverything, oneVolume)
	probe.Lstat = func(path string) (fs.FileInfo, error) {
		if path == blocked {
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
		}
		return os.Lstat(path)
	}
	if got, err := probe.Nearest(inner); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Nearest() = %+v, %v; want the inaccessible marker reported", got, err)
	}
}

func TestNearestSelectsMalformedMarkerInsteadOfSkipping(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "inner")
	makeDirs(t, filepath.Join(outer, ".git"), inner)
	if err := os.WriteFile(filepath.Join(inner, ".hg"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	probe := syntheticProbe(ownsEverything, oneVolume)
	got, err := probe.Nearest(inner)
	if err != nil || got.Kind != KindHg || got.Root != inner {
		t.Fatalf("Nearest() = %+v, %v; want the malformed Mercurial marker at %s", got, err, inner)
	}
	if err := probe.CheckWorkspace(got); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("CheckWorkspace() = %v; want a not-a-directory refusal", err)
	}
}

func TestCheckWorkspaceRequiresOwnedWorkspaceAndMarker(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, ".jj")
	makeDirs(t, marker)

	for _, test := range []struct {
		name  string
		owned map[string]bool
		ok    bool
	}{
		{name: "neither", owned: map[string]bool{}, ok: false},
		{name: "workspace only", owned: map[string]bool{root: true}, ok: false},
		{name: "marker only", owned: map[string]bool{marker: true}, ok: false},
		{name: "both", owned: map[string]bool{root: true, marker: true}, ok: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			probe := syntheticProbe(func(path string) bool { return test.owned[path] }, oneVolume)
			err := probe.CheckWorkspace(Marker{Kind: KindJJ, Root: root, Colocated: false})
			if (err == nil) != test.ok {
				t.Fatalf("CheckWorkspace() = %v, want ok=%v", err, test.ok)
			}
		})
	}
}

func TestCheckWorkspaceRejectsSymlinkedMarker(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	makeDirs(t, target)
	if err := os.Symlink(target, filepath.Join(root, ".hg")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	probe := syntheticProbe(ownsEverything, oneVolume)
	got, err := probe.Nearest(root)
	if err != nil || got.Kind != KindHg {
		t.Fatalf("Nearest() = %+v, %v; want the symlinked marker selected, not skipped", got, err)
	}
	if err := probe.CheckWorkspace(got); err == nil {
		t.Fatal("CheckWorkspace() accepted a symlinked .hg marker")
	}
}

func TestCheckWorkspaceLeavesGitOwnershipToGit(t *testing.T) {
	probe := syntheticProbe(ownsNothing, oneVolume)
	if err := probe.CheckWorkspace(Marker{Kind: KindGit, Root: t.TempDir(), Colocated: false}); err != nil {
		t.Fatalf("CheckWorkspace(git) = %v; Git applies its own safe.directory rule", err)
	}
}

func TestResolveRefusesUnownedWorkspaceBeforeProvider(t *testing.T) {
	for _, kind := range []Kind{KindJJ, KindHg} {
		t.Run(string(kind), func(t *testing.T) {
			root := t.TempDir()
			makeDirs(t, filepath.Join(root, markerName(kind)))
			calls := stubProvider(t, filepath.Join(root, "backend"))

			_, err := resolve(context.Background(), root, nil, syntheticProbe(ownsNothing, oneVolume))
			if err == nil || !strings.Contains(err.Error(), "not owned") {
				t.Fatalf("resolve() error = %v; want an ownership refusal", err)
			}
			if len(*calls) != 0 {
				t.Fatalf("provider invoked for an unowned workspace: %v", *calls)
			}
		})
	}
}

func TestResolveRejectsProviderRootMismatch(t *testing.T) {
	for _, kind := range []Kind{KindJJ, KindHg} {
		t.Run(string(kind), func(t *testing.T) {
			root := t.TempDir()
			elsewhere := t.TempDir()
			makeDirs(t, filepath.Join(root, markerName(kind)))
			previous := runProvider
			runProvider = func(context.Context, string, ...string) (string, error) { return elsewhere, nil }
			t.Cleanup(func() { runProvider = previous })

			_, err := resolve(context.Background(), root, nil, syntheticProbe(ownsEverything, oneVolume))
			if err == nil || !strings.Contains(err.Error(), "expected the marker directory") {
				t.Fatalf("resolve() error = %v; want a provider-root mismatch", err)
			}
		})
	}
}

func TestResolveColocatedSubmoduleMatchesSuperproject(t *testing.T) {
	for _, kind := range []Kind{KindJJ, KindHg} {
		t.Run(string(kind), func(t *testing.T) {
			super := t.TempDir()
			sub := filepath.Join(super, "lib")
			makeDirs(t, filepath.Join(super, ".git"), filepath.Join(super, markerName(kind)), sub)
			if err := os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ../.git/modules/lib\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			stubProvider(t, filepath.Join(t.TempDir(), "backend"))
			topmost := func(context.Context, string) (string, error) { return super, nil }
			probe := syntheticProbe(ownsEverything, oneVolume)

			fromSub, err := resolve(context.Background(), sub, topmost, probe)
			if err != nil {
				t.Fatal(err)
			}
			fromSuper, err := resolve(context.Background(), super, topmost, probe)
			if err != nil {
				t.Fatal(err)
			}
			if fromSub != fromSuper {
				t.Fatalf("resolve(submodule) = %+v, want the superproject's context %+v", fromSub, fromSuper)
			}
			if fromSub.Kind != kind || fromSub.GitWorktreeRoot != fromSub.Root || fromSub.GitRoot != fromSub.Root {
				t.Fatalf("resolve(submodule) = %+v, want a colocated %s workspace", fromSub, kind)
			}
		})
	}
}

func TestResolveIndependentNestedGitStaysGit(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "inner")
	makeDirs(t, filepath.Join(outer, ".jj"), filepath.Join(outer, ".git"), filepath.Join(inner, ".git"))
	calls := stubProvider(t, filepath.Join(outer, "backend"))
	self := func(_ context.Context, cwd string) (string, error) { return cwd, nil }

	got, err := resolve(context.Background(), inner, self, syntheticProbe(ownsEverything, oneVolume))
	if err != nil {
		t.Fatal(err)
	}
	if want := physicalPath(inner); got.Kind != KindGit || got.Root != want || got.GitWorktreeRoot != want {
		t.Fatalf("resolve() = %+v, want independent Git at %s", got, want)
	}
	if len(*calls) != 0 {
		t.Fatalf("provider invoked for an independent Git repository: %v", *calls)
	}
}
