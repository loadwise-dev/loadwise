package files

import (
	"io"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// IsAppleDouble reports whether the file is a macOS metadata companion. The content is read only for a name that
// could be one.
func IsAppleDouble(path string) bool {
	if !system.HasAppleDoubleName(path) {
		return false
	}
	handle, err := observed.Open(path)
	if err != nil {
		return false
	}
	defer handle.Close()
	header := make([]byte, len(system.AppleDoubleMagic))
	_, err = io.ReadFull(handle, header)
	return err == nil && string(header) == system.AppleDoubleMagic
}
