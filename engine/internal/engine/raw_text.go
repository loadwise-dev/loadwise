package engine

import (
	"io"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// RawText is a file's bytes as they are stored, for a caller that looks at many files once and changes none. A source
// comes from the scan, which reads it anyway and keeps it, so whichever asks first reads for both. Any other file is
// read into buffer, which the scan does not keep. It is false for a file that is larger than limit or not readable.
func (fileSystem *scanFS) RawText(path string, buffer *[]byte, limit int64) ([]byte, bool) {
	if !fileSystem.onDisk || tspath.HasTSFileExtension(path) || tspath.HasJSFileExtension(path) {
		content := fileSystem.content(path)
		if fileSystem.onDisk && len(content.raw) == maxParsedSourceRead {
			return nil, false
		}
		if content.raw != nil {
			return content.raw, true
		}
		return []byte(content.text), content.ok
	}
	opened, err := observed.Open(path)
	if err != nil {
		return nil, false
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	size := int(info.Size())
	*buffer = slices.Grow((*buffer)[:0], size)[:size]
	if _, err := io.ReadFull(opened, *buffer); err != nil {
		return nil, false
	}
	return *buffer, true
}
