package repository

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/datamitsu/datamitsu/internal/env"
)

// Marker is the repository marker selected for a directory: the kind of the
// nearest working copy and the directory holding its marker.
type Marker struct {
	Kind Kind
	Root string
	// Colocated reports that Root also holds a .git entry. It is meaningful
	// only for a Jujutsu or Mercurial marker.
	Colocated bool
}

// Probe is the filesystem view marker discovery reads through. Resolve uses
// SystemProbe; the source-mode shim assembles one from its Dispatcher seams, so
// both apply the same walk and the same Jujutsu/Mercurial boundary without the
// shim ever running a VCS.
type Probe struct {
	// Stat reports whether a .git entry exists. Only its error is consulted —
	// Git judges the entry itself — so a synthetic filesystem may return a nil
	// FileInfo. Nil means os.Lstat.
	Stat func(string) (fs.FileInfo, error)
	// Lstat inspects .jj and .hg markers without following a final symlink.
	// Nil means os.Lstat.
	Lstat func(string) (fs.FileInfo, error)
	// Volume reports the filesystem a directory lives on. Nil disables the
	// filesystem-boundary stop; only a caller presenting a synthetic filesystem
	// leaves it nil. A Volume that cannot answer is an error, never a pass.
	Volume func(string) (uint64, bool)
	// Owned reports whether the current user owns a path. Nil owns nothing.
	Owned func(string) bool
}

// SystemProbe returns the Probe backed by the real filesystem.
func SystemProbe() Probe {
	return Probe{Stat: os.Lstat, Lstat: os.Lstat, Volume: VolumeOf, Owned: OwnedByCaller}
}

// markerKinds is the precedence among markers in one directory.
var markerKinds = [...]Kind{KindJJ, KindHg, KindGit}

// markerName is the marker entry of kind: ".jj", ".hg" or ".git".
func markerName(kind Kind) string {
	return "." + string(kind)
}

// Nearest returns the marker of the nearest directory at or above start that
// holds one, or a zero Marker when there is none.
//
// The nearest directory wins outright, and within one directory a Jujutsu
// marker wins over a Mercurial one, which wins over Git. A marker that exists
// but cannot be inspected is an error rather than a reason to keep climbing:
// climbing past it would answer with an ancestor's workspace. A marker that is
// present but malformed is still selected, so CheckWorkspace rejects it instead
// of the walk silently reaching a farther one. The walk stops before it would
// step into a parent on another filesystem, the boundary Git's own discovery
// stops at.
//
// When env.GitDiscoveryAcrossFilesystem reports true, the walk continues past
// that first boundary but only looks for a .git entry there, mirroring Git's
// own opt-in. Beyond the boundary only a Git marker is ever returned: Jujutsu
// and Mercurial markers are neither inspected nor reported as colocated, and
// the caller resolves Git from the original directory.
func (p Probe) Nearest(start string) (Marker, error) {
	dir := filepath.Clean(start)
	volume, err := p.volumeOf(dir)
	if err != nil {
		return Marker{}, err
	}
	for {
		marker, err := p.MarkerAt(dir)
		if err != nil || marker.Root != "" {
			return marker, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return Marker{Kind: "", Root: "", Colocated: false}, nil
		}
		parentVolume, err := p.volumeOf(parent)
		if err != nil {
			return Marker{}, err
		}
		if parentVolume != volume {
			if !env.GitDiscoveryAcrossFilesystem() {
				return Marker{Kind: "", Root: "", Colocated: false}, nil
			}
			return p.nearestGitFrom(parent)
		}
		dir = parent
	}
}

// MarkerAt classifies exactly dir, looking nowhere above it. A zero Marker
// means dir holds no marker.
func (p Probe) MarkerAt(dir string) (Marker, error) {
	selected := Marker{Kind: "", Root: "", Colocated: false}
	for _, kind := range markerKinds {
		path := filepath.Join(dir, markerName(kind))
		_, err := p.inspector(kind)(path)
		switch {
		case err == nil:
			if selected.Root == "" {
				selected = Marker{Kind: kind, Root: dir, Colocated: false}
			} else if kind == KindGit {
				selected.Colocated = true
			}
		case errors.Is(err, fs.ErrNotExist):
			// No marker of this kind here.
		default:
			return Marker{}, fmt.Errorf("inspect repository marker %s: %w", path, err)
		}
	}
	return selected, nil
}

// CheckWorkspace decides whether a Jujutsu or Mercurial workspace may be handed
// to its VCS, or have its farm loaded. Both programs read configuration from
// inside the marker, so the marker must be a real directory — not a symlink to
// somebody else's — and the workspace and marker must both belong to the
// current user. Anything the platform cannot answer counts as not owned.
//
// Git is not checked here: git applies its own ownership rule, which
// safe.directory can relax, and a second, stricter rule would override it.
func (p Probe) CheckWorkspace(m Marker) error {
	switch m.Kind {
	case KindGit:
		return nil
	case KindJJ, KindHg:
	default:
		return fmt.Errorf("unknown repository kind %q", m.Kind)
	}
	path := filepath.Join(m.Root, markerName(m.Kind))
	info, err := p.inspector(m.Kind)(path)
	if err != nil {
		return fmt.Errorf("inspect repository marker %s: %w", path, err)
	}
	if info == nil || info.Mode().Type() != fs.ModeDir {
		return fmt.Errorf("repository marker %s is not a directory", path)
	}
	if p.Owned == nil || !p.Owned(m.Root) || !p.Owned(path) {
		return fmt.Errorf("repository marker %s or its workspace is not owned by the current user; refusing to use it", path)
	}
	return nil
}

// SuperprojectMarker classifies a proven Git superproject without promoting a
// JJ or Hg marker across a mount between the original directory and the root.
func (p Probe) SuperprojectMarker(start, root string) (Marker, error) {
	if p.Volume != nil && containsStrictly(root, start) {
		volume, err := p.volumeOf(start)
		if err != nil {
			return Marker{}, err
		}
		for dir := start; !samePath(dir, root); {
			dir = filepath.Dir(dir)
			parent, err := p.volumeOf(dir)
			if err != nil {
				return Marker{}, err
			}
			if parent != volume {
				return Marker{Kind: KindGit, Root: root, Colocated: false}, nil
			}
		}
	}
	return p.MarkerAt(root)
}

// nearestGitFrom returns a Git marker for the nearest directory at or above
// dir holding a .git entry, inspecting nothing else. It serves the opt-in walk
// beyond the first filesystem boundary.
func (p Probe) nearestGitFrom(dir string) (Marker, error) {
	for {
		path := filepath.Join(dir, markerName(KindGit))
		_, err := p.inspector(KindGit)(path)
		switch {
		case err == nil:
			return Marker{Kind: KindGit, Root: dir, Colocated: false}, nil
		case errors.Is(err, fs.ErrNotExist):
			// No Git marker here; keep climbing.
		default:
			return Marker{}, fmt.Errorf("inspect repository marker %s: %w", path, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return Marker{Kind: "", Root: "", Colocated: false}, nil
		}
		dir = parent
	}
}

func (p Probe) inspector(kind Kind) func(string) (fs.FileInfo, error) {
	if kind == KindGit && p.Stat != nil {
		return p.Stat
	}
	if kind != KindGit && p.Lstat != nil {
		return p.Lstat
	}
	return os.Lstat
}

func (p Probe) volumeOf(dir string) (uint64, error) {
	if p.Volume == nil {
		return 0, nil
	}
	volume, ok := p.Volume(dir)
	if !ok {
		return 0, fmt.Errorf("inspect filesystem of %s: identity unavailable", dir)
	}
	return volume, nil
}
