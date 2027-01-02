//go:build !linux && !darwin && !windows

package watch

import "io/fs"

func externalChangeTime(string, fs.FileInfo) int64 { return 0 }
