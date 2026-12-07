//go:build unix

package repository

import (
	"os"
	"syscall"
)

// StatOwnerDevice reports the owning uid and the filesystem device of path,
// following a final symlink. It is the one Unix stat both this package and the
// pure-Go Git root walk in internal/facts read identity through.
func StatOwnerDevice(path string) (uid, device uint64, ok bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	st, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0, 0, false
	}
	return widenID(st.Uid), widenID(st.Dev), true
}

func platformVolume(path string) (uint64, bool) {
	_, device, ok := StatOwnerDevice(path)
	return device, ok
}

func platformOwned(path string) bool {
	uid, _, ok := StatOwnerDevice(path)
	euid := os.Geteuid()
	return ok && euid >= 0 && uid == widenID(euid)
}

// widenID widens a platform-dependent identity field to uint64.
//
// st.Dev is int32 on darwin and openbsd but uint64 on linux and freebsd, so a
// plain conversion is load-bearing on one platform and flagged as redundant on
// another. Converting from a type parameter is correct, and lint-clean, on
// every unix. Values are only compared with others produced here, so
// reinterpreting the sign of a negative device number is harmless.
func widenID[T int | int32 | int64 | uint32 | uint64](v T) uint64 {
	return uint64(v)
}
