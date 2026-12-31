package tui

// The source around a finding that has no fix diff, read once per file and kept within limits.

import (
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	maxCachedSourceFiles = 100
	maxCachedSourceChars = 4 * 1024 * 1024
	maxCachedSourceLines = 100_000
	snippetContext       = 2
)

type sourceFile struct {
	name   string
	lines  []string
	length int
}

type sourceSnippets struct {
	// files are ordered from the least to the most recently read.
	files        []sourceFile
	chars, lines int
	selected     *Finding
	snippet      []string
}

func (cache *sourceSnippets) readLines(name string) ([]string, bool) {
	if index := slices.IndexFunc(cache.files, func(file sourceFile) bool { return file.name == name }); index >= 0 {
		file := cache.files[index]
		cache.files = append(slices.Delete(cache.files, index, index+1), file)
		return file.lines, true
	}
	content, err := observed.ReadFile(name)
	if err != nil {
		return nil, false
	}
	decoded := system.DecodeUTF8(content)
	chars := length(decoded)
	lines := lineBreak.Split(decoded)
	if chars > maxCachedSourceChars || len(lines) > maxCachedSourceLines {
		return lines, true
	}
	cache.chars += chars
	cache.lines += len(lines)
	cache.files = append(cache.files, sourceFile{name: name, lines: lines, length: chars})
	for len(cache.files) > maxCachedSourceFiles || cache.chars > maxCachedSourceChars ||
		cache.lines > maxCachedSourceLines {
		cache.chars -= cache.files[0].length
		cache.lines -= len(cache.files[0].lines)
		cache.files = slices.Delete(cache.files, 0, 1)
	}
	return lines, true
}

func (cache *sourceSnippets) get(finding *Finding) []string {
	if cache.selected != finding {
		cache.selected = finding
		cache.snippet = cache.read(finding)
	}
	return cache.snippet
}

func (cache *sourceSnippets) read(finding *Finding) []string {
	if finding.AbsPath == "" || finding.Line == nil || *finding.Line < 1 {
		return nil
	}
	lines, ok := cache.readLines(finding.AbsPath)
	line := *finding.Line
	start := max(1, line-snippetContext)
	end := min(float64(len(lines)), line+snippetContext)
	if !ok || start > end {
		return nil
	}
	width := len(formatNumber(end))
	snippet := []string{}
	for number := start; number <= end; number++ {
		marker := " "
		if number == line {
			marker = "▶"
		}
		text := ""
		if index := int(number) - 1; number == float64(int(number)) && index < len(lines) {
			text = lines[index]
		}
		label := formatNumber(number)
		if number != float64(int(number)) {
			label = strconv.FormatFloat(number, 'f', -1, 64)
		}
		snippet = append(snippet, marker+" "+spaces(width-len(label))+label+" │ "+text)
	}
	return snippet
}

func (cache *sourceSnippets) clear() { *cache = sourceSnippets{} }
