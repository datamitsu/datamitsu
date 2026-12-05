package binmanager

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/datamitsu/datamitsu/internal/digest"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/target"
)

// calculateConfigHash calculates XXH3-128 hash of binary configuration using the resolved target.
// The resolved target (not the host target) determines the cache path, ensuring that
// glibc and musl binaries get separate cache entries. The pin folds by its hex
// value alone, so a pin's spelling (bare or canonical) never moves the store.
func calculateConfigHash(info BinaryOsArchInfo, resolved target.ResolvedTarget) string {
	binaryPath := ""
	if info.BinaryPath != nil {
		binaryPath = *info.BinaryPath
	}
	extractDir := ""
	if info.ExtractDir {
		extractDir = "extractDir"
	}
	pin := info.Hash
	if d, err := digest.ParseSHA256Loose(info.Hash); err == nil {
		pin = d.Hex()
	}
	return digest.XXH3Multi(
		[]byte(info.URL),
		[]byte(pin),
		[]byte(info.ContentType),
		[]byte(binaryPath),
		[]byte(extractDir),
		[]byte(resolved.Target.OS),
		[]byte(resolved.Target.Arch),
		[]byte(string(resolved.Target.Libc)),
	).Hex()
}

// singleFileLayoutVersion versions the store identity of a single-file binary installation.
// Version 1 is the directory {store}/.bin/<app>/<key>/ holding the executable under the app's
// own name. Folding it into the key moves every single-file app off the path older cores
// published a bare <configHash>[.exe] file at, so neither such a file nor an OCI layer built for
// it can be read as this layout, and older cores keep finding their own entries untouched.
const singleFileLayoutVersion = "datamitsu.bin.single-file-command.v1"

// calculateBinaryLayoutKey is the store identity of a binary installation: 32 lowercase hex
// characters. An extractDir tree keeps calculateConfigHash unchanged; a single-file
// installation folds singleFileLayoutVersion over it.
func calculateBinaryLayoutKey(info BinaryOsArchInfo, resolved target.ResolvedTarget) string {
	configHash := calculateConfigHash(info, resolved)
	if info.ExtractDir {
		return configHash
	}
	return digest.XXH3Multi([]byte(singleFileLayoutVersion), []byte(configHash)).Hex()
}

// LegacySingleFileStorePath is the store target where cores before singleFileLayoutVersion kept
// a single-file binary app: the bare file {store}/.bin/<app>/<configHash>, computed from the same
// resolved target and configuration as the current key. Those cores appended .exe to the file on
// Windows; the returned path omits it, matching how an OCI subtree annotation names the target.
//
// Nothing ever reads it as an installation. It exists so the OCI seeder can recognize a bundle
// layer or a seed marker built for that layout and refuse it with a rebuild instruction instead of
// publishing it. ok is false for an extractDir app, whose store identity did not change.
func (bm *BinManager) LegacySingleFileStorePath(name string) (string, bool, error) {
	resolved, info, err := bm.getBinaryInfo(name)
	if err != nil {
		return "", false, err
	}
	if info.ExtractDir {
		return "", false, nil
	}
	return binaryStorePath(name, calculateConfigHash(info, *resolved)), true, nil
}

// BinaryCommandFileName is the file name a single-file binary app's executable carries inside its
// installation: the app's own name, so the process it starts reports that name, with .exe on
// Windows, which starts a program only by its extension (exec.LookPath rejects a path without one).
func BinaryCommandFileName(app, goos string) string {
	if goos == "windows" && !strings.EqualFold(filepath.Ext(app), ".exe") {
		return app + ".exe"
	}
	return app
}

// singleFileCommandPath is the executable inside a single-file installation.
func singleFileCommandPath(installPath, app, goos string) string {
	return filepath.Join(installPath, BinaryCommandFileName(app, goos))
}

// installedCommandPath is what runs from an installation: the app-named executable of a
// single-file installation, or for an extractDir entry its binaryPath inside the tree.
func installedCommandPath(app, installPath string, info BinaryOsArchInfo, goos string) (string, error) {
	if info.ExtractDir {
		return binaryCommandPath(installPath, info)
	}
	return singleFileCommandPath(installPath, app, goos), nil
}

// SingleFileInstallationShape checks that dir has exactly the shape of a single-file
// installation: a real directory (not a symlink) whose only entry is the regular file named
// command. Anything else beside the executable (another file, a directory, even an empty one,
// a symlink or a second name for the same file) is content no published SHA-256 covers, so the
// shape is wrong whatever the executable's own hash. It returns the command's file information.
//
// The directory scan is bounded: at most two entries are read, which is enough to tell a lone
// command from anything more.
//
// The executable bit is not part of the shape: a staged OCI payload gets it only after its
// content is verified. CheckSingleFileInstallation is the readiness of an installed target.
func SingleFileInstallationShape(dir, command string) (fs.FileInfo, error) {
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil, fmt.Errorf("binary installation %s is not present: %w", dir, err)
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(dir)
	root, err := parent.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("binary installation %s is not present: %w", dir, err)
	}
	if !root.IsDir() {
		return nil, fmt.Errorf("binary installation %s is not a directory; remove it and retry", dir)
	}
	f, err := parent.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open binary installation %s: %w", dir, err)
	}
	entries, err := f.ReadDir(2)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("list binary installation %s: %w", dir, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("binary installation %s does not contain %s", dir, command)
	}
	for _, entry := range entries {
		if entry.Name() != command {
			return nil, fmt.Errorf("binary installation %s holds unexpected entry %q beside %s", dir, entry.Name(), command)
		}
	}
	entry := entries[0]
	if !entry.Type().IsRegular() {
		return nil, fmt.Errorf("binary installation %s does not hold a regular executable named %s", dir, command)
	}
	info, err := entry.Info()
	if err != nil {
		return nil, fmt.Errorf("binary installation %s does not contain %s: %w", dir, command, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("binary installation %s does not hold a regular executable named %s", dir, command)
	}
	return info, nil
}

// CheckSingleFileInstallation is the one readiness rule of an installed single-file binary
// target, shared by the tool runner and the OCI seeder: the exact SingleFileInstallationShape,
// with the command executable on Unix. An emptied directory, a file in place of the directory,
// a link out of the store or an extra entry beside the executable is not an installation, and
// the caller rebuilds or rejects it under the target lock.
func CheckSingleFileInstallation(dir, command string) error {
	info, err := SingleFileInstallationShape(dir, command)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("binary installation %s does not hold a regular executable named %s", dir, command)
	}
	return nil
}

// checkInstalledBinary confirms that an installation holds what runs from it. A single-file
// installation must pass CheckSingleFileInstallation. An extractDir installation must hold its
// binaryPath (checkInstalledCommand).
func checkInstalledBinary(app, installPath string, info BinaryOsArchInfo) error {
	if info.ExtractDir {
		return checkInstalledCommand(installPath, info)
	}
	return CheckSingleFileInstallation(installPath, BinaryCommandFileName(app, runtime.GOOS))
}

// offlineInstallationNotReady reports an installation that is present but fails its readiness
// check (notReady) while offline mode refuses the download that would replace it (offline, an
// httpx.ErrOffline error). The installation is left exactly as it is; the error names the app,
// the failed check and the ways to recover without the network, and still matches ErrOffline.
func offlineInstallationNotReady(app, installPath string, notReady, offline error) error {
	return fmt.Errorf("binary %s is in the store but its installation is not ready to run: %w; "+
		"offline mode cannot reinstall it, so %s was left untouched. "+
		"To recover offline: if the check names an unexpected entry, remove that entry so only the executable remains; "+
		"otherwise import a verified bundle that covers %s with `%s store import`, which replaces the installation; "+
		"or run the command once online: %w",
		app, notReady, installPath, app, ldflags.PackageName, offline)
}

func stageSingleFileInstall(src, tmpDir, command string) (string, error) {
	staging, err := os.MkdirTemp(tmpDir, "install-*")
	if err != nil {
		return "", fmt.Errorf("create installation staging directory: %w", err)
	}
	// MkdirTemp makes the directory private; an installation is readable like every store entry.
	if err := os.Chmod(staging, 0o755); err != nil {
		_ = os.RemoveAll(staging)
		return "", fmt.Errorf("set installation directory permissions: %w", err)
	}
	if err := moveFile(src, filepath.Join(staging, command)); err != nil {
		_ = os.RemoveAll(staging)
		return "", err
	}
	return staging, nil
}

// verifyFileHash verifies a downloaded file's integrity against its SHA-256
// pin. Used exclusively for external verification of content downloaded from
// the internet; the security policy admits no other algorithm.
func verifyFileHash(filePath string, expectedHash string) error {
	d, err := digest.ParseSHA256Loose(expectedHash)
	if err != nil {
		return fmt.Errorf("invalid pinned hash: %w", err)
	}
	return d.VerifyFile(filePath)
}

// HashFilesAndArchives computes an XXH3-128 hash over files and archives content.
// Returns empty string when both maps are empty.
func HashFilesAndArchives(files map[string]string, archives map[string]*ArchiveSpec) string {
	if len(files) == 0 && len(archives) == 0 {
		return ""
	}

	// Build a single byte slice with all content for hashing.
	var buf []byte

	if len(files) > 0 {
		keys := make([]string, 0, len(files))
		for k := range files {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			buf = append(buf, "file:"...)
			buf = append(buf, k...)
			buf = append(buf, 0)
			buf = append(buf, files[k]...)
			buf = append(buf, 0)
		}
	}

	if len(archives) > 0 {
		archKeys := make([]string, 0, len(archives))
		for k := range archives {
			archKeys = append(archKeys, k)
		}
		sort.Strings(archKeys)
		for _, k := range archKeys {
			spec := archives[k]
			if spec == nil {
				continue
			}
			buf = append(buf, "archive:"...)
			buf = append(buf, k...)
			buf = append(buf, 0)
			if spec.IsInline() {
				buf = append(buf, spec.Inline...)
			} else {
				// The pin folds by its hex value, so a pin's spelling (bare or
				// canonical) never moves the bundle or app identity.
				pin := spec.Hash
				if d, err := digest.ParseSHA256Loose(spec.Hash); err == nil {
					pin = d.Hex()
				}
				buf = append(buf, spec.URL...)
				buf = append(buf, 0)
				buf = append(buf, pin...)
				buf = append(buf, 0)
				buf = append(buf, spec.Format...)
			}
			buf = append(buf, 0)
		}
	}

	return digest.XXH3Of(buf).Hex()
}

func calculateBundleHash(name, version string, files map[string]string, archives map[string]*ArchiveSpec) string {
	return digest.XXH3Multi(
		[]byte(name),
		[]byte(version),
		[]byte(HashFilesAndArchives(files, archives)),
	).Hex()
}

// ComputeBundlePath returns the install directory path for a bundle without checking existence.
func (bm *BinManager) ComputeBundlePath(name string) (string, error) {
	bundle, ok := bm.mapOfBundles[name]
	if !ok {
		return "", fmt.Errorf("bundle %q not found", name)
	}

	hash := calculateBundleHash(name, bundle.Version, bundle.Files, bundle.Archives)
	return filepath.Join(env.GetStorePath(), ".bundles", name, hash), nil
}

// GetBundleRoot returns the install directory for a bundle, verifying it exists.
func (bm *BinManager) GetBundleRoot(name string) (string, error) {
	bundlePath, err := bm.ComputeBundlePath(name)
	if err != nil {
		return "", err
	}

	if !bundleReady(bundlePath, bm.mapOfBundles[name]) {
		return "", fmt.Errorf("bundle %q is not installed (path %s does not exist or is incomplete)", name, bundlePath)
	}

	return bundlePath, nil
}
