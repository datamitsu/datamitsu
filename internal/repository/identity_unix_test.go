//go:build unix

package repository

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSystemIdentityOfOwnTempDir(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}

	if !OwnedByCaller(dir) {
		t.Fatalf("OwnedByCaller(%s) = false for a directory this process created", dir)
	}
	parent, okParent := VolumeOf(dir)
	nested, okChild := VolumeOf(child)
	if !okParent || !okChild || parent != nested {
		t.Fatalf("VolumeOf() = %d/%v and %d/%v; want one filesystem", parent, okParent, nested, okChild)
	}

	missing := filepath.Join(dir, "missing")
	if _, ok := VolumeOf(missing); ok {
		t.Fatal("VolumeOf() answered for a missing path")
	}
	if OwnedByCaller(missing) {
		t.Fatal("OwnedByCaller() trusted a missing path")
	}
}
