// Port of the fix builder from lib/security/exposure/cors-origin-regex.ts.
package secexposure

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const corsOriginRegexFixNote = "Anchors the host so only the listed domain and its subdomains match, and escapes its dots. Check that every origin you serve still matches, including ports."

var (
	corsHostPattern        = jsre.MustCompile(`(?<![a-z0-9-])(?<![a-z0-9-](?:\\\.|\[\.\]|\.))(?:[a-z0-9-]+(?:\\\.|\[\.\]|\.(?![*+?{])))+[a-z][a-z0-9-]*`, "gi")
	corsPortSuffixPattern  = jsre.MustCompile(`^(?:[():?]|\\d|\[0-9\]|[+*]|\{\d+(?:,\d*)?\}|\\\/|\\:)*$`, "")
	corsBoundaryBeforeHost = jsre.MustCompile(`(?:\^|\\\/\\\/|\/\/|\\\.|\[\.\]|(?:\\\.|\[\.\])\)\+?)$`, "")
	corsOptionalSubdomain  = jsre.MustCompile(`\([^()]*(?:\\\.|\[\.\])\)[?*]$`, "")
	corsUnescapedDot       = jsre.MustCompile(`(?:^|[^\\])\.(?![*+?{])`, "")
	corsUnescapedDotGlobal = jsre.MustCompile(`(^|[^\\])\.(?![*+?{])`, "g")
)

func topLevelBranches(pattern string) []string {
	var branches []string
	depth := 0
	inClass := false
	start := 0
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		if ch == '\\' {
			i++
		} else if inClass {
			inClass = ch != ']'
		} else if ch == '[' {
			inClass = true
		} else if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
		} else if ch == '|' && depth == 0 {
			branches = append(branches, pattern[start:i])
			start = i + 1
		}
	}
	branches = append(branches, pattern[start:])
	return branches
}

type corsBranchFlaws struct {
	dots       bool
	start      bool
	end        bool
	endFixable bool
}

func hostsOfBranch(branch string) []*jsre.Match {
	var out []*jsre.Match
	for _, m := range corsHostPattern.All(branch) {
		if m.Index > 0 && branch[m.Index-1] == '\\' {
			continue
		}
		out = append(out, m)
	}
	return out
}

func branchFlaws(branch string) (corsBranchFlaws, bool) {
	hosts := hostsOfBranch(branch)
	if len(hosts) == 0 {
		return corsBranchFlaws{}, false
	}
	first := hosts[0]
	last := hosts[len(hosts)-1]
	prefix := branch[:first.Index]
	suffix := branch[last.End():]
	anchoredEnd := strings.HasSuffix(suffix, "$") && corsPortSuffixPattern.Test(suffix[:len(suffix)-1])
	dots := false
	for _, h := range hosts {
		if corsUnescapedDot.Test(h.Groups[0]) {
			dots = true
			break
		}
	}
	prefixWithoutSub := corsOptionalSubdomain.Replace(prefix, func(*jsre.Match) string { return "" })
	return corsBranchFlaws{
		dots:       dots,
		start:      !corsBoundaryBeforeHost.Test(prefixWithoutSub),
		end:        !anchoredEnd,
		endFixable: !strings.HasSuffix(suffix, "$") && corsPortSuffixPattern.Test(suffix),
	}, true
}

func fixedRegexLiteral(literalText string) (string, bool) {
	closing := strings.LastIndexByte(literalText, '/')
	if closing <= 0 {
		return "", false
	}
	pattern := literalText[1:closing]
	flags := literalText[closing+1:]
	branches := topLevelBranches(pattern)
	if len(branches) != 1 {
		return "", false
	}
	flaws, ok := branchFlaws(branches[0])
	if !ok || flaws.start || (flaws.end && !flaws.endFixable) {
		return "", false
	}
	escaped := corsHostPattern.Replace(pattern, func(m *jsre.Match) string {
		if m.Index > 0 && pattern[m.Index-1] == '\\' {
			return m.Groups[0]
		}
		return corsUnescapedDotGlobal.Replace(m.Groups[0], func(d *jsre.Match) string {
			return d.Groups[1] + `\.`
		})
	})
	anchored := escaped
	if flaws.end {
		anchored += "$"
	}
	if anchored == pattern {
		return "", false
	}
	return "/" + anchored + "/" + flags, true
}

func corsOriginRegexFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := fixkit.TextOf(source, input.Node)
	if !strings.HasPrefix(text, "/") {
		return nil
	}
	fixed, ok := fixedRegexLiteral(text)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   fixkit.Start(source, input.Node),
			End:     input.Node.End(),
			NewText: fixed,
		}},
		Note:           corsOriginRegexFixNote,
		RequiresReview: true,
	}
}
