//go:build windows

package repository

import "golang.org/x/sys/windows"

// platformVolume reports the volume serial number of the volume holding path.
// The handle follows a mount point to the volume behind it, which is the
// filesystem the directory's contents live on.
func platformVolume(path string) (uint64, bool) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	// FILE_FLAG_BACKUP_SEMANTICS is what lets CreateFile open a directory. No
	// access right is requested: the handle is used only for metadata.
	handle, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, false
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return 0, false
	}
	return uint64(info.VolumeSerialNumber), true
}

// platformOwned reports whether the owner SID in path's security descriptor is
// the SID of the user this process's token belongs to. A group owner — the
// Administrators group an elevated shell assigns — is not the user, and any
// failure to read either SID is "not owned".
func platformOwned(path string) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.IsValid() {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return false
	}
	return owner.Equals(user.User.Sid)
}
