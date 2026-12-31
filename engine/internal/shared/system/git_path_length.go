package system

import (
	"errors"
	"path/filepath"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var filenameTooLong = regexp.MustCompile(`(?i)\bfile ?name too long\b`)

// PathTooLongForGit is the error to show when Git could not enter directory because of the length of its path, which
// detail, Git's own message, tells; nil for any other message.
func PathTooLongForGit(directory, detail string) error {
	if !strings.Contains(detail, "cannot change to ") || !filenameTooLong.MatchString(detail) {
		return nil
	}
	return pathTooLongForGit(directory)
}

func pathTooLongForGit(directory string) error {
	return errors.New("The path of this folder is too long for Git: " + filepath.FromSlash(directory) +
		". Move the project to a folder with a shorter path and run Loadwise again.")
}
