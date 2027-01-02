//go:build windows || linux || darwin

package replay

import (
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestDirectoryWriterMatchesStoredFormat(t *testing.T) {
	folder := t.TempDir()
	long := strings.Repeat("東京", 25) + ".ts"
	if err := os.Mkdir(filepath.Join(folder, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, long), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := newDisk()
	file, err := source.named(folder, long)
	if err != nil || file == nil {
		t.Fatalf("cannot read file stamp: %v", err)
	}

	// Construct the original byte stream independently of the writer, including
	// the repeated lookup name and an unstamped directory sorted before the file.
	for _, mode := range []depth{depthNames, depthListed, depthSwept} {
		record := directory{path: folder, depth: mode}
		digest := sha256.New()
		digest.Write([]byte{byte(mode)})
		name := func(value string) {
			digest.Write(binary.AppendUvarint(nil, uint64(len(value))))
			digest.Write([]byte(value))
		}
		if mode == depthNames {
			// The requested spelling precedes the stored name on disk.
			// Identical spellings would also pass with the pair reversed.
			requested := long
			if runtime.GOOS == "windows" {
				requested = strings.ToUpper(long)
			}
			record.names = []string{requested}
			name(requested)
		} else {
			name("child")
			digest.Write([]byte{byte(kindDirectory)})
		}
		name(long)
		if mode == depthListed {
			digest.Write([]byte{byte(kindFile)})
		} else {
			file.stamp.write(digest)
		}
		copy(record.digest[:], digest.Sum(nil))
		checkWriterReset(t, record, long)
	}
}

func checkWriterReset(t *testing.T, record directory, existing string) {
	t.Helper()
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			source := newDisk()
			writer := directoryWriter{digest: sha256.New()}
			for range 2 {
				failed := record
				failed.absent = []string{existing}
				if got, err := writer.digestOf(source, &failed, nil); err != errChanged || got != ([32]byte{}) {
					t.Errorf("depth %d after invalid absence: got %x, %v", record.depth, got, err)
				}
				if got, err := writer.digestOf(source, &record, nil); err != nil || got != record.digest {
					t.Errorf("depth %d after reset: got %x, %v, want %x", record.depth, got, err, record.digest)
				}
			}
		})
	}
	workers.Wait()
}
