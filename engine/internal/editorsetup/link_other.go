//go:build !windows

package editorsetup

import "os"

func linkDirectory(directory, link string) error { return os.Symlink(directory, link) }
