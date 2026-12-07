package shim

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/sourcefarm"
)

// TestClassifyGitDir pins which shapes are decided from the path alone. Only
// gitLinkAmbiguous costs a git subprocess, and only gitLinkSubmodule reaches the
// registration proof that may let the manifest search climb.
func TestClassifyGitDir(t *testing.T) {
	tests := []struct {
		name     string
		gitdir   string
		root     string
		wantKind gitLink
	}{
		{
			name:     "submodule of an ancestor",
			gitdir:   "/w/outer/.git/modules/vendor/lib",
			root:     "/w/outer/vendor/lib",
			wantKind: gitLinkSubmodule,
		},
		{
			name:     "nested submodule climbs one level",
			gitdir:   "/w/outer/.git/modules/mid/modules/inner",
			root:     "/w/outer/mid/inner",
			wantKind: gitLinkSubmodule,
		},
		{
			// The modules directory of a repository that does not contain this
			// working tree is a link git would not follow.
			name:     "modules of a repository that is not an ancestor",
			gitdir:   "/w/elsewhere/.git/modules/lib",
			root:     "/w/outer/vendor/lib",
			wantKind: gitLinkStandalone,
		},
		{
			name:     "linked worktree has no superproject",
			gitdir:   "/w/main/.git/worktrees/wt",
			root:     "/w/outer/wt",
			wantKind: gitLinkStandalone,
		},
		{
			// A linked worktree of a submodule: which link to follow is not
			// decidable from the path, so git decides it.
			name:     "both markers is left to git",
			gitdir:   "/w/outer/.git/modules/lib/worktrees/wt",
			root:     "/w/outer/lib-wt",
			wantKind: gitLinkAmbiguous,
		},
		{
			name:     "no .git component",
			gitdir:   "/w/outer/repos/lib",
			root:     "/w/outer/vendor/lib",
			wantKind: gitLinkAmbiguous,
		},
		{
			name:     "unknown directory under .git",
			gitdir:   "/w/outer/.git/refs",
			root:     "/w/outer/vendor/lib",
			wantKind: gitLinkAmbiguous,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if kind := classifyGitDir(tt.gitdir, tt.root); kind != tt.wantKind {
				t.Errorf("classifyGitDir(%q, %q) = %v, want %v", tt.gitdir, tt.root, kind, tt.wantKind)
			}
		})
	}
}

// TestParseGitFile pins that only the single `gitdir:` line git writes is
// parsed. Anything else is a shape to hand to git, not to guess at.
func TestParseGitFile(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
		wantOK  bool
	}{
		{name: "the line git writes", content: "gitdir: ../.git/modules/lib\n", want: "../.git/modules/lib", wantOK: true},
		{name: "no trailing newline", content: "gitdir: /w/outer/.git/modules/lib", want: "/w/outer/.git/modules/lib", wantOK: true},
		{want: "", wantOK: false, name: "extra content", content: "gitdir: /a\nsomething else\n"},
		{want: "", wantOK: false, name: "empty target", content: "gitdir:   \n"},
		{want: "", wantOK: false, name: "not a gitdir line", content: "worktree: /a\n"},
		{want: "", wantOK: false, name: "empty file", content: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseGitFile(tt.content)

			if ok != tt.wantOK || got != tt.want {
				t.Errorf("parseGitFile(%q) = (%q, %v), want (%q, %v)", tt.content, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// boundaryInfo is the FileInfo the synthetic filesystem below reports.
type boundaryInfo struct {
	name string
	mode fs.FileMode
}

func (i boundaryInfo) Name() string       { return i.name }
func (i boundaryInfo) Size() int64        { return 0 }
func (i boundaryInfo) Mode() fs.FileMode  { return i.mode }
func (i boundaryInfo) ModTime() time.Time { return time.Time{} }
func (i boundaryInfo) IsDir() bool        { return i.mode.IsDir() }
func (i boundaryInfo) Sys() any           { return nil }

// boundaryFS is a synthetic filesystem with synthetic ownership and filesystem
// identities, so the JJ/Hg boundary is testable without privileges.
type boundaryFS struct {
	entries map[string]fs.FileMode
	owned   map[string]bool
	volumes map[string]uint64
	loaded  []string
}

func (f *boundaryFS) stat(path string) (fs.FileInfo, error) {
	mode, ok := f.entries[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return boundaryInfo{name: filepath.Base(path), mode: mode}, nil
}

func (f *boundaryFS) dispatcher(cwd string, supers map[string]string, manifests map[string]sourcefarm.Manifest) *Dispatcher {
	d := New()
	d.Getwd = func() (string, error) { return cwd, nil }
	d.EvalSymlinks = nil
	d.Stat = f.stat
	d.Lstat = f.stat
	d.Volume = func(path string) (uint64, bool) {
		if volume, ok := f.volumes[path]; ok {
			return volume, true
		}
		return 1, true
	}
	d.OwnedByCaller = func(path string) bool { return f.owned[path] }
	d.Superproject = func(root string) (string, bool) {
		super, ok := supers[root]
		return super, ok
	}
	d.ManifestPath = func(root string) (string, error) { return filepath.Join(root, "manifest.json"), nil }
	d.Load = func(path string) (sourcefarm.Manifest, error) {
		f.loaded = append(f.loaded, path)
		if manifest, ok := manifests[path]; ok {
			return manifest, nil
		}
		return boundaryManifest("", ""), fs.ErrNotExist
	}
	d.Validate = func(sourcefarm.Manifest) bool { return true }
	return d
}

func boundaryManifest(root, kind string) sourcefarm.Manifest {
	return sourcefarm.Manifest{FormatVersion: 0, Origin: sourcefarm.OriginGitRoot, Root: root, RepositoryKind: kind, ConfigPaths: nil, FarmDir: "", DatamitsuVersion: "", OS: "", Arch: "", ShimTarget: "", StalenessKey: "", Watch: nil, ConfigArgs: nil, Entries: nil, Excluded: nil, Shadowed: nil}
}

func boundaryPath(elems ...string) string {
	return filepath.Join(append([]string{string(filepath.Separator)}, elems...)...)
}

// TestLoadManifestClassifiesColocatedSuperproject pins that a plain submodule
// of a colocated Jujutsu or Mercurial superproject is served the superproject's
// farm and validated against the kind found there, not the kind it started in.
func TestLoadManifestClassifiesColocatedSuperproject(t *testing.T) {
	for _, kind := range []string{"jj", "hg"} {
		t.Run(kind, func(t *testing.T) {
			super := boundaryPath("w", "outer")
			sub := filepath.Join(super, "lib")
			marker := filepath.Join(super, "."+kind)
			f := &boundaryFS{
				entries: map[string]fs.FileMode{
					filepath.Join(sub, ".git"):   0,
					filepath.Join(super, ".git"): fs.ModeDir,
					marker:                       fs.ModeDir,
				},
				owned:   map[string]bool{super: true, marker: true},
				volumes: nil,
				loaded:  nil,
			}
			d := f.dispatcher(sub, map[string]string{sub: super}, map[string]sourcefarm.Manifest{
				filepath.Join(super, "manifest.json"): boundaryManifest(super, kind),
			})

			nearest, nearestKind, ok := d.nearestRoot()
			if !ok || nearest != sub || nearestKind != "git" {
				t.Fatalf("nearestRoot() = %q, %q, %v; want the Git submodule %s", nearest, nearestKind, ok, sub)
			}
			_, manifest, root, err := d.loadManifest(nearest, nearestKind)
			if err != nil {
				t.Fatal(err)
			}
			if root != super || d.repoKind != kind {
				t.Fatalf("loadManifest() root %q kind %q; want %q kind %q", root, d.repoKind, super, kind)
			}
			if !d.validateManifest(manifest) {
				t.Fatalf("the %s superproject's farm was judged stale from its submodule", kind)
			}
		})
	}
}

func TestLoadManifestRefusesUnownedColocatedSuperproject(t *testing.T) {
	super := boundaryPath("w", "outer")
	sub := filepath.Join(super, "lib")
	f := &boundaryFS{
		entries: map[string]fs.FileMode{
			filepath.Join(sub, ".git"):   0,
			filepath.Join(super, ".git"): fs.ModeDir,
			filepath.Join(super, ".jj"):  fs.ModeDir,
		},
		owned:   map[string]bool{super: true},
		volumes: nil,
		loaded:  nil,
	}
	d := f.dispatcher(sub, map[string]string{sub: super}, map[string]sourcefarm.Manifest{
		filepath.Join(super, "manifest.json"): boundaryManifest(super, "jj"),
	})

	_, _, _, err := d.loadManifest(sub, "git")
	if err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("loadManifest() error = %v; want an ownership refusal at the climbed root", err)
	}
	if slices.Contains(f.loaded, filepath.Join(super, "manifest.json")) {
		t.Fatal("the farm of an unowned Jujutsu superproject was read")
	}
}

func TestLoadManifestRefusesNearestMarkerThatIsNotARealDirectory(t *testing.T) {
	root := boundaryPath("w", "ws")
	marker := filepath.Join(root, ".jj")
	f := &boundaryFS{
		entries: map[string]fs.FileMode{marker: fs.ModeSymlink},
		owned:   map[string]bool{root: true, marker: true},
		volumes: nil,
		loaded:  nil,
	}
	d := f.dispatcher(root, nil, map[string]sourcefarm.Manifest{
		filepath.Join(root, "manifest.json"): boundaryManifest(root, "jj"),
	})

	nearest, kind, ok := d.nearestRoot()
	if !ok || nearest != root || kind != "jj" {
		t.Fatalf("nearestRoot() = %q, %q, %v; want the symlinked marker selected, not skipped", nearest, kind, ok)
	}
	if _, _, _, err := d.loadManifest(nearest, kind); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("loadManifest() error = %v; want a not-a-directory refusal", err)
	}
	if len(f.loaded) != 0 {
		t.Fatalf("farm read for a symlinked marker: %v", f.loaded)
	}
}

func TestLoadManifestRefusesUnownedNearestWorkspace(t *testing.T) {
	root := boundaryPath("w", "ws")
	marker := filepath.Join(root, ".hg")
	f := &boundaryFS{
		entries: map[string]fs.FileMode{marker: fs.ModeDir},
		owned:   map[string]bool{marker: true},
		volumes: nil,
		loaded:  nil,
	}
	d := f.dispatcher(root, nil, map[string]sourcefarm.Manifest{
		filepath.Join(root, "manifest.json"): boundaryManifest(root, "hg"),
	})

	if _, _, _, err := d.loadManifest(root, "hg"); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("loadManifest() error = %v; want an ownership refusal", err)
	}
	if len(f.loaded) != 0 {
		t.Fatalf("farm read for an unowned workspace: %v", f.loaded)
	}
}

func TestNearestRootStopsAtFilesystemBoundary(t *testing.T) {
	outer := boundaryPath("w")
	mount := filepath.Join(outer, "mnt")
	cwd := filepath.Join(mount, "sub")
	f := &boundaryFS{
		entries: map[string]fs.FileMode{filepath.Join(outer, ".git"): fs.ModeDir},
		owned:   nil,
		volumes: map[string]uint64{mount: 2, cwd: 2},
		loaded:  nil,
	}
	if root, kind, ok := f.dispatcher(cwd, nil, nil).nearestRoot(); ok {
		t.Fatalf("nearestRoot() = %q, %q across a mount; want no repository", root, kind)
	}

	f.volumes = nil
	if root, kind, ok := f.dispatcher(cwd, nil, nil).nearestRoot(); !ok || root != outer || kind != "git" {
		t.Fatalf("nearestRoot() = %q, %q, %v on one filesystem; want Git at %s", root, kind, ok, outer)
	}
}

func TestLoadManifestKeepsIndependentNestedGit(t *testing.T) {
	outer := boundaryPath("w", "outer")
	inner := filepath.Join(outer, "inner")
	f := &boundaryFS{
		entries: map[string]fs.FileMode{
			filepath.Join(outer, ".jj"):  fs.ModeDir,
			filepath.Join(outer, ".git"): fs.ModeDir,
			filepath.Join(inner, ".git"): fs.ModeDir,
		},
		owned:   map[string]bool{outer: true, filepath.Join(outer, ".jj"): true},
		volumes: nil,
		loaded:  nil,
	}
	d := f.dispatcher(inner, nil, map[string]sourcefarm.Manifest{
		filepath.Join(outer, "manifest.json"): boundaryManifest(outer, "jj"),
	})

	nearest, kind, ok := d.nearestRoot()
	if !ok || nearest != inner || kind != "git" {
		t.Fatalf("nearestRoot() = %q, %q, %v; want the nested Git root %s", nearest, kind, ok, inner)
	}
	if _, _, _, err := d.loadManifest(nearest, kind); err == nil {
		t.Fatal("loadManifest() served the outer workspace's farm to an independent repository")
	}
	if want := []string{filepath.Join(inner, "manifest.json")}; !slices.Equal(f.loaded, want) || d.repoKind != "git" {
		t.Fatalf("loaded %v as %q; want only %v as git", f.loaded, d.repoKind, want)
	}
}
