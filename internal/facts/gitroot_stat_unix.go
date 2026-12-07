//go:build unix

package facts

import "github.com/datamitsu/datamitsu/internal/repository"

// statIdentity reports the owning user and the filesystem device of path.
//
// Both are what git itself looks at during repository discovery: the device to
// stop climbing at a mount boundary, the owner to refuse a repository whose
// working tree belongs to somebody else. The stat is the repository package's,
// which the marker walk shared by repository.Resolve and the source-mode shim
// reads too, so the platform code exists once.
func statIdentity(path string) (dirIdentity, bool) {
	uid, device, ok := repository.StatOwnerDevice(path)
	if !ok {
		return dirIdentity{uid: 0, device: 0}, false
	}
	return dirIdentity{uid: uid, device: device}, true
}
