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
const entryMagic = "LWREPLAY2\n"

const digestSize = sha256.Size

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
}

type encoder struct {
	bytes.Buffer
}

func (out *encoder) number(value int) {
	var encoded [binary.MaxVarintLen64]byte
	out.Write(encoded[:binary.PutUvarint(encoded[:], uint64(value))])
}

func (out *encoder) text(value string) {
	out.number(len(value))
	out.WriteString(value)
}

func (out *encoder) texts(values []string) {
	out.number(len(values))
	for _, value := range values {
		out.text(value)
	}
}

// encode is the entry file: the magic, the checksum of everything after it, then the key, the time of the check,
// the outcome and the manifest. The checksum catches a truncated or damaged file.
func (stored *entry) encode() []byte {
	body := &encoder{}
	body.Write(stored.key[:])
	body.Write(binary.BigEndian.AppendUint64(nil, uint64(stored.created.UnixNano())))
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
		body.Write(query.Answer[:])
	}
	body.number(len(stored.manifest.parsed))
	for _, file := range stored.manifest.parsed {
		body.text(file.directory)
		body.text(file.name)
		body.text(file.digester)
		body.text(file.option)
		body.Write(file.stamp[:])
		body.Write(file.content[:])
	}
	body.number(len(stored.manifest.directories))
	for _, record := range stored.manifest.directories {
		body.text(record.path)
		body.number(int(record.depth))
		body.texts(record.names)
		body.texts(record.absent)
		body.Write(record.digest[:])
	}
	sum := sha256.Sum256(body.Bytes())
	file := make([]byte, 0, len(entryMagic)+len(sum)+body.Len())
	file = append(file, entryMagic...)
	file = append(file, sum[:]...)
	return append(file, body.Bytes()...)
}

// decoder reads an entry's body. Every length is checked against the bytes that remain, so a damaged or hostile
// file cannot make it allocate more than the file holds.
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
	values := make([]string, 0, in.number())
	for range cap(values) {
		values = append(values, in.text())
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
	header := len(entryMagic) + digestSize
	if len(file) < header || string(file[:len(entryMagic)]) != entryMagic {
		return nil, errCorrupt
	}
	if sum := sha256.Sum256(file[header:]); !bytes.Equal(sum[:], file[len(entryMagic):header]) {
		return nil, errCorrupt
	}
	in := &decoder{rest: file[header:]}
	stored := &entry{key: in.digest(), created: in.moment()}
	stored.outcome.Code = in.number()
	stored.outcome.Stdout = in.text()
	stored.outcome.Stderr = in.text()
	for range in.number() {
		stored.manifest.effects = append(stored.manifest.effects, observed.Effect{Name: in.text(), Argument: in.text()})
	}
	for range in.number() {
		query := observed.Query{Runner: in.text(), Directory: in.text(), Args: in.texts(), Options: in.text()}
		query.Answer = in.digest()
		stored.manifest.queries = append(stored.manifest.queries, query)
	}
	for range in.number() {
		file := parsedFile{directory: in.text(), name: in.text(), digester: in.text(), option: in.text()}
		file.stamp, file.content = in.digest(), in.digest()
		stored.manifest.parsed = append(stored.manifest.parsed, file)
	}
	for range in.number() {
		record := directory{path: in.text()}
		record.depth = depth(in.number())
		record.names, record.absent = in.texts(), in.texts()
		record.digest = in.digest()
		stored.manifest.directories = append(stored.manifest.directories, record)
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
