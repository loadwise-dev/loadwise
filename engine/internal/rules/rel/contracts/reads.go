// The reads of base and working-tree files that the DTO, tRPC and Protobuf comparisons share.
package contracts

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	batchReadChunk = 64
	// cached contents are bounded as cacheContractReads bounds them.
	maxCachedBytes = 16 * 1024 * 1024
	maxCachedFiles = 256
)

type cachedRead struct {
	text     string
	readable bool
}

type readCache struct {
	entries map[string]cachedRead
	bytes   int
}

func (c *readCache) add(key string, read cachedRead) {
	if len(c.entries) >= maxCachedFiles || c.bytes+len(read.text) > maxCachedBytes {
		return
	}
	if c.entries == nil {
		c.entries = map[string]cachedRead{}
	}
	c.entries[key] = read
	c.bytes += len(read.text)
}

// cachedSide is readSide with the results kept, since routers and Protobuf files import the same modules often.
func (run *comparisonRun) cachedSide(side string, file string) (string, bool) {
	key := side + "\x00" + file
	if saved, ok := run.cache.entries[key]; ok {
		return saved.text, saved.readable
	}
	text, readable := run.readSide(side, file)
	run.cache.add(key, cachedRead{text: text, readable: readable})
	return text, readable
}

func (run *comparisonRun) remember(file string, text string, readable bool) {
	if _, ok := run.cache.entries["old\x00"+file]; !ok {
		run.cache.add("old\x00"+file, cachedRead{text: text, readable: readable})
	}
}

// readManyAtBase visits the base version of each file, with one `git cat-file --batch` for a chunk of them: a git
// process per file dominates large projects.
func (run *comparisonRun) readManyAtBase(files []string, visit func(file string, text string, readable bool)) {
	for start := 0; start < len(files); start += batchReadChunk {
		chunk := files[start:min(start+batchReadChunk, len(files))]
		texts := run.batchBlobTexts(chunk)
		for _, file := range chunk {
			read, ok := texts[file]
			if !ok {
				read.text, read.readable = run.readAtBase(file)
			}
			visit(file, read.text, read.readable)
		}
	}
}

// batchBlobTexts holds the files the batch can stand in for `git show` on; the others are read one by one.
func (run *comparisonRun) batchBlobTexts(files []string) map[string]cachedRead {
	var input strings.Builder
	var requested []string
	for _, file := range files {
		if !strings.ContainsAny(file, "\r\n") {
			requested = append(requested, file)
			input.WriteString(run.base + ":./" + file + "\n")
		}
	}
	if len(requested) == 0 {
		return nil
	}
	limit, request := gitOutputLimit, input.String()
	result := system.RunGit(run.directory, []string{"cat-file", "--batch"}, system.GitRunOptions{UseCwd: true, MaxBuffer: &limit, Input: &request})
	// The sizes count bytes of the objects, so an output whose bytes were replaced cannot be split.
	if !result.OK || strings.ContainsRune(result.Stdout, utf8.RuneError) {
		return nil
	}
	texts := map[string]cachedRead{}
	output := result.Stdout
	for _, file := range requested {
		header, rest, found := strings.Cut(output, "\n")
		if !found {
			return nil
		}
		output = rest
		fields := strings.Split(header, " ")
		size, err := strconv.Atoi(fields[len(fields)-1])
		if len(fields) != 3 || err != nil {
			if strings.HasSuffix(header, " missing") {
				texts[file] = cachedRead{}
			}
			continue
		}
		if size < 0 || size >= len(output) {
			return nil
		}
		if fields[1] == "blob" {
			texts[file] = cachedRead{text: output[:size], readable: true}
		}
		output = output[size+1:]
	}
	return texts
}
