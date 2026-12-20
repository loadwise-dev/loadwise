// Port of lib/maintainability/analysis/source-facts.ts.
package maintanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// What later steps need to know about a source file's text, gathered while the scan already holds
// it so that they do not read the same file from disk again.
const (
	MaxConsumerBytes    = 1024 * 1024
	PlaceholderMaxBytes = 1024
)

// isIdentifierCharacter is one character of /[\w$\u0080-\uffff]/: an ASCII word character, `$`, or any code unit from
// U+0080 up (a code point above U+FFFF is two such units in JavaScript, so it counts too).
func isIdentifierCharacter(character rune) bool {
	return character >= 0x80 || character == '$' || character == '_' ||
		(character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
		(character >= '0' && character <= '9')
}

// IdentifierIndexOf: a name made only of identifier characters can occur in a text only inside one maximal run of
// them, so searching the distinct runs finds exactly the names a search of the text finds.
func IdentifierIndexOf(text string) string {
	runs := jskit.NewSet[string]()
	runStart := -1
	for offset, character := range text {
		if isIdentifierCharacter(character) {
			if runStart < 0 {
				runStart = offset
			}
		} else if runStart >= 0 {
			runs.Add(text[runStart:offset])
			runStart = -1
		}
	}
	if runStart >= 0 {
		runs.Add(text[runStart:])
	}
	return strings.Join(runs.Values(), "\n")
}

// canUseIndex: an index is only exact for plain names; anything else is searched in the full text.
func canUseIndex(name string) bool {
	if name == "" {
		return false
	}
	for _, character := range name {
		if !isIdentifierCharacter(character) {
			return false
		}
	}
	return true
}

type DiskFacts struct {
	Size  int
	Utf16 bool
}

type SourceFactsOptions struct {
	IndexIdentifiers bool
}

type SourceFactsResult struct {
	Placeholder    bool
	RuntimeFolders []string
	// IdentifierIndex is nil when the TS result has no identifierIndex key.
	IdentifierIndex *string
}

// SourceFacts: `size` is the file's size in bytes. UTF-16 files are decoded differently by later readers, so
// they get no index.
func SourceFacts(source *ast.SourceFile, text string, diskFacts DiskFacts, options SourceFactsOptions) SourceFactsResult {
	result := SourceFactsResult{
		Placeholder:    diskFacts.Size <= PlaceholderMaxBytes && len(tsx.Statements(source.AsNode())) == 0,
		RuntimeFolders: []string{},
	}
	if diskFacts.Size > 0 && diskFacts.Size <= MaxConsumerBytes {
		result.RuntimeFolders = append(result.RuntimeFolders, RuntimeDirectories(text).Values()...)
	}
	if options.IndexIdentifiers && !diskFacts.Utf16 {
		index := IdentifierIndexOf(text)
		result.IdentifierIndex = &index
	}
	return result
}

// IsPrivateManifest: an unreadable or malformed manifest says nothing about publishing, so the package counts as
// public. It reads the manifest through fileSystem (the TS parseJsonFile reads the file system).
func IsPrivateManifest(fileSystem vfs.FS, manifest string) bool {
	parsed, err := system.ParseJsonFile(fileSystem, manifest)
	if err != nil {
		return false
	}
	// A top-level value that is not an object has no `private` of true (null throws in JS, which the catch turns into false).
	object, isObject := parsed.(map[string]any)
	return isObject && object["private"] == true
}
