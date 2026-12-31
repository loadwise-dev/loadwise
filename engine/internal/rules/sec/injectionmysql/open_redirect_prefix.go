package injectionmysql

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The literal text an anchored pattern starts with: ordinary URL characters, or an escaped punctuation mark.
var patternLiteral = jsre.MustCompile(`^(?:[\w/:%=&~-]|\\[/.\-:?&=#+])`, "")

// A required character that is a letter, digit, `_` or `-`: `[a-z]`, `[\w-]`, `\w` or `\d`.
var patternWordCharacter = jsre.MustCompile(`^(?:\[(?:[a-z]-[a-z]|[A-Z]-[A-Z]|\d-\d|\\[wd]|\w)+-?\]|\\[wd])(?![*?{])`, "")

const optionalQuantifiers = "*?{"

// fixedPatternPrefix is text every match of `/^.../` starts with, "" when none is certain. A word character the
// pattern requires after it is written as `a`, since it cannot start or change a host after a slash.
func fixedPatternPrefix(literal string) string {
	end := strings.LastIndex(literal, "/")
	source, flags := literal[1:end], literal[end+1:]
	// `m` lets `^` match after a line break, and an alternative may have no prefix at all.
	if !strings.HasPrefix(source, "^") || strings.Contains(flags, "m") || strings.Contains(source, "|") {
		return ""
	}
	rest := source[1:]
	var prefix strings.Builder
	for {
		match := patternLiteral.Exec(rest)
		if match == nil {
			break
		}
		text, _ := match.Group(0)
		rest = rest[len(text):]
		if rest != "" && strings.Contains(optionalQuantifiers, rest[:1]) {
			return prefix.String()
		}
		prefix.WriteString(strings.TrimPrefix(text, `\`))
	}
	if patternWordCharacter.Test(rest) {
		prefix.WriteByte('a')
	}
	return prefix.String()
}

// hasFixedPrefixGuard reports a check before the redirect that the target starts with text that already fixes its
// site: `next.startsWith('https://app.example.com/')`, `next.startsWith('/account')` or
// `/^https:\/\/app\.example\.com\//.test(next)`. `/` alone, or a host without the slash after it, fixes nothing.
func hasFixedPrefixGuard(sink *ast.Node, target *ast.Node, context *model.SecurityRuleContext) bool {
	value := secmisc.StableIdentifier(target, sink, context.Checker, false)
	if value == nil {
		return false
	}
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		if !truth {
			return false
		}
		prefix := ""
		if found := secmisc.RequestTargetHelpersMethodCall(condition, "startsWith"); found != nil {
			literal := strip(astkit.Argument(found.Call, 0))
			if ast.IsStringLiteralLike(literal) && secmisc.SameValue(found.Receiver, value, context.Checker) {
				prefix = literal.Text()
			}
		} else if found := secmisc.RequestTargetHelpersMethodCall(condition, "test"); found != nil {
			pattern := strip(tsx.Unreparse(found.Receiver))
			if ast.IsRegularExpressionLiteral(pattern) && secmisc.SameValue(astkit.Argument(found.Call, 0), value, context.Checker) {
				prefix = fixedPatternPrefix(pattern.Text())
			}
		}
		return prefix != "" && taintpath.FixesUrlHost(prefix)
	})
}
