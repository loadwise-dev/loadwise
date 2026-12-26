package files

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// gitRunner and indexDigester name this package's git queries and its index reader in a check's record of what it
// read (internal/observed), so that internal/replay can ask git again and compare.
const (
	gitRunner     = "plan/files"
	indexDigester = "git-index"
)

func init() {
	observed.RegisterRunner(gitRunner, func(directory string, args []string, options string) observed.Answer {
		limit, err := strconv.Atoi(options)
		if err != nil {
			return observed.Answer{Status: -1, Failure: "unknown options"}
		}
		return gitAnswer(spawnGit(directory, args, limit))
	})
	observed.RegisterDigester(indexDigester, func(path string, option string) ([32]byte, bool) {
		hashSize, err := strconv.Atoi(option)
		if err != nil {
			return [32]byte{}, false
		}
		entries, ok := parseIndex(path, hashSize)
		return indexDigest(entries), ok
	})
	observed.RegisterModel(listingModel)
}

// listingModel answers Git's listing of the tracked and untracked files of a folder (listingArguments) the way this
// package's inventory does: from the index and a walk of the folder. Other code of a check has Git make that
// listing itself, which reads the whole working tree; a stored result then depends on what this model read, once
// its answer has been compared with Git's.
func listingModel(directory string, args []string) (observed.Answer, bool) {
	if !sameListing(args) {
		return observed.Answer{}, false
	}
	result, ok := nativeListing(directory, NewWorkingTree())
	return gitAnswer(result), ok
}

// sameListing reports whether the arguments are listingArguments with the options in any order.
func sameListing(args []string) bool {
	if len(args) != len(listingArguments) || args[0] != listingArguments[0] {
		return false
	}
	options := len(args) - len(listingPathspec)
	if !slices.Equal(args[options:], listingPathspec) {
		return false
	}
	return slices.Equal(slices.Sorted(slices.Values(args[1:options])), slices.Sorted(slices.Values(listingArguments[1:options])))
}

// listingPathspec ends listingArguments: the folder itself.
var listingPathspec = []string{"--", "."}

// runGit is spawnGit, recording the answer.
func runGit(directory string, args []string, limit int) gitResult {
	observed.Asking(gitRunner, directory, args, strconv.Itoa(limit))
	result := spawnGit(directory, args, limit)
	observed.Asked(gitRunner, directory, args, strconv.Itoa(limit), gitAnswer(result))
	return result
}

func gitAnswer(result gitResult) observed.Answer {
	answer := observed.Answer{Status: result.status, Stdout: result.stdout, Stderr: result.stderr}
	if result.err != nil && !result.notFound {
		answer.Failure = result.err.Error()
	}
	return answer
}

// readIndex is parseIndex, recording that the check used the index only through its entries: Git rewrites the file
// to refresh its cached file times without changing any entry.
func readIndex(path string, hashSize int) ([]indexEntry, bool) {
	observed.ParsedBy(path, indexDigester, strconv.Itoa(hashSize))
	return parseIndex(path, hashSize)
}

// indexDigest covers every field of every entry, which is all the inventory reads of the index.
func indexDigest(entries []indexEntry) [32]byte {
	hash := sha256.New()
	var number [8]byte
	for _, entry := range entries {
		binary.LittleEndian.PutUint64(number[:], uint64(len(entry.name)))
		hash.Write(number[:])
		hash.Write([]byte(entry.name))
		flags := uint32(entry.stage)
		if entry.skipWorktree {
			flags |= 1 << 8
		}
		if entry.assumeValid {
			flags |= 1 << 9
		}
		binary.LittleEndian.PutUint32(number[:4], entry.mode)
		binary.LittleEndian.PutUint32(number[4:], flags)
		hash.Write(number[:])
		hash.Write([]byte{byte(len(entry.object))})
		hash.Write(entry.object)
	}
	var digest [32]byte
	hash.Sum(digest[:0])
	return digest
}
