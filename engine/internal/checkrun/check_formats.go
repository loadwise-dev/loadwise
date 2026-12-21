package checkrun

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

var renderedFormats = formats.RenderedFormats()

// renderReport is printStructuredReport's renderReports call for a format other than json: one entry per selected
// checker, with maintainability's findings relative to the checked folder and the others' to the working directory.
func (c *Context) renderReport(check *lwconfig.CheckOptions, selected []text.Checker, parsed []*jsv.Object,
	coverage *jsv.Object) (string, error) {
	entries := make([]formats.Entry, len(selected))
	for index, checker := range selected {
		root := c.Options.Cwd
		if checker.Name == "maint" {
			root = check.Directory
		}
		entry := formats.Entry{Pillar: checker.JSONKey, Root: root, RepositoryDirectory: check.Directory, Report: parsed[index]}
		if coverage != nil {
			entry.Coverage = coverage.Object(checker.JSONKey)
		}
		entries[index] = entry
	}
	output, err := formats.Render(check.Format, entries, formats.NativeHost(osFS{}, c.Options.Cwd))
	if err != nil {
		return "", unsupported("a %s report that throws (%v)", check.Format, err)
	}
	return output, nil
}

// osFS answers the formats' file system questions from the disk. What Node would answer differently (a Windows
// junction) is an error, which makes the check fall back.
type osFS struct{}

func (osFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (osFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (osFS) Realpath(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func (osFS) Readlink(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, iofs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeIrregular != 0 {
		return "", false, errors.New("an irregular file such as a junction: " + path)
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
	if links, err := linkCount(path); err != nil || links != 1 {
		return nil, false, err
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
