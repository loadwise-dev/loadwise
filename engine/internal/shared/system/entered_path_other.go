//go:build !windows

package system

// EnteredPath leaves a path as given: there are no short names to spell out.
func EnteredPath(path string) string {
	return path
}
