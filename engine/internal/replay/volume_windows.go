package replay

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	driveFixed   = 3
	driveRAMDisk = 6
)

// volumeKey tells Windows volumes apart by the root of the path.
func volumeKey(path string, _ uint64) string {
	return strings.ToUpper(filepath.VolumeName(path))
}

// trustedVolume reports whether the volume holding a directory stamps files with this machine's clock and keeps
// change times: a local NTFS or ReFS disk. A network share has its server's clock, and FAT has no change time.
func trustedVolume(directory string) bool {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(directory) + `\`)
	if err != nil {
		return false
	}
	if kind := windows.GetDriveType(root); kind != driveFixed && kind != driveRAMDisk {
		return false
	}
	var name [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumeInformation(root, nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil {
		return false
	}
	fileSystem := windows.UTF16ToString(name[:])
	return fileSystem == "NTFS" || fileSystem == "ReFS"
}
