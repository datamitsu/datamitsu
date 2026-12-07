package repository

// VolumeOf reports the filesystem path lives on: the device number on Unix and
// the volume serial number on Windows. Values are only comparable with others
// from the same platform. False means the platform could not say, which callers
// must treat as a boundary, never as "same filesystem".
func VolumeOf(path string) (uint64, bool) {
	return platformVolume(path)
}

// OwnedByCaller reports whether path belongs to the user running this process:
// the effective uid on Unix, the token user's SID on Windows. Any failure, and
// any platform without ownership data, reports false.
func OwnedByCaller(path string) bool {
	return platformOwned(path)
}
