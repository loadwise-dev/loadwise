package replay

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// trustedFileSystems are the local Linux file systems whose stamps replay relies on: a change time from this
// machine's clock that no program can set, and inode numbers that stay. Network, FUSE and 9p mounts (a Windows drive
// inside WSL, a container's bind mount from another system) are not among them, nor is FAT.
var trustedFileSystems = map[int64]bool{
	0xEF53:     true, // ext2, ext3, ext4
	0x9123683E: true, // btrfs
	0x58465342: true, // xfs
	0x01021994: true, // tmpfs
	0x794C7630: true, // overlayfs
	0x2FC12FC1: true, // zfs
	0xF2F52010: true, // f2fs
	0xCA451A4E: true, // bcachefs
}

// volumeKey tells Unix volumes apart by device.
func volumeKey(_ string, device uint64) string {
	return strconv.FormatUint(device, 16)
}

// trustedVolume reports whether the volume holding a directory is one of trustedFileSystems.
func trustedVolume(directory string) bool {
	var info unix.Statfs_t
	if err := unix.Statfs(directory, &info); err != nil {
		return false
	}
	return trustedFileSystems[int64(info.Type)&0xFFFFFFFF]
}
