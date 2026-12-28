package replay

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// volumeKey tells Unix volumes apart by device.
func volumeKey(_ string, device uint64) string {
	return strconv.FormatUint(device, 16)
}

// trustedVolume reports whether the volume holding a directory is a local APFS or HFS+ disk, whose change times
// come from this machine's clock. Network and FUSE mounts are not.
func trustedVolume(directory string) bool {
	var info unix.Statfs_t
	if err := unix.Statfs(directory, &info); err != nil {
		return false
	}
	name := unix.ByteSliceToString(info.Fstypename[:])
	return name == "apfs" || name == "hfs"
}
