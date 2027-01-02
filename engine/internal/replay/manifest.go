package replay

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

// depth says how much of a directory a check depended on.
type depth uint8

const (
	// depthNames: only the entries the check named.
	depthNames depth = iota
	// depthListed: which entries exist and what kind each is.
	depthListed
	// depthSwept: every file in it, read or not. Folders the check listed inside the project are swept, so that a
	// read this package never heard of is still covered there.
	depthSwept
)

// directory is what a check observed in one real directory, as one digest.
type directory struct {
	path  string
	depth depth
	// names are the entries the check used, each compared by stamp whatever the depth.
	names []string
	// absent are names the check looked up and did not find. A listed directory needs none: its listing says so.
	absent []string
	digest [32]byte
	// quiet is used while storing only: the directory itself must not have changed during the check. It is false
	// for a directory outside the project of which the check used named entries only, such as the user's home.
	quiet bool
}

// parsedFile is a file the check used only through what a digester reads from it (observed.ParsedBy).
type parsedFile struct {
	directory string
	name      string
	digester  string
	option    string
	stamp     [32]byte
	content   [32]byte
}

// manifest is everything a stored result depends on outside the key.
type manifest struct {
	directories []directory
	parsed      []parsedFile
	queries     []observed.Query
	effects     []observed.Effect
}

// errChanged is the digest of a directory that no longer holds what the manifest names.
var errChanged = errors.New("replay: an observed entry is gone or has appeared")

// volumeFacts are what a store learns about the stamps of one volume.
type volumeFacts struct {
	// sample is a path on the volume.
	sample string
	// latest is the newest change time among the volume's stamps, and where it was seen.
	latest     int64
	latestPath string
	// fine: some change time has a part below one second, so the volume does not round its times to seconds.
	fine bool
}

// ownTime is a directory's own change time, which moves when an entry is added, removed or renamed in it and when
// the directory itself is renamed.
type ownTime struct {
	changedAt int64
	volume    string
}

// facts are what a store learns about the stamps it is about to trust. Each volume is judged by itself: a result
// may depend on a disk that keeps nanoseconds and on one that keeps seconds.
type facts struct {
	mutex sync.Mutex
	// volumes are keyed by volumeKey.
	volumes map[string]*volumeFacts
	// untimed is a file without a change time; such a file system cannot show a change that keeps the other times.
	untimed string
	own     map[string]ownTime
}

func newFacts() *facts {
	return &facts{volumes: map[string]*volumeFacts{}, own: map[string]ownTime{}}
}

// volume is the facts of the volume that holds path, with the change time taken as a sign of how fine its clock is.
// The caller holds the mutex.
func (known *facts) volume(path string, device uint64, changedAt int64) *volumeFacts {
	key := volumeKey(path, device)
	volume := known.volumes[key]
	if volume == nil {
		volume = &volumeFacts{sample: path}
		known.volumes[key] = volume
	}
	if changedAt%int64(time.Second) != 0 {
		volume.fine = true
	}
	return volume
}

// time takes the change time of a stamped file or link.
func (known *facts) time(path string, device uint64, changedAt int64) {
	known.mutex.Lock()
	defer known.mutex.Unlock()
	if changedAt == 0 {
		if known.untimed == "" {
			known.untimed = path
		}
		return
	}
	if volume := known.volume(path, device, changedAt); changedAt > volume.latest {
		volume.latest, volume.latestPath = changedAt, path
	}
}

// directory takes the own change time of a directory with a record.
func (known *facts) directory(path string, device uint64, changedAt int64) {
	known.mutex.Lock()
	defer known.mutex.Unlock()
	known.volume(path, device, changedAt)
	known.own[path] = ownTime{changedAt: changedAt, volume: volumeKey(path, device)}
}

// trustedBefore is, per volume, the time from which a change is too close to the check's start for its stamp to
// be trusted; or an error for a volume whose stamps cannot be trusted at all.
func (known *facts) trustedBefore(started time.Time) (map[string]int64, error) {
	limits := make(map[string]int64, len(known.volumes))
	for key, volume := range known.volumes {
		if !trustedVolume(volume.sample) {
			return nil, fmt.Errorf("%s is on a volume whose time stamps cannot be trusted", volume.sample)
		}
		margin := freshMargin
		if !volume.fine {
			margin = coarseMargin
		}
		limits[key] = started.Add(-margin).UnixNano()
		if volume.latest >= limits[key] {
			return nil, fmt.Errorf("%s changed during the check or just before it", volume.latestPath)
		}
	}
	return limits, nil
}

// Each verifier owns a writer. The digest and encoding space can be reused
// across directories because Write does not retain the supplied bytes.
type directoryWriter struct {
	digest  hash.Hash
	scratch [stampSize]byte
}

func (writer *directoryWriter) writeKind(kind byte) {
	writer.scratch[0] = kind
	writer.digest.Write(writer.scratch[:1])
}

func (writer *directoryWriter) writeName(name string) {
	width := binary.PutUvarint(writer.scratch[:], uint64(len(name)))
	for {
		copied := copy(writer.scratch[width:], name)
		writer.digest.Write(writer.scratch[:width+copied])
		if copied == len(name) {
			return
		}
		name = name[copied:]
		width = 0
	}
}

func (writer *directoryWriter) writeStamp(value *stamp) {
	value.encodeInto(&writer.scratch)
	writer.digest.Write(writer.scratch[:])
}

func (source *disk) digestOf(record *directory, known *facts) ([32]byte, error) {
	writer := directoryWriter{digest: sha256.New()}
	return writer.digestOf(source, record, known)
}

// digestOf is the digest of what the record covers as the disk has it now. With known set it also reports the
// change times it relied on. errChanged, or any error of reading, means the record no longer holds.
func (writer *directoryWriter) digestOf(source *disk, record *directory, known *facts) ([32]byte, error) {
	var result [32]byte
	writer.digest.Reset()
	writer.writeKind(byte(record.depth))
	if record.depth == depthNames {
		for _, name := range record.names {
			entry, err := source.named(record.path, name)
			if err != nil {
				return result, err
			}
			if entry == nil {
				return result, errChanged
			}
			// The stored name tells a rename that only changes case.
			writer.writeName(name)
			writer.writeName(entry.name)
			writer.writeStamp(&entry.stamp)
			if known != nil && entry.stamp.kind != kindDirectory {
				known.time(filepath.Join(record.path, name), entry.stamp.device, entry.changedAt)
			}
		}
	} else if err := writer.digestListing(source, record, known); err != nil {
		return result, err
	}
	for _, name := range record.absent {
		entry, err := source.lookup(record.path, name)
		if err != nil {
			return result, err
		}
		if entry != nil {
			return result, errChanged
		}
	}
	if known != nil {
		changedAt, device, err := source.ownChange(record.path)
		if err != nil {
			return result, err
		}
		known.directory(record.path, device, changedAt)
	}
	copy(result[:], writer.digest.Sum(writer.scratch[:0]))
	return result, nil
}

func (writer *directoryWriter) digestListing(source *disk, record *directory, known *facts) error {
	list, err := source.list(record.path)
	if err != nil {
		return err
	}
	used := make(map[*node]struct{}, len(record.names))
	for _, name := range record.names {
		entry, err := list.find(name)
		if err != nil {
			return err
		}
		if entry == nil {
			return errChanged
		}
		used[entry] = struct{}{}
	}
	for _, entry := range list.nodes {
		_, stamped := used[entry]
		kind := entry.stamp.kind
		stamped = stamped || kind == kindLink || (record.depth == depthSwept && kind != kindDirectory)
		writer.writeName(entry.name)
		if !stamped {
			writer.writeKind(byte(kind))
			continue
		}
		if err := list.stamp(entry); err != nil {
			return err
		}
		writer.writeStamp(&entry.stamp)
		if known != nil && entry.stamp.kind != kindDirectory {
			known.time(filepath.Join(record.path, entry.name), entry.stamp.device, entry.changedAt)
		}
	}
	return nil
}

// stampDigest identifies a stamp where one is stored by itself.
func stampDigest(value *stamp) [32]byte {
	digest := sha256.New()
	value.write(digest)
	var result [32]byte
	digest.Sum(result[:0])
	return result
}

const (
	maxVerifyWorkers = 8
	maxQueryWorkers  = 8
)

// changed says what no longer matches the manifest, "" when everything does. It reads each directory once, in
// parallel, and asks each recorded query again.
func (entry *manifest) changed() (what string) {
	// A result that cannot be compared is not used, and the check runs.
	defer func() {
		if recovered := recover(); recovered != nil {
			what = fmt.Sprintf("nothing known, as the comparison failed (%v)", recovered)
		}
	}()
	var failed atomic.Pointer[string]
	fail := func(what string) { failed.CompareAndSwap(nil, &what) }
	var group parallel.Group
	group.Go(func() { entry.verifyQueries(fail, &failed) })
	source := newDisk()
	var next atomic.Int64
	for range min(maxVerifyWorkers, runtime.GOMAXPROCS(0), max(1, len(entry.directories))) {
		group.Go(func() {
			writer := directoryWriter{digest: sha256.New()}
			for failed.Load() == nil {
				index := int(next.Add(1)) - 1
				if index >= len(entry.directories) {
					return
				}
				record := &entry.directories[index]
				if digest, err := writer.digestOf(source, record, nil); err != nil || digest != record.digest {
					fail("the folder " + record.path)
				}
			}
		})
	}
	group.Wait()
	if what := failed.Load(); what != nil {
		return *what
	}
	for index := range entry.parsed {
		if !entry.parsed[index].unchanged(source) {
			return "the file " + entry.parsed[index].directory + "/" + entry.parsed[index].name
		}
	}
	return ""
}

// unchanged reports whether the file still has its stamp or, failing that, still parses to the same content.
func (file *parsedFile) unchanged(source *disk) bool {
	entry, err := source.named(file.directory, file.name)
	if err != nil || entry == nil {
		return false
	}
	if stampDigest(&entry.stamp) == file.stamp {
		return true
	}
	digester := observed.DigesterNamed(file.digester)
	if digester == nil {
		return false
	}
	content, ok := digester(file.directory+string(separator)+file.name, file.option)
	return ok && content == file.content
}

func (entry *manifest) verifyQueries(fail func(string), failed *atomic.Pointer[string]) {
	var group parallel.Group
	slots := make(chan struct{}, maxQueryWorkers)
	for index := range entry.queries {
		query := &entry.queries[index]
		runner := observed.RunnerNamed(query.Runner)
		if runner == nil {
			fail("a query of " + query.Runner)
			break
		}
		group.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if failed.Load() != nil {
				return
			}
			if answer := runner(query.Directory, query.Args, query.Options); answer.Failure != "" || answer.Digest() != query.Answer {
				fail("the answer of git " + query.Args[0] + " in " + query.Directory)
			}
		})
	}
	group.Wait()
}
