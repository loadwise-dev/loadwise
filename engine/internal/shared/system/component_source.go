// Bounded reading of source files, with the size limit for component sources.
package system

import (
	"fmt"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// MaxComponentSourceBytes is 1 MiB.
const MaxComponentSourceBytes = 1 << 20

// maxCompactedSourceBytes is the largest file an OversizedReader shortens. A larger one is refused by its size: reading
// a saved report of several gigabytes only to refuse it can use up the memory.
const maxCompactedSourceBytes = 8 << 20

// RangeError is what the TS throws for a source over the size limit, so callers can tell it from other failures.
type RangeError struct {
	Message string
}

func (err *RangeError) Error() string {
	return err.Message
}

// OversizedReader is the TS callback `(descriptor, size, limit) => Buffer | undefined`. The virtual file system has no
// descriptors, so it gets the whole file contents instead. nil stands for `undefined`.
type OversizedReader func(contents []byte, size int, limit int) []byte

// resolveSourcePath is `fs.realpathSync.native(file)`; the virtual file system returns the path itself when it cannot
// resolve it, and the caller's `Stat` then reports the missing file.
func resolveSourcePath(fileSystem vfs.FS, file string) string {
	return fileSystem.Realpath(file)
}

// PreloadRegularFile reads path when the file system knows, without asking the disk, that it is a regular file of at most
// limit bytes. A caller that checks a file before reading it then opens it once.
func PreloadRegularFile(fileSystem vfs.FS, path string, limit int64) {
	if preloader, ok := fileSystem.(interface {
		PreloadRegularFile(path string, limit int64)
	}); ok {
		preloader.PreloadRegularFile(path, limit)
	}
}

// ReadBoundedSourceBytes reads a regular file of at most 1 MiB. A source over the limit is an error, unless
// `readOversized` returns a compact form that fits.
func ReadBoundedSourceBytes(fileSystem vfs.FS, file string, description string, readOversized OversizedReader) ([]byte, error) {
	// Follow a link to its target first, so a link to a device, a FIFO or a folder is rejected before it is opened,
	// while a link to a regular project file reads like the file itself.
	target := resolveSourcePath(fileSystem, file)
	PreloadRegularFile(fileSystem, target, MaxComponentSourceBytes)
	info := fileSystem.Stat(target)
	if info == nil {
		return nil, newNodeError("ENOENT", "lstat", target)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s source is not a regular file", description)
	}
	size := int(info.Size())
	// A file that will be refused is not read at all.
	if size > maxCompactedSourceBytes || size > MaxComponentSourceBytes && readOversized == nil {
		return nil, &RangeError{Message: fmt.Sprintf("%s source exceeds the 1 MiB size limit", description)}
	}
	// The bytes as stored: the virtual file system's ReadFile drops a byte order mark and decodes UTF-16.
	bytes, ok := rule.ReadFileBytes(fileSystem, target)
	if !ok {
		_, code := rule.ReadFileOrFailure(fileSystem, target)
		return nil, newNodeError(code, "open", target)
	}
	if size > MaxComponentSourceBytes {
		if len(bytes) != size {
			return nil, fmt.Errorf("%s source changed size while being read", description)
		}
		compact := readOversized(bytes, size, MaxComponentSourceBytes)
		if compact == nil || len(compact) > MaxComponentSourceBytes {
			return nil, &RangeError{Message: fmt.Sprintf("%s source exceeds the 1 MiB size limit", description)}
		}
		return compact, nil
	}
	if len(bytes) != size {
		return nil, fmt.Errorf("%s source changed size while being read", description)
	}
	return bytes, nil
}

// decodeUTF8Lossy is `buffer.toString('utf8')`: every maximal invalid subsequence becomes one U+FFFD (the WHATWG
// decoder), where `strings.ToValidUTF8` merges a whole run and a rune loop counts each byte.
func decodeUTF8Lossy(bytes []byte) string {
	if utf8.Valid(bytes) {
		return string(bytes)
	}
	decoded := make([]byte, 0, len(bytes)+8)
	for index := 0; index < len(bytes); {
		lead := bytes[index]
		if lead < utf8.RuneSelf {
			decoded = append(decoded, lead)
			index++
			continue
		}
		continuations, lowest, highest := utf8SequenceShape(lead)
		if continuations == 0 {
			decoded = utf8.AppendRune(decoded, utf8.RuneError)
			index++
			continue
		}
		end := index + 1
		for taken := 0; taken < continuations && end < len(bytes); taken++ {
			if bytes[end] < lowest || bytes[end] > highest {
				break
			}
			lowest, highest = 0x80, 0xBF
			end++
		}
		if end-index == continuations+1 {
			decoded = append(decoded, bytes[index:end]...)
		} else {
			decoded = utf8.AppendRune(decoded, utf8.RuneError)
		}
		index = end
	}
	return string(decoded)
}

// utf8SequenceShape is how many continuation bytes follow `lead` and the range allowed for the first of them, zero
// continuations for a byte that cannot start a sequence.
func utf8SequenceShape(lead byte) (continuations int, lowest byte, highest byte) {
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		return 1, 0x80, 0xBF
	case lead == 0xE0:
		return 2, 0xA0, 0xBF
	case lead == 0xED:
		return 2, 0x80, 0x9F
	case lead >= 0xE1 && lead <= 0xEF:
		return 2, 0x80, 0xBF
	case lead == 0xF0:
		return 3, 0x90, 0xBF
	case lead == 0xF4:
		return 3, 0x80, 0x8F
	case lead >= 0xF1 && lead <= 0xF3:
		return 3, 0x80, 0xBF
	}
	return 0, 0, 0
}

// DecodeUTF8 is `buffer.toString('utf8')`, as decodeUTF8Lossy.
func DecodeUTF8(bytes []byte) string { return decodeUTF8Lossy(bytes) }

// ReadBoundedSource is the file's UTF-8 text. Bytes that are not valid UTF-8 become U+FFFD, as `toString('utf8')`, and
// a byte order mark stays as U+FEFF.
func ReadBoundedSource(fileSystem vfs.FS, file string, description string) (string, error) {
	bytes, err := ReadBoundedSourceBytes(fileSystem, file, description, nil)
	if err != nil {
		return "", err
	}
	return decodeUTF8Lossy(bytes), nil
}

// ReadComponentSource reads an Astro, Jinja, Svelte or Vue component.
func ReadComponentSource(fileSystem vfs.FS, file string, framework string) (string, error) {
	return ReadBoundedSource(fileSystem, file, framework)
}
