// Port of lib/security/files/dockerfile-dynamic-base.ts.
package filesci

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// The earlier stages a `FROM` with build-argument expansion (`FROM release-${SCOPE}`) can select.
var argumentReference = jsre.MustCompile(`\$\{([A-Za-z_]\w*)(?::?[-+][^}]*)?\}|\$([A-Za-z_]\w*)`, "g")
var keyValuePair = jsre.MustCompile(`(?<![\w.])([A-Za-z_]\w*)=("[^"]*"|'[^']*'|\S*)`, "g")
var quotedDefault = jsre.MustCompile(`^(["'])(.*)\1$`, "")

// ArgumentInstruction is the ArgumentInstruction interface of the TS file.
type ArgumentInstruction struct {
	Line int
	Name string
	Args string
}

// ArgumentDefaults is argumentDefaults: the default of each ARG declared before `line`; a later declaration replaces
// an earlier one.
func ArgumentDefaults(instructions []ArgumentInstruction, line int) *jskit.Map[string, string] {
	defaults := jskit.NewMap[string, string]()
	for _, instruction := range instructions {
		if instruction.Line >= line || instruction.Name != "ARG" {
			continue
		}
		for _, match := range keyValuePair.All(instruction.Args) {
			key, _ := match.Group(1)
			value, _ := match.Group(2)
			defaults.Set(key, quotedDefault.Replace(value, func(unquoted *jsre.Match) string {
				inner, _ := unquoted.Group(2)
				return inner
			}))
		}
	}
	return defaults
}

// anyText is `.+` with the characters JavaScript's `.` matches.
const anyText = `[^\n\r\x{2028}\x{2029}]+`

// CandidateBaseStages is candidateBaseStages: arguments with a default are replaced by it; each remaining one matches
// any text. A name made only of unresolved arguments says nothing about which stage it selects, so it matches none.
// `alias` reads the `alias` member of a stage (nil is `undefined`).
func CandidateBaseStages[Stage any](image string, stages []Stage, defaults *jskit.Map[string, string], alias func(stage Stage) *string) []Stage {
	if !strings.Contains(image, "$") {
		return []Stage{}
	}
	var parts strings.Builder
	lastIndex := 0
	var literal strings.Builder
	for _, reference := range argumentReference.All(image) {
		before := image[lastIndex:reference.Index]
		name, found := reference.Group(1)
		if !found {
			name, _ = reference.Group(2)
		}
		resolved, hasDefault := defaults.Get(name)
		literal.WriteString(before)
		if hasDefault {
			literal.WriteString(resolved)
		}
		parts.WriteString(regexp.QuoteMeta(before))
		if hasDefault {
			parts.WriteString(regexp.QuoteMeta(resolved))
		} else {
			parts.WriteString(anyText)
		}
		lastIndex = reference.Index + len(reference.Groups[0])
	}
	rest := image[lastIndex:]
	literal.WriteString(rest)
	parts.WriteString(regexp.QuoteMeta(rest))
	if literal.Len() == 0 {
		return []Stage{}
	}
	matching := []Stage{}
	// The name comes from the scanned file. Go's regexp matches in linear time; the backtracking engine of jsre never
	// finishes a few unresolved arguments in a row against a long alias. The pattern is literals and anyText only, which
	// both read alike.
	matcher, err := regexp.Compile("(?i)^" + parts.String() + "$")
	if err != nil {
		return matching
	}
	for _, candidate := range stages {
		candidateAlias := alias(candidate)
		if candidateAlias != nil && matcher.MatchString(*candidateAlias) {
			matching = append(matching, candidate)
		}
	}
	return matching
}
