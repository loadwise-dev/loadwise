package system

import (
	"strings"

	"golang.org/x/sys/windows"
)

// EnteredPath spells out the 8.3 short names of an existing path (`C:\Users\LONGNA~1`, which the temporary folder
// often has): Git and realpath answer with the long names. Links, junctions and the casing of long names are kept.
func EnteredPath(path string) string {
	if !strings.Contains(path, "~") {
		return path
	}
	short, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	long := make([]uint16, windows.MAX_LONG_PATH)
	length, err := windows.GetLongPathName(short, &long[0], uint32(len(long)))
	if err != nil || length >= uint32(len(long)) {
		return path
	}
	return windows.UTF16ToString(long[:length])
}
