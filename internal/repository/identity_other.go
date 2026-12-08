//go:build !unix && !windows

package repository

// platformVolume reports nothing on platforms with no filesystem identity data;
// callers treat that as a boundary.
func platformVolume(string) (uint64, bool) {
	return 0, false
}

// platformOwned owns nothing on platforms with no ownership data, so no
// Jujutsu or Mercurial workspace is trusted there.
func platformOwned(string) bool {
	return false
}
