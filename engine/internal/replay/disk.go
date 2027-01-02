package replay

import (
	"encoding/binary"
	"errors"
	"hash"
	"io/fs"
	"iter"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

// nodeKind is what a directory entry is. A link is a symbolic link or, on Windows, a junction.
type nodeKind uint8

const (
	kindFile nodeKind = iota + 1
	kindDirectory
	kindLink
)

// stamp identifies one version of a directory entry without reading it: the trust Git places in its index. A
// directory's stamp is its identity only, since its times move with every change of its entries and those are
// compared by name.
type stamp struct {
	kind nodeKind
	// mode is the Unix mode or the Windows attributes.
	mode uint32
	// owner is the Unix user and group, or the Windows reparse tag.
	owner    uint64
	size     int64
	modified int64
	// changed is the change time: Unix ctime, which no program can set, and Windows ChangeTime, which moves with every
	// change and which a program can put back only by asking for exactly that (FILE_BASIC_INFO).
	changed int64
	// born is the Windows creation time.
	born   int64
	id     uint64
	device uint64
}

const stampSize = 1 + 4 + 7*8

func (value *stamp) write(digest hash.Hash) {
	var encoded [stampSize]byte
	value.encodeInto(&encoded)
	digest.Write(encoded[:])
}

func (value *stamp) encodeInto(encoded *[stampSize]byte) {
	encoded[0] = byte(value.kind)
	binary.LittleEndian.PutUint32(encoded[1:], value.mode)
	for index, field := range [...]uint64{value.owner, uint64(value.size), uint64(value.modified), uint64(value.changed),
		uint64(value.born), value.id, value.device} {
		binary.LittleEndian.PutUint64(encoded[5+8*index:], field)
	}
}

// node is one entry of a directory.
type node struct {
	// name is the entry's name as the disk stores it.
	name string
	// alias is the entry's Windows short name, by which it can also be opened.
	alias string
	stamp stamp
	// stamped is false until the stamp is read from the entry itself: a Unix listing only knows the kind, and what a
	// Windows listing says about a file can be older than the file.
	stamped bool
	// changedAt is the change time in nanoseconds since 1970, zero when the file system keeps none.
	changedAt int64
}

// listing is a directory as the disk has it now.
type listing struct {
	path  string
	nodes []*node
	index map[string]*node
	// changedAt is the directory's own change time, which moves when an entry is added, removed or renamed.
	changedAt int64
	device    uint64
	// foreign: an entry's name has a character outside ASCII. Windows may then find an entry under a name that
	// the comparison of names here does not match; only the Windows listing sets it.
	foreign bool
	mutex   sync.Mutex
}

// errUnobservable marks a path whose state the stamps cannot pin down. Such a check is not stored, and a stored
// result that meets one is not replayed.
var errUnobservable = errors.New("replay: a path cannot be observed reliably")

func unobservable(path string, reason string) error {
	return &fs.PathError{Op: reason, Path: path, Err: errUnobservable}
}

// disk reads directories, each at most once for the life of the value. One pass over a manifest uses one disk.
type disk struct {
	mutex    sync.Mutex
	listings map[string]*listingRead
}

type listingRead struct {
	once    sync.Once
	listing *listing
	err     error
}

func newDisk() *disk {
	return &disk{listings: map[string]*listingRead{}}
}

// list is the listing of a real directory.
func (source *disk) list(directory string) (*listing, error) {
	source.mutex.Lock()
	read := source.listings[directory]
	if read == nil {
		read = &listingRead{}
		source.listings[directory] = read
	}
	source.mutex.Unlock()
	read.once.Do(func() { read.listing, read.err = readListing(directory) })
	return read.listing, read.err
}

// readAhead reads the listings of the given directories and of every directory above them, several at a time.
// Reading the folders is most of the work of a pass. It goes down from each root, into what the listing above shows
// as a directory, so nothing is asked about a path that does not exist, and a folder is read as soon as the one
// holding it has been. What lies behind a link is left to the pass, which also asks again for a listing that failed
// here and is then told of the failure.
func (source *disk) readAhead(directories iter.Seq[string]) {
	var roots []string
	below := map[string][]string{}
	wanted := map[string]struct{}{}
	for path := range directories {
		for {
			if _, seen := wanted[path]; seen {
				break
			}
			wanted[path] = struct{}{}
			if isRoot(path) {
				roots = append(roots, path)
				break
			}
			above, _ := split(path)
			below[above] = append(below[above], path)
			path = above
		}
	}
	var group parallel.Group
	slots := make(chan struct{}, maxReadWorkers)
	// visit reads the listing of real, which the pass names as path.
	var visit func(path string, real string)
	visit = func(path string, real string) {
		slots <- struct{}{}
		defer func() { <-slots }()
		list, err := source.list(real)
		if err != nil {
			return
		}
		for _, child := range below[path] {
			_, name := split(child)
			if entry, err := list.find(name); err == nil && entry != nil && entry.stamp.kind == kindDirectory {
				group.Go(func() { visit(child, filepath.Join(real, entry.name)) })
			}
		}
	}
	for _, root := range roots {
		group.Go(func() { visit(root, root) })
	}
	group.Wait()
}

// maxReadWorkers is how many folders are read at once, which waits on the disk more than on a processor.
const maxReadWorkers = 16

// split is filepath.Dir and filepath.Base of a clean absolute path that is no root, without cleaning it again.
func split(path string) (directory string, name string) {
	cut := strings.LastIndexByte(path, filepath.Separator)
	if cut < len(filepath.VolumeName(path))+1 {
		return path[:cut+1], path[cut+1:]
	}
	return path[:cut], path[cut+1:]
}

// isRoot reports whether a clean absolute path names a file system root, which no directory lists.
func isRoot(path string) bool {
	return len(path) == len(filepath.VolumeName(path))+1
}

// sort orders the entries by name, so that a digest over them does not depend on the order the disk lists them in.
func (list *listing) sort() {
	slices.SortFunc(list.nodes, func(left, right *node) int { return strings.Compare(left.name, right.name) })
}
