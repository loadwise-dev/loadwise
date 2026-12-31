package files

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// indexEntry is one entry of the Git index, as `git ls-files -s` prints it.
type indexEntry struct {
	name         string
	mode         uint32
	object       []byte
	stage        int
	skipWorktree bool
	assumeValid  bool
}

// parseIndex parses a version 2, 3 or 4 index file; readIndex records the read. It reports false for a split or sparse
// index and for anything it cannot parse, which `git ls-files` must then read. A missing index has no entries.
func parseIndex(path string, hashSize int) ([]indexEntry, bool) {
	data, err := observed.ReadFile(path)
	if err != nil {
		return nil, os.IsNotExist(err)
	}
	if len(data) < 12+hashSize || string(data[:4]) != "DIRC" {
		return nil, false
	}
	version := binary.BigEndian.Uint32(data[4:8])
	if version < 2 || version > 4 {
		return nil, false
	}
	count := binary.BigEndian.Uint32(data[8:12])
	offset := 12
	previous := ""
	end := len(data) - hashSize
	fixed := 40 + hashSize + 2
	if uint64(count) > uint64(end-offset)/uint64(fixed) {
		return nil, false
	}
	entries := make([]indexEntry, 0, count)
	for range count {
		fixed := 40 + hashSize + 2
		if offset+fixed > end {
			return nil, false
		}
		entry := indexEntry{mode: binary.BigEndian.Uint32(data[offset+24:]), object: data[offset+40 : offset+40+hashSize]}
		flags := binary.BigEndian.Uint16(data[offset+40+hashSize:])
		entry.stage = int(flags>>12) & 3
		entry.assumeValid = flags&0x8000 != 0
		if flags&0x4000 != 0 {
			if version < 3 || offset+fixed+2 > end {
				return nil, false
			}
			entry.skipWorktree = binary.BigEndian.Uint16(data[offset+fixed:])&0x4000 != 0
			fixed += 2
		}
		name := offset + fixed
		if version == 4 {
			strip, width := indexVarint(data[name:end])
			if width == 0 || strip > len(previous) {
				return nil, false
			}
			terminator := bytes.IndexByte(data[name+width:end], 0)
			if terminator < 0 {
				return nil, false
			}
			entry.name = previous[:len(previous)-strip] + string(data[name+width:name+width+terminator])
			offset = name + width + terminator + 1
		} else {
			terminator := bytes.IndexByte(data[name:end], 0)
			if terminator < 0 {
				return nil, false
			}
			entry.name = string(data[name : name+terminator])
			offset += (fixed + terminator + 8) &^ 7
		}
		previous = entry.name
		entries = append(entries, entry)
	}
	const extensionHeaderSize = 8
	for end-offset >= extensionHeaderSize {
		signature := string(data[offset : offset+4])
		if signature == "link" || signature == "sdir" {
			return nil, false
		}
		length := binary.BigEndian.Uint32(data[offset+4:])
		offset += extensionHeaderSize
		if uint64(length) > uint64(end-offset) {
			return nil, false
		}
		offset += int(length)
	}
	return entries, offset == end
}

// indexVarint is decode_varint of Git's varint.c; width 0 means malformed.
func indexVarint(data []byte) (int, int) {
	if len(data) == 0 {
		return 0, 0
	}
	character := data[0]
	value := int(character & 127)
	width := 1
	for character&128 != 0 {
		if width >= len(data) || value > 1<<40 {
			return 0, 0
		}
		value++
		character = data[width]
		width++
		value = value<<7 + int(character&127)
	}
	return value, width
}

// cachedListing is `git ls-files -s -v --cached -z -- .` from a folder prefix (`""` or ending in `/`) of the
// repository: each entry under it, relative to it.
func cachedListing(entries []indexEntry, prefix string) string {
	var output strings.Builder
	for _, entry := range entries {
		if !strings.HasPrefix(entry.name, prefix) {
			continue
		}
		tag := byte('H')
		if entry.stage != 0 {
			tag = 'M'
		} else if entry.skipWorktree {
			tag = 'S'
		}
		if entry.assumeValid {
			tag += 'a' - 'A'
		}
		output.WriteByte(tag)
		output.WriteByte(' ')
		mode := strconv.FormatUint(uint64(entry.mode), 8)
		output.WriteString(strings.Repeat("0", max(0, 6-len(mode))))
		output.WriteString(mode)
		output.WriteByte(' ')
		output.WriteString(hex.EncodeToString(entry.object))
		output.WriteByte(' ')
		output.WriteByte(byte('0' + entry.stage))
		output.WriteByte('\t')
		output.WriteString(entry.name[len(prefix):])
		output.WriteByte(0)
	}
	return output.String()
}
