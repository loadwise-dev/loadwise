package replay

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/privatedir"
)

const (
	// maxEntryBytes is the largest result stored; a larger report is scanned again every time.
	maxEntryBytes = 64 << 20
	// maxStoreBytes is the most the stored results take together.
	maxStoreBytes = 256 << 20
	// The entry count follows the scan cache's rule (maxCacheEntries).
	defaultMaxEntries  = 20
	maximumMaxEntries  = 1000
	maxEntriesVariable = "LOADWISE_SCAN_CACHE_MAX_ENTRIES"
	// abandonedAfter is how old a temporary file is before a crashed store is assumed to have left it.
	abandonedAfter  = time.Hour
	privateFile     = 0o600
	temporarySuffix = ".tmp"
)

var (
	entryName     = regexp.MustCompile(`^[0-9a-f]{64}\.lwr$`)
	temporaryName = regexp.MustCompile(`^\.[0-9a-f]{64}\.lwr\.[0-9a-f]{16}\.tmp$`)
	wholeNumber   = regexp.MustCompile(`^\d+$`)
)

func entryFile(directory string, key [digestSize]byte) string {
	return filepath.Join(directory, hex.EncodeToString(key[:])+".lwr")
}

// load reads the entry of a key. Only a private regular file with one name is read (openTrusted), and it must carry
// its own key: an entry copied under another name is not that key's result.
func load(directory string, key [digestSize]byte) (*entry, error) {
	file, err := openTrusted(entryFile(directory, key))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size < int64(entryHeaderSize) || size > maxEntryBytes {
		return nil, errCorrupt
	}
	// The extra byte catches growth since Stat. Neither a partial entry nor a
	// prefix of a longer file should be replayed.
	content := make([]byte, size+1)
	count, err := file.ReadAt(content, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if int64(count) != size {
		return nil, errCorrupt
	}
	stored, err := decodeEntry(content[:count])
	if err != nil {
		return nil, err
	}
	if stored.key != key {
		return nil, errCorrupt
	}
	return stored, nil
}

// save writes an entry file under its key: to a private temporary file first, then renamed into place, so a reader
// sees the old entry or the new one and a crash leaves at worst a temporary file. Two checks storing the same key
// each write a whole entry, and the later rename wins.
func save(directory string, key [digestSize]byte, content []byte) error {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	target := entryFile(directory, key)
	temporary := filepath.Join(directory, "."+filepath.Base(target)+"."+hex.EncodeToString(random[:])+temporarySuffix)
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFile)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, target)
	}
	if err != nil {
		os.Remove(temporary)
	}
	return err
}

// maxEntries is how many results are kept.
func maxEntries() int {
	configured := os.Getenv(maxEntriesVariable)
	if !wholeNumber.MatchString(configured) {
		return defaultMaxEntries
	}
	limit, err := strconv.Atoi(configured)
	if err != nil || limit <= 0 {
		return defaultMaxEntries
	}
	return min(limit, maximumMaxEntries)
}

// evict removes the least recently used entries beyond the limits, never the one just written, and the temporary
// files of stores that crashed. Only files this package wrote are counted or removed: private regular files with an
// entry's name. A hit renews its entry's time.
func evict(directory string, kept string) {
	listed, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	type candidate struct {
		path string
		info os.FileInfo
	}
	var entries []candidate
	var total int64
	for _, item := range listed {
		temporary := temporaryName.MatchString(item.Name())
		if !temporary && !entryName.MatchString(item.Name()) {
			continue
		}
		path := filepath.Join(directory, item.Name())
		info, err := os.Lstat(path)
		if err != nil || !ownPrivateFile(info) {
			continue
		}
		if temporary {
			if time.Since(info.ModTime()) > abandonedAfter {
				os.Remove(path)
			}
		} else {
			entries = append(entries, candidate{path, info})
			total += info.Size()
		}
	}
	sort.Slice(entries, func(left, right int) bool { return entries[left].info.ModTime().Before(entries[right].info.ModTime()) })
	limit := maxEntries()
	for count := len(entries); len(entries) > 0 && (count > limit || total > maxStoreBytes); entries = entries[1:] {
		oldest := entries[0]
		if oldest.path == kept {
			continue
		}
		// Remove only the file that was counted, not one that took its name since.
		if current, err := os.Lstat(oldest.path); err == nil && os.SameFile(current, oldest.info) && os.Remove(oldest.path) == nil {
			count--
			total -= oldest.info.Size()
		}
	}
}

// prepare makes the store's folder and returns the folder to use, which only the user can write in: an entry
// decides what a check prints. On Windows that is a folder beside the store's when the store's own is open to
// another account (privatedir.Open). The folder is not held open: each entry is checked again as it is read.
func prepare(directory string) (string, error) {
	folder, err := privatedir.Open(directory)
	if err != nil {
		return "", err
	}
	folder.Close()
	return folder.Path, nil
}
