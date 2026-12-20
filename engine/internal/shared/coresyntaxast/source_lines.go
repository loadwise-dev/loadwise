// Port of lib/performance/analysis/source-lines.ts.
//
// TypeScript also ends a line at U+2028, U+2029 and a lone CR. Site fixes, finding ids, Git changed-line ranges and
// editors count only \n, so a finding is located by \n line starts to stay on the line they read.
package coresyntaxast

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// LineAndCharacter is a zero-based line and character, as ts.LineAndCharacter.
type LineAndCharacter struct {
	Line      int
	Character int
}

// hasOtherLineBreak is `/\r(?!\n)|[\u2028\u2029]/.test(text)`.
func hasOtherLineBreak(text string) bool {
	if strings.Contains(text, "\u2028") || strings.Contains(text, "\u2029") {
		return true
	}
	for offset := 0; ; {
		next := strings.IndexByte(text[offset:], '\r')
		if next < 0 {
			return false
		}
		offset += next + 1
		if offset >= len(text) || text[offset] != '\n' {
			return true
		}
	}
}

// NewlineLineAndCharacter is the zero-based line and character of position, counting only \n as a line break. The
// position is a byte offset and the character counts UTF-16 units, as everywhere in the engine's findings.
// TODO(F-scan-program): the TypeScript caches the line starts per source file in a WeakMap; this port has no context
// to key a cache on and recomputes them on every call.
func NewlineLineAndCharacter(sourceFile *ast.SourceFile, position int) LineAndCharacter {
	text := sourceFile.Text()
	if !hasOtherLineBreak(text) {
		line, character := tsx.ECMALineAndCharacter(sourceFile, position)
		return LineAndCharacter{Line: line, Character: character}
	}
	starts := tsx.NewlineStarts(text)
	line := tsx.LineIndex(starts, position)
	return LineAndCharacter{Line: line, Character: tsx.UTF16Len(text[starts[line]:position])}
}
