package main

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// otherSpelling is the folder with its 8.3 short names.
func otherSpelling(t *testing.T, folder string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		t.Fatal(err)
	}
	short := make([]uint16, windows.MAX_LONG_PATH)
	length, err := windows.GetShortPathName(long, &short[0], uint32(len(short)))
	if err != nil {
		t.Fatal(err)
	}
	spelled := windows.UTF16ToString(short[:length])
	if !strings.Contains(spelled, "~") {
		t.Skip("the volume has no 8.3 names")
	}
	return spelled
}
