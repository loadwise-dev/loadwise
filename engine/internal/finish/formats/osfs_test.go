package formats

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sync"
)

// osFS is the test's FileSystem on the real disk. Node's realpathSync.native also returns the on-disk case of each
// component, as filepath.EvalSymlinks does on Windows. The hard link count is not checked: os.FileInfo does not expose
// it portably.
type osFS struct{}

func (osFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (osFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

type realpathAnswer struct {
	path string
	err  error
}

// realpaths caches answers across tests: EvalSymlinks is slow on Windows and the disk does not change under a test run.
var realpaths sync.Map

func (osFS) Realpath(path string) (string, error) {
	if known, ok := realpaths.Load(path); ok {
		answer := known.(realpathAnswer)
		return answer.path, answer.err
	}
	answer := realpathAnswer{}
	if _, answer.err = os.Stat(path); answer.err == nil {
		answer.path, answer.err = filepath.EvalSymlinks(path)
	}
	realpaths.Store(path, answer)
	return answer.path, answer.err
}

func (osFS) Readlink(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, iofs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", false, nil
	}
	target, err := os.Readlink(path)
	return target, err == nil, err
}

func (fileSystem osFS) ReadSource(path string, maxSize int64) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, false, nil
	}
	if real, err := fileSystem.Realpath(path); err != nil || real != path {
		return nil, false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}
