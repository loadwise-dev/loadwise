package observed

import "os"

// OpenNoFollow is OpenNonBlocking: Windows has no flag to refuse a link, so callers compare the opened file with the one
// they inspected.
func OpenNoFollow(name string) (*os.File, error) {
	return OpenNonBlocking(name)
}
