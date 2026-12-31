//go:build !windows

package observed

import (
	"os"
	"syscall"
)

// OpenNoFollow is OpenNonBlocking that also refuses a link in place of the file.
func OpenNoFollow(name string) (*os.File, error) {
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	answered(name, Entry|Content, err)
	return file, err
}
