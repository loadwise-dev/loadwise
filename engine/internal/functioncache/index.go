// Package functioncache carries completed, syntax-only facts across checks.
// Neither caller-specific answers nor identifiers from the type checker are reusable.
package functioncache

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"slices"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Fact names a condition proven for the entire declaration, including nested bodies.
type Fact byte

const (
	NoSuspiciousLogic Fact = iota + 1
	NoRejectionHandlers
	NoCalls
	SoleReturnCall
	SoleReturnMemberCall // Only the syntax survives. Resolve the receiver again.

	// Very short functions are cheaper to visit. Bound the index independently
	// of the report cache, which may also choose to discard it.
	minimumBytes = 256
	maxFacts     = 8192
)

type digest = [sha256.Size]byte

// Reuse a bounded workspace without retaining source strings or syntax trees.
type declarationHasher struct {
	hash   hash.Hash
	buffer [4096]byte
}

var declarationHashers = sync.Pool{New: func() any {
	return &declarationHasher{hash: sha256.New()}
}}

func hashDeclaration(header [10]byte, path, text string) digest {
	worker := declarationHashers.Get().(*declarationHasher)
	worker.hash.Reset()
	used := copy(worker.buffer[:], header[:])
	for _, part := range [...]string{path, "\x00", text} {
		for len(part) > 0 {
			count := copy(worker.buffer[used:], part)
			part = part[count:]
			used += count
			if used == len(worker.buffer) {
				worker.hash.Write(worker.buffer[:])
				used = 0
			}
		}
	}
	worker.hash.Write(worker.buffer[:used])
	result := digest(worker.hash.Sum(worker.buffer[:0]))
	declarationHashers.Put(worker)
	return result
}

// Index holds only digests. A fact must be observed again to reach the next
// snapshot. Multiple checker shards can visit the same file concurrently.
type Index struct {
	// Immutable slots let warm misses avoid the lock. Only the prior snapshot
	// can yield hits, independently of which keys survive sampling.
	previous map[digest]uint16
	mu       sync.Mutex
	hits     []bool
	next     map[digest]struct{}
	zeroBits int
}

func New(previous []byte) *Index {
	if len(previous) > maxFacts*sha256.Size || len(previous)%sha256.Size != 0 {
		previous = nil
	}
	count := len(previous) / sha256.Size
	index := &Index{next: make(map[digest]struct{}, count)}
	if count > 0 {
		index.previous = make(map[digest]uint16, count)
		index.hits = make([]bool, count)
		for slot := range count {
			index.previous[digest(previous[:sha256.Size])] = uint16(slot)
			previous = previous[sha256.Size:]
		}
	}
	return index
}

// include records either a freshly proved fact or a verified prior hit.
// A failed reuse attempt must not seed the next snapshot.
func (index *Index) include(key digest, reuse bool) bool {
	var slot uint16
	if reuse {
		var known bool
		slot, known = index.previous[key]
		if !known {
			return false
		}
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	if reuse {
		index.hits[slot] = true
	}
	if index.zeroBits != 0 && !matchesSample(&key, index.zeroBits) {
		return true
	}
	index.next[key] = struct{}{}

	// Each sample is contained in the previous one. Once a sample overflows,
	// it cannot fit the final set, so the first size that fits is independent
	// of arrival order. Distinct digests cannot share all 256 bits.
	for len(index.next) > maxFacts {
		index.zeroBits++
		for candidate := range index.next {
			if !matchesSample(&candidate, index.zeroBits) {
				delete(index.next, candidate)
			}
		}
	}
	return true
}

// Require successive low bits of the digest to be zero, one byte at a time.
func matchesSample(key *digest, zeroBits int) bool {
	for i := 0; zeroBits > 0; i++ {
		mask := byte((1 << min(zeroBits, 8)) - 1)
		if key[i]&mask != 0 {
			return false
		}
		zeroBits -= 8
	}
	return true
}

// A top-level, error-free declaration has a stable parse boundary. Offsets can
// shift after sibling edits. The slice includes decorators and leading trivia.
func declarationKey(file *ast.SourceFile, declaration *ast.Node, fact Fact) (digest, bool) {
	if declaration == nil || file == nil || !ast.IsFunctionDeclaration(declaration) ||
		declaration.Parent != file.AsNode() || declaration.Body() == nil ||
		declaration.End()-declaration.Pos() < minimumBytes || len(file.Diagnostics()) != 0 ||
		len(file.JSDiagnostics()) != 0 || file.IsDeclarationFile {
		return digest{}, false
	}
	// Separate the file path from source with a byte not accepted in paths.
	module := file.ParseOptions().ExternalModuleIndicatorOptions
	header := [10]byte{byte(fact), byte(file.ScriptKind), byte(file.LanguageVariant)}
	if module.Force {
		header[3] = 1
	}
	if module.JSX {
		header[4] = 1
	}
	if file.ExternalModuleIndicator != nil {
		header[5] = 1
	}
	binary.LittleEndian.PutUint32(header[6:], uint32(declaration.LoadFlags()&ast.NodeFlagsContextFlags))
	return hashDeclaration(header, file.FileName(), file.Text()[declaration.Pos():declaration.End()]), true
}

func (index *Index) Unchanged(file *ast.SourceFile, declaration *ast.Node, fact Fact) bool {
	if len(index.previous) == 0 {
		return false
	}
	key, ok := declarationKey(file, declaration, fact)
	if !ok {
		return false
	}
	return index.include(key, true)
}

// Remember reports declaration eligibility, even if sampling excludes this fact.
func (index *Index) Remember(file *ast.SourceFile, declaration *ast.Node, fact Fact) bool {
	key, eligible := declarationKey(file, declaration, fact)
	if eligible {
		index.include(key, false)
	}
	return eligible
}

// Stats counts distinct facts, even if multiple checker shards visit the
// same declaration. Reuse counts include facts later sampled out.
func (index *Index) Stats() (previous, reused, recorded int) {
	index.mu.Lock()
	defer index.mu.Unlock()
	for _, known := range index.hits {
		if known {
			reused++
		}
	}
	return len(index.previous), reused, len(index.next)
}

// Encode returns the current facts in a stable order independent of worker
// scheduling, including when only a sample fits.
func (index *Index) Encode() []byte {
	index.mu.Lock()
	defer index.mu.Unlock()
	if len(index.next) == 0 {
		return nil
	}
	ordered := make([]digest, 0, len(index.next))
	for key := range index.next {
		ordered = append(ordered, key)
	}
	slices.SortFunc(ordered, func(left, right digest) int { return bytes.Compare(left[:], right[:]) })
	encoded := make([]byte, 0, sha256.Size*len(ordered))
	for _, key := range ordered {
		encoded = append(encoded, key[:]...)
	}
	return encoded
}
