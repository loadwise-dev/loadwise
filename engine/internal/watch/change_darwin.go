package watch

import (
	"io/fs"
	"syscall"
)

func externalChangeTime(_ string, info fs.FileInfo) int64 {
	return info.Sys().(*syscall.Stat_t).Ctimespec.Nano()
}
