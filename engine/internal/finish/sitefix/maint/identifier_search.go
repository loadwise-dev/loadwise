package maint

import (
	"hash/maphash"
	"slices"
	"strings"
)

// noFile is the owner a run does not have yet.
const noFile = -1

// runOwners are the first two application files that hold a run, in listing order. A lookup leaves out one file at
// most, so two are enough.
type runOwners struct{ first, second int }

// outside reports whether a file other than excluded, listed before limit, holds the run.
func (owners runOwners) outside(excluded int, limit int) bool {
	if owners.first != excluded {
		return owners.first < limit
	}
	return owners.second != noFile && owners.second < limit
}

// identifierSearch answers "does another application file contain this name" without searching every file once per
// name. A plain name can only occur inside one maximal run of identifier characters, so the distinct runs of the files
// answer it exactly. Files are read in listing order, in batches that double in size: the first match is often near, and
// a name no file holds needs every file, which the later batches read in parallel.
type identifierSearch struct {
	filter     *methodFilter
	indexed    int   // files[:indexed] are read
	unreadable []int // positions of the files among them that could not be read
	batch      int   // files in the last batch
	shards     [searchShards]runShard
	scratch    [][searchShards][]string
}

// Only method names from long-parameter-list findings can be queried. Every
// matching run contains a four-byte prefix of one such name. Hash collisions
// keep extra runs, then the ordinary substring check decides the result.
const prefixBytes = 4

type methodFilter struct {
	names map[string]bool
	// window is the length of the shortest name. shifts says, for the last prefixBytes bytes of a window of the text, how
	// far the window can move before the start of any name could line up with it; 0 is a window that may start a name.
	window int
	shifts [1 << 16]uint8
}

func methodPrefix(text string) uint16 {
	prefix := uint32(text[0]) | uint32(text[1])<<8 | uint32(text[2])<<16 | uint32(text[3])<<24
	const goldenRatio = 0x9e3779b1
	return uint16((prefix * goldenRatio) >> 16)
}

func newMethodFilter(names []string) *methodFilter {
	shortest := maxFilterWindow
	for _, name := range names {
		shortest = min(shortest, len(name))
	}
	if shortest < prefixBytes {
		return nil
	}
	filter := &methodFilter{names: make(map[string]bool), window: shortest}
	last := shortest - prefixBytes
	for value := range filter.shifts {
		filter.shifts[value] = uint8(last + 1)
	}
	for _, name := range names {
		filter.names[name] = true
		for start := 0; start <= last; start++ {
			slot := &filter.shifts[methodPrefix(name[start:])]
			*slot = min(*slot, uint8(last-start))
		}
	}
	return filter
}

const (
	// maxFilterWindow keeps every shift within a byte.
	maxFilterWindow = 128
	// searchShards is how many parts of the index are filled at once.
	searchShards = 16
	// largestSearchBatch bounds the source texts held at once.
	largestSearchBatch = 512
	// Cap retained string headers at 8 MiB across a full batch on 64-bit systems.
	maxCachedRunsPerShard = 64
	recentRunSlots        = 256
)

// runShard holds the runs whose hash falls to it.
type runShard struct {
	owners map[string]runOwners
	// runs is every distinct run, one per line: far smaller than the sources, so a partial name is found quickly.
	runs strings.Builder
}

var runHash = maphash.MakeSeed()

func shardOf(run string) int { return int(maphash.String(runHash, run) % searchShards) }

// find is strings.Contains over every file but current, in listing order. failed is a file that could not be read
// before any match. name must be made of identifier characters only. read is called from several goroutines.
func (search *identifierSearch) find(files []applicationFile, current string, name string, read func(file applicationFile) (string, bool)) (used bool, failed bool) {
	if search.filter != nil && !search.filter.names[name] {
		*search = identifierSearch{}
	}
	excluded := slices.IndexFunc(files, func(entry applicationFile) bool { return entry.absolute == current })
	for {
		limit := len(files)
		for _, position := range search.unreadable {
			if position != excluded {
				limit = position
				break
			}
		}
		if search.holds(name, excluded, limit) {
			return true, false
		}
		if limit < len(files) || search.indexed == len(files) {
			return false, limit < len(files)
		}
		search.addBatch(files, read)
	}
}

// holds reports whether an indexed file other than excluded, listed before limit, contains name.
func (search *identifierSearch) holds(name string, excluded int, limit int) bool {
	if owners, ok := search.shards[shardOf(name)].owners[name]; ok && owners.outside(excluded, limit) {
		return true
	}
	for index := range search.shards {
		if search.shards[index].holdsPart(name, excluded, limit) {
			return true
		}
	}
	return false
}

func (shard *runShard) holdsPart(name string, excluded int, limit int) bool {
	runs := shard.runs.String()
	for from := 0; from < len(runs); {
		found := strings.Index(runs[from:], name)
		if found < 0 {
			return false
		}
		found += from
		start := strings.LastIndexByte(runs[:found], '\n') + 1
		end := found + strings.IndexByte(runs[found:], '\n')
		if shard.owners[runs[start:end]].outside(excluded, limit) {
			return true
		}
		from = end + 1
	}
	return false
}

// identifierBytes marks the bytes of /[\w$\u0080-\uffff]/ in UTF-8 text: every byte of a character from U+0080 up
// is itself 0x80 or above.
var identifierBytes = func() (table [256]bool) {
	for value := range table {
		character := byte(value)
		table[value] = character >= 0x80 || character == '$' || character == '_' ||
			(character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9')
	}
	return table
}()

// addBatch reads and indexes the next files.
func (search *identifierSearch) addBatch(files []applicationFile, read func(file applicationFile) (string, bool)) {
	search.batch = min(max(1, 2*search.batch), largestSearchBatch, len(files)-search.indexed)
	first := search.indexed
	if len(search.scratch) < search.batch {
		search.scratch = append(search.scratch, make([][searchShards][]string, search.batch-len(search.scratch))...)
	}
	runs := search.scratch[:search.batch]
	readable := make([]bool, search.batch)
	parallelEach(search.batch, func(index int) {
		text, ok := read(files[first+index])
		if readable[index] = ok; ok {
			collectRuns(text, &runs[index], search.filter)
		}
	})
	parallelEach(searchShards, func(shard int) {
		for index := range runs {
			names := runs[index][shard]
			search.shards[shard].add(first+index, names)
			if cap(names) > maxCachedRunsPerShard {
				runs[index][shard] = nil
			} else {
				clear(names)
				runs[index][shard] = names[:0]
			}
		}
	})
	for index, ok := range readable {
		if !ok {
			search.unreadable = append(search.unreadable, first+index)
		}
	}
	search.indexed += search.batch
}

// next is a position inside the first name that starts at or after offset, or an earlier one whose bytes only look like
// it; len(text) when no name follows. A name lies within one run, so the run around the position holds the name.
func (filter *methodFilter) next(text string, offset int) int {
	last := filter.window - prefixBytes
	for end := offset + last; end+prefixBytes <= len(text); {
		shift := int(filter.shifts[methodPrefix(text[end:])])
		if shift == 0 {
			return end
		}
		end += shift
	}
	return len(text)
}

// A small cache filters common repeats without allocating a set for each file.
// Hash collisions can pass repeats through, so add checks the file position too.
func collectRuns(text string, runs *[searchShards][]string, filter *methodFilter) {
	var recent [recentRunSlots]string
	for offset := 0; offset < len(text); offset++ {
		if filter != nil {
			if offset = filter.next(text, offset); offset == len(text) {
				break
			}
		}
		if !identifierBytes[text[offset]] {
			continue
		}
		start := offset
		if filter != nil {
			for start > 0 && identifierBytes[text[start-1]] {
				start--
			}
		}
		for offset < len(text) && identifierBytes[text[offset]] {
			offset++
		}
		run := text[start:offset]
		hash := maphash.String(runHash, run)
		slot := hash % recentRunSlots
		if recent[slot] != run {
			recent[slot] = run
			shard := hash % searchShards
			runs[shard] = append(runs[shard], run)
		}
	}
}

// add records the runs of the file at position.
func (shard *runShard) add(position int, runs []string) {
	if shard.owners == nil {
		shard.owners = map[string]runOwners{}
	}
	for _, run := range runs {
		owners, known := shard.owners[run]
		switch {
		case !known:
			// A copy, so that the index does not keep the file's text alive.
			shard.owners[strings.Clone(run)] = runOwners{first: position, second: noFile}
			shard.runs.WriteString(run)
			shard.runs.WriteByte('\n')
		case owners.first != position && owners.second == noFile:
			owners.second = position
			shard.owners[run] = owners
		}
	}
}
