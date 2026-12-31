package maintanalysis

import (
	"math/bits"
	"strings"
)

// TextMarks are the words that a source file's text contains. Most per-file checks first ask whether the text
// names what they look for; one pass over the text answers all of those questions.
type TextMarks uint64

const (
	MarkFileReader TextMarks = 1 << iota
	MarkQuotedFolder
	MarkStaticCall
	MarkThen
	MarkPromise
	MarkVar
	MarkArguments
	MarkCallbackModule
	MarkDeprecatedModule
	MarkDeprecatedMember
	MarkBuffer
	MarkEslint
	MarkOxlint
	MarkImport
	MarkTsDirective
	MarkFocusedTest
	MarkWideWord
	MarkUnknownOrAny
	MarkAs
)

// Has says whether the text contains any of the wanted words.
func (marks TextMarks) Has(wanted TextMarks) bool { return marks&wanted != 0 }

// markedWord is one text to find. accepts, when set, decides whether the occurrence text[start:end] counts.
type markedWord struct {
	text    string
	marks   TextMarks
	accepts func(text string, start, end int) bool
}

// wordFinder finds the words of a fixed list in one pass. leading[position][byte] has the bit of every word that
// can hold byte at that position, so the three table reads together rule out nearly every offset of a text.
type wordFinder struct {
	words   []markedWord
	leading [leadingBytes][256]uint64
}

const leadingBytes = 3

// markLeadingBytes marks every byte at a position past the word's end, where any byte may follow it.
func markLeadingBytes(table *[256]uint64, word string, position int, bit uint64) {
	for value := range 256 {
		if position >= len(word) || word[position] == byte(value) {
			table[value] |= bit
		}
	}
}

func newWordFinder(words []markedWord) *wordFinder {
	if len(words) > 64 {
		panic("a word finder holds at most 64 words")
	}
	finder := &wordFinder{words: words}
	for index, word := range words {
		if len(word.text) < 2 {
			panic("a marked word has at least two bytes")
		}
		for position := range leadingBytes {
			markLeadingBytes(&finder.leading[position], word.text, position, 1<<index)
		}
	}
	return finder
}

func (finder *wordFinder) find(text string) TextMarks {
	var found TextMarks
	missing := ^uint64(0) >> (64 - len(finder.words))
	first, second, third := &finder.leading[0], &finder.leading[1], &finder.leading[2]
	last := len(text) - leadingBytes
	for start := 0; start <= last; start++ {
		candidates := first[text[start]] & second[text[start+1]] & third[text[start+2]] & missing
		if candidates == 0 {
			continue
		}
		missing &^= finder.confirm(text, start, candidates, &found)
		if missing == 0 {
			return found
		}
	}
	// Only a word of two bytes still fits.
	if start := len(text) - 2; start >= 0 {
		finder.confirm(text, start, first[text[start]]&second[text[start+1]]&missing, &found)
	}
	return found
}

// confirm adds the marks of the candidates that do stand at start, and returns the words that need no more search.
func (finder *wordFinder) confirm(text string, start int, candidates uint64, found *TextMarks) uint64 {
	var settled uint64
	for ; candidates != 0; candidates &= candidates - 1 {
		index := bits.TrailingZeros64(candidates)
		word := &finder.words[index]
		if strings.HasPrefix(text[start:], word.text) && (word.accepts == nil || word.accepts(text, start, start+len(word.text))) {
			*found |= word.marks
			settled |= 1 << index
		}
	}
	return settled
}

// sourceMarks holds every word the per-file checks ask for. The names of file readers, focused tests and wide types
// count only as whole words, and the names of modules only inside quotes.
var sourceMarks = newWordFinder(append([]markedWord{
	{"readFile", MarkFileReader, readsFiles},
	{"readdir", MarkFileReader, readsFiles},
	{"existsSync", MarkFileReader, isWholeWord},
	{"createReadStream", MarkFileReader, isWholeWord},
	{"sendFile", MarkFileReader, isWholeWord},
	{"static", MarkFileReader, isWholeWord},
	{"static(", MarkStaticCall, nil},
	{"/'", MarkQuotedFolder, nil},
	{`/"`, MarkQuotedFolder, nil},
	{"/`", MarkQuotedFolder, nil},
	{"then", MarkThen, nil},
	{"Promise", MarkPromise, nil},
	{"var", MarkVar, nil},
	{"arguments", MarkArguments, nil},
	{"parse", MarkDeprecatedMember, nil},
	{"exists", MarkDeprecatedMember, nil},
	{"createCipher", MarkDeprecatedMember, nil},
	{"createDecipher", MarkDeprecatedMember, nil},
	{"rmdir", MarkDeprecatedMember, nil},
	{"Buffer", MarkBuffer, nil},
	{"eslint-", MarkEslint, nil},
	{"oxlint-", MarkOxlint, nil},
	{"import", MarkImport, nil},
	{"@ts-ignore", MarkTsDirective, nil},
	{"@ts-expect-error", MarkTsDirective, nil},
	{"@ts-nocheck", MarkTsDirective, nil},
	{"only", MarkFocusedTest, isWholeWord},
	{"fit", MarkFocusedTest, isWholeWord},
	{"fdescribe", MarkFocusedTest, isWholeWord},
	{"any", MarkWideWord | MarkUnknownOrAny, isWholeWord},
	{"Function", MarkWideWord, isWholeWord},
	{"Object", MarkWideWord, isWholeWord},
	{"unknown", MarkUnknownOrAny, isWholeWord},
	{"as", MarkAs, isWholeWord},
}, append(quotedModules(MarkCallbackModule, "fs", "dns", "crypto", "zlib"),
	quotedModules(MarkDeprecatedModule, "punycode", "domain")...)...))

// TextMarksOf reads the marks of a source text.
func TextMarksOf(text string) TextMarks { return sourceMarks.find(text) }

// isWordByte is `\w` without the u and i flags, which is ASCII only.
func isWordByte(character byte) bool {
	return character == '_' || character >= '0' && character <= '9' || character|0x20 >= 'a' && character|0x20 <= 'z'
}

func isWholeWord(text string, start, end int) bool {
	return (start == 0 || !isWordByte(text[start-1])) && (end == len(text) || !isWordByte(text[end]))
}

// readsFiles also takes the synchronous twin of a reader.
func readsFiles(text string, start, end int) bool {
	if strings.HasPrefix(text[end:], "Sync") {
		end += len("Sync")
	}
	return isWholeWord(text, start, end)
}

func isQuote(character byte) bool { return character == '\'' || character == '"' || character == '`' }

// quotedModules are the module names in quotes, with or without the `node:` scheme. The quotes need not match.
func quotedModules(marks TextMarks, names ...string) []markedWord {
	words := []markedWord{}
	opensModule := func(text string, start, _ int) bool {
		before := strings.TrimSuffix(text[:start], "node:")
		return before != "" && isQuote(before[len(before)-1])
	}
	for _, name := range names {
		for _, quote := range []string{"'", `"`, "`"} {
			words = append(words, markedWord{name + quote, marks, opensModule})
		}
	}
	return words
}
