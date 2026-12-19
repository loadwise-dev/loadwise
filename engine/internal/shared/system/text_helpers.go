// Port of lib/shared/system/text-helpers.ts.
package system

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// ReadTextOrEmpty is the file's UTF-8 text, or an empty string when it cannot be read.
func ReadTextOrEmpty(fileSystem vfs.FS, file string) string {
	bytes, ok := rule.ReadFileBytes(fileSystem, file)
	if !ok {
		return ""
	}
	return decodeUTF8Lossy(bytes)
}

// PackageNameOf is the npm package an import specifier names: `@scope/name` or `name`, without any subpath.
func PackageNameOf(specifier string) string {
	parts := strings.Split(specifier, "/")
	first := parts[0]
	if !strings.HasPrefix(first, "@") {
		return first
	}
	// `${first}/${second}` with a missing second part reads "undefined".
	second := "undefined"
	if len(parts) > 1 {
		second = parts[1]
	}
	return first + "/" + second
}

// regExpMetacharacters is the character class of escapeRegExp, `[.*+?^${}()|[\]\\]`, spelled out.
const regExpMetacharacters = ".*+?^${}()|[]\\"

// EscapeRegExp is the text with every regular-expression metacharacter escaped, so it matches literally.
func EscapeRegExp(text string) string {
	var escaped strings.Builder
	for _, character := range text {
		if strings.ContainsRune(regExpMetacharacters, character) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(character)
	}
	return escaped.String()
}

var camelBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")

// SnakeCase is a camelCase name in snake_case: only lower-to-upper boundaries gain an underscore.
func SnakeCase(name string) string {
	spaced := camelBoundary.Replace(name, func(match *jsre.Match) string {
		before, _ := match.Group(1)
		after, _ := match.Group(2)
		return before + "_" + after
	})
	return jskit.ToLowerCase(spaced)
}

// QuoteIdentifier is a SQL identifier wrapped in `quote`, doubling any `quote` inside it.
func QuoteIdentifier(identifier string, quote string) string {
	return quote + strings.ReplaceAll(identifier, quote, quote+quote) + quote
}

// QuoteTable is a dotted SQL table name with each part quoted.
func QuoteTable(tableName string, quote string) string {
	parts := strings.Split(tableName, ".")
	for index, part := range parts {
		parts[index] = QuoteIdentifier(part, quote)
	}
	return strings.Join(parts, ".")
}

// SkipLineComment is the index of the newline that ends a SQL `--` comment starting at `index`, or the text length.
// Both are byte offsets, as everywhere in the engine.
func SkipLineComment(text string, index int) int {
	index = max(index, 0)
	if index > len(text) {
		return len(text)
	}
	newline := strings.IndexByte(text[index:], '\n')
	if newline == -1 {
		return len(text)
	}
	return index + newline
}
