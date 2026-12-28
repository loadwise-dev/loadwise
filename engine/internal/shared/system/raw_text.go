package system

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// ReadRawText is fs.readFileSync(filename, 'utf8'): the file as UTF-8 text with a byte order mark kept as U+FEFF and
// no UTF-16 decoding, which vfs.FS.ReadFile does. The read is recorded like any other; ok is false where Node throws.
func ReadRawText(fileSystem vfs.FS, filename string) (text string, ok bool) {
	bytes, ok := rule.ReadFileBytes(fileSystem, filename)
	if !ok {
		return "", false
	}
	return decodeUTF8Lossy(bytes), true
}
