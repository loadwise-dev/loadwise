package coresyntaxast

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// MemberAliasMatcher reports whether a text declares `const g = require('./x').name` or `const g = api['name']`: a
// declaration whose initializer reads the name as a member, not as a call, before the next semicolon. Declarations,
// member reads and semicolons are each found in one forward pass. A single lazy pattern scanned from every
// declaration to the next semicolon instead, which is quadratic in code written without semicolons.
func MemberAliasMatcher(name string) func(text string) bool {
	escaped := system.EscapeRegExp(name)
	declarationSource := "(?:const|let|var)\\s+(?!" + escaped + "\\s*=)[A-Za-z_$][\\w$]*\\s*="
	memberSource := "(?:\\.\\s*" + escaped + "|\\[\\s*['\"`]" + escaped + "['\"`]\\s*\\])(?![\\w$]|\\s*\\()"
	declarationPattern := jsre.MustCompile(declarationSource, "g")
	memberPattern := jsre.MustCompile(memberSource, "g")
	return func(text string) bool {
		member := memberPattern.Exec(text)
		if member == nil {
			return false
		}
		input := jsre.NewInput(text)
		declaration := declarationPattern.ExecInput(input, 0)
		nextSemicolon := strings.IndexByte(text, ';')
		latestSemicolon := -1
		for ; member != nil; member = memberPattern.ExecInput(input, member.Index+1) {
			for nextSemicolon != -1 && nextSemicolon < member.Index {
				latestSemicolon = nextSemicolon
				next := strings.IndexByte(text[nextSemicolon+1:], ';')
				if next == -1 {
					nextSemicolon = -1
				} else {
					nextSemicolon += 1 + next
				}
			}
			// A newline can continue an initializer. Callers must conservatively reject possible renames.
			for declaration != nil && declaration.End() <= latestSemicolon {
				declaration = declarationPattern.ExecInput(input, declaration.End())
			}
			if declaration == nil {
				return false
			}
			if declaration.End() <= member.Index {
				return true
			}
			// A name such as `'a.a'` can start another read inside this one.
		}
		return false
	}
}
