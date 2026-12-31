package lwconfig

// Policy files are read through the handle that was checked: a file swapped or grown after it was inspected is refused.

import (
	"io"
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// A variable, so that a test can change a file between its inspection and the open.
var openPolicy = observed.OpenNoFollow

type policyReading int

const (
	policyRead policyReading = iota
	policyTooLarge
	policyChanged
)

// inspectPolicy describes the file itself, not what a link there leads to.
func inspectPolicy(filename string) (os.FileInfo, error) {
	info, err := observed.Lstat(filename)
	if err == nil {
		// Windows looks a file's identity up by path when first compared, which would name a later replacement.
		os.SameFile(info, info)
	}
	return info, err
}

// readPolicy reads the regular file that inspected describes, never more than limit bytes of it.
func readPolicy(filename string, inspected os.FileInfo, limit int) ([]byte, policyReading, error) {
	file, err := openPolicy(filename)
	if err != nil {
		return nil, policyRead, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, policyRead, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(inspected, opened) {
		return nil, policyChanged, nil
	}
	if opened.Size() > int64(limit) {
		return nil, policyTooLarge, nil
	}
	contents, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, policyRead, err
	}
	if len(contents) > limit {
		return nil, policyTooLarge, nil
	}
	return contents, policyRead, nil
}
