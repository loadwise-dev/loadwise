package replay

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// entryMagic starts every entry file. The digit is the layout's version: change it with the layout or with any rule
// of what a manifest covers, so that older entries are never read as newer ones.
const entryMagic = "LWREPLAY4\n"

// Optional syntax facts share the report's entry, age and eviction budget.
const maxFactsBytes = 1 << 20

// Bound speculative allocation before the individual records have been checked.
// Larger manifests grow normally once this initial space fills.
const maxInitialDirectories = 1 << 14

const digestSize = sha256.Size
const entryHeaderSize = len(entryMagic) + digestSize

// momentSize is the width of a stored time: nanoseconds since 1970.
const momentSize = 8

// errCorrupt is an entry file that is truncated, damaged or not an entry.
var errCorrupt = errors.New("replay: the stored result is damaged")

// Outcome is what a check printed and its exit status.
type Outcome struct {
	Stdout string
	Stderr string
	Code   int
}

// entry is one stored result with everything it depends on.
type entry struct {
	key [digestSize]byte
	// created is when the check that produced the result started; a result is replayed for maxAge from then.
	created  time.Time
	outcome  Outcome
	manifest manifest
	facts    []byte
}

type encoder struct {
	file []byte
	size int64
}

// During the sizing pass, space counts the bytes without retaining them.
func (out *encoder) space(length int) []byte {
	start := out.size
	out.size += int64(length)
	if out.file == nil {
		return nil
	}
	return out.file[start:out.size]
}

func (out *encoder) write(value []byte) {
	copy(out.space(len(value)), value)
}

func (out *encoder) number(value int) {
	var encoded [binary.MaxVarintLen64]byte
	out.write(encoded[:binary.PutUvarint(encoded[:], uint64(value))])
}

func (out *encoder) text(value string) {
	out.number(len(value))
	copy(out.space(len(value)), value)
}

func (out *encoder) texts(values []string) {
	out.number(len(values))
	for _, value := range values {
		out.text(value)
	}
}

// encode is the entry file: the magic, the checksum of everything after it, then the key, the time of the check,
// the outcome, the manifest and optional facts. Size the entry first so an oversized manifest returns nil before allocating
// the file and a large result needs only one buffer.
func (stored *entry) encode() []byte {
	sizing := encoder{size: int64(entryHeaderSize)}
	stored.encodeBody(&sizing)
	if sizing.size > maxEntryBytes {
		return nil
	}
	file := make([]byte, sizing.size)
	copy(file, entryMagic)
	stored.encodeBody(&encoder{file: file, size: int64(entryHeaderSize)})
	sum := sha256.Sum256(file[entryHeaderSize:])
	copy(file[len(entryMagic):], sum[:])
	return file
}

func (stored *entry) encodeBody(body *encoder) {
	body.write(stored.key[:])
	var moment [momentSize]byte
	binary.BigEndian.PutUint64(moment[:], uint64(stored.created.UnixNano()))
	body.write(moment[:])
	body.number(stored.outcome.Code)
	body.text(stored.outcome.Stdout)
	body.text(stored.outcome.Stderr)
	body.number(len(stored.manifest.effects))
	for _, effect := range stored.manifest.effects {
		body.text(effect.Name)
		body.text(effect.Argument)
	}
	body.number(len(stored.manifest.queries))
	for _, query := range stored.manifest.queries {
		body.text(query.Runner)
		body.text(query.Directory)
		body.texts(query.Args)
		body.text(query.Options)
		body.write(query.Answer[:])
	}
	body.number(len(stored.manifest.parsed))
	for _, file := range stored.manifest.parsed {
		body.text(file.directory)
		body.text(file.name)
		body.text(file.digester)
		body.text(file.option)
		body.write(file.stamp[:])
		body.write(file.content[:])
	}
	body.number(len(stored.manifest.directories))
	for _, record := range stored.manifest.directories {
		body.text(record.path)
		body.number(int(record.depth))
		body.texts(record.names)
		body.texts(record.absent)
		body.write(record.digest[:])
	}
	// Leave room for the length prefix. Facts must never displace a usable result.
	if size := len(stored.facts); size > 0 && size <= maxFactsBytes && body.size+binary.MaxVarintLen64+int64(size) <= maxEntryBytes {
		body.number(size)
		body.write(stored.facts)
	}
}

// decoder reads an entry's body. Counts are checked against the remaining bytes before decoding the items.
type decoder struct {
	rest   []byte
	failed bool
}

func (in *decoder) take(count int) []byte {
	if in.failed || count < 0 || count > len(in.rest) {
		in.failed = true
		return nil
	}
	taken := in.rest[:count]
	in.rest = in.rest[count:]
	return taken
}

func (in *decoder) number() int {
	value, width := binary.Uvarint(in.rest)
	if in.failed || width <= 0 || value > uint64(len(in.rest)) {
		in.failed = true
		return 0
	}
	in.rest = in.rest[width:]
	return int(value)
}

func (in *decoder) text() string {
	return string(in.take(in.number()))
}

func (in *decoder) texts() []string {
	// A count alone does not prove that the entry contains that many strings.
	const maxInitialTexts = 1024
	count := in.number()
	values := make([]string, 0, min(count, maxInitialTexts))
	for range count {
		value := in.text()
		if in.failed {
			return nil
		}
		values = append(values, value)
	}
	return values
}

func (in *decoder) digest() (digest [digestSize]byte) {
	copy(digest[:], in.take(digestSize))
	return digest
}

func (in *decoder) moment() time.Time {
	encoded := in.take(momentSize)
	if in.failed {
		return time.Time{}
	}
	return time.Unix(0, int64(binary.BigEndian.Uint64(encoded)))
}

// decodeEntry reads an entry file. Every count is at most the bytes that remain, as each item takes at least one.
func decodeEntry(file []byte) (*entry, error) {
	if len(file) < entryHeaderSize || string(file[:len(entryMagic)]) != entryMagic {
		return nil, errCorrupt
	}
	if sum := sha256.Sum256(file[entryHeaderSize:]); !bytes.Equal(sum[:], file[len(entryMagic):entryHeaderSize]) {
		return nil, errCorrupt
	}
	in := &decoder{rest: file[entryHeaderSize:]}
	stored := &entry{key: in.digest(), created: in.moment()}
	stored.outcome.Code = in.number()
	stored.outcome.Stdout = in.text()
	stored.outcome.Stderr = in.text()
	for range in.number() {
		effect := observed.Effect{Name: in.text(), Argument: in.text()}
		if in.failed {
			return nil, errCorrupt
		}
		stored.manifest.effects = append(stored.manifest.effects, effect)
	}
	for range in.number() {
		query := observed.Query{Runner: in.text(), Directory: in.text(), Args: in.texts(), Options: in.text()}
		query.Answer = in.digest()
		if in.failed {
			return nil, errCorrupt
		}
		stored.manifest.queries = append(stored.manifest.queries, query)
	}
	for range in.number() {
		file := parsedFile{directory: in.text(), name: in.text(), digester: in.text(), option: in.text()}
		file.stamp, file.content = in.digest(), in.digest()
		if in.failed {
			return nil, errCorrupt
		}
		stored.manifest.parsed = append(stored.manifest.parsed, file)
	}
	// Even an empty path, depth and two empty name lists take four varints.
	const minDirectoryBytes = digestSize + 4
	directoryCount := in.number()
	if directoryCount > len(in.rest)/minDirectoryBytes {
		return nil, errCorrupt
	}
	if directoryCount > 0 {
		stored.manifest.directories = make([]directory, 0, min(directoryCount, maxInitialDirectories))
	}
	for range directoryCount {
		record := directory{path: in.text()}
		record.depth = depth(in.number())
		record.names, record.absent = in.texts(), in.texts()
		record.digest = in.digest()
		if in.failed {
			return nil, errCorrupt
		}
		stored.manifest.directories = append(stored.manifest.directories, record)
	}
	if len(in.rest) != 0 {
		size := in.number()
		if size == 0 || size > maxFactsBytes {
			return nil, errCorrupt
		}
		// A subslice would keep the full entry alive throughout manifest validation.
		stored.facts = bytes.Clone(in.take(size))
	}
	if in.failed || len(in.rest) != 0 {
		return nil, errCorrupt
	}
	for _, query := range stored.manifest.queries {
		if len(query.Args) == 0 {
			return nil, errCorrupt
		}
	}
	return stored, nil
}
