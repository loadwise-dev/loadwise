package smallfixes

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

var (
	explicitRootRe    = jsre.MustCompile(`^(\s*USER[ \t]+)((?:root|0)(?::[a-z0-9_.-]+)?)[ \t]*\r?$`, "i")
	addRemoteUrlRe    = jsre.MustCompile(`^\s*ADD\s+(https?:\/\/\S+)\s+(\S+)\s*$`, "i")
	badDestinationRe  = jsre.MustCompile(`(?:^|\/)\.{0,2}$`, "")
	dockerMetaCharRe  = jsre.MustCompile("['\"$`\\\\]", "")
	trailingCrRe      = jsre.MustCompile(`\r$`, "")
	dockerLineBreakRe = jsre.MustCompile(`\r?\n`, "")
	heredocCommandRe  = jsre.MustCompile(`^(?:COPY|ADD|RUN)\s`, "i")
	shellWordRe       = jsre.MustCompile(`(?:[^\s"'\\]|\\.|"(?:[^"\\]|\\.)*"|'[^']*')+`, "g")
	bareHeredocRe     = jsre.MustCompile(`^\d*<<$`, "")
	heredocMarkerRe   = jsre.MustCompile(`^\d*<<(-?)([^<]+)$`, "")
	heredocNameRe     = jsre.MustCompile(`'([^']*)'|"((?:[^"\\]|\\.)*)"|\\(.)`, "g")
	heredocEscapeRe   = jsre.MustCompile(`\\(["\\$])`, "g")
	directiveLineRe   = jsre.MustCompile(`^#\s*(syntax|escape|check)\s*=\s*(\S.*)$`, "i")
	instructionWordRe = jsre.MustCompile(`^\w+`, "")
	numericUserRe     = jsre.MustCompile(`^[1-9]\d*(?::(?:0|[1-9]\d*))?$`, "")
	dockerfileNonExec = jskit.NewSet("CMD", "ENTRYPOINT", "LABEL", "EXPOSE", "HEALTHCHECK", "STOPSIGNAL")
)

// dockerInstruction is one instruction of dockerfile.ts logicalInstructions, without its heredoc body lines.
type dockerInstruction struct {
	line int
	name string
	args string
}

type heredocDelimiter struct {
	name      string
	stripTabs bool
}

// heredocDelimiters is dockerfile.ts heredocDelimiters: the words that end the heredocs an instruction opens.
func heredocDelimiters(instruction dockerInstruction) []heredocDelimiter {
	if !strings.Contains(instruction.args, "<<") {
		return nil
	}
	command := instruction.name + " " + instruction.args
	if instruction.name == "ONBUILD" {
		command = instruction.args
	}
	if !heredocCommandRe.Test(command) {
		return nil
	}
	var delimiters []heredocDelimiter
	// Inspect whole shell words: a quoted or escaped "<<EOF" argument is literal text.
	words := shellWordRe.All(command)
	for position := 0; position < len(words); position++ {
		token := words[position].Groups[0]
		// BuildKit also joins a bare << operator with the following delimiter word.
		if bareHeredocRe.Test(token) && position+1 < len(words) {
			position++
			token += words[position].Groups[0]
		}
		marker := heredocMarkerRe.Exec(token)
		if marker == nil {
			continue
		}
		name := heredocNameRe.Replace(marker.Groups[2], func(match *jsre.Match) string {
			if single, ok := match.Group(1); ok {
				return single
			}
			if double, ok := match.Group(2); ok {
				return heredocEscapeRe.Replace(double, func(escaped *jsre.Match) string { return escaped.Groups[1] })
			}
			escaped, _ := match.Group(3)
			return escaped
		})
		delimiters = append(delimiters, heredocDelimiter{name: name, stripTabs: marker.Groups[1] == "-"})
	}
	return delimiters
}

// logicalInstructions is dockerfile.ts logicalInstructions.
func logicalInstructions(text string) []dockerInstruction {
	var instructions []dockerInstruction
	var delimiters []heredocDelimiter
	pendingLine, pendingText := 0, ""
	escape := "\\"
	readingDirectives := true
	finishPending := func() {
		if word := instructionWordRe.Exec(pendingText); word != nil {
			name := word.Groups[0]
			instruction := dockerInstruction{line: pendingLine, name: jskit.ToUpperCase(name),
				args: jskit.TrimStart(pendingText[len(name):])}
			delimiters = heredocDelimiters(instruction)
			instructions = append(instructions, instruction)
		}
		pendingLine = 0
	}
	for index, rawLine := range dockerLineBreakRe.Split(text) {
		if len(delimiters) > 0 {
			candidate := rawLine
			if delimiters[0].stripTabs {
				candidate = strings.TrimLeft(rawLine, "\t")
			}
			if candidate == delimiters[0].name {
				delimiters = delimiters[1:]
			}
			continue
		}
		trimmed := jskit.Trim(rawLine)
		if readingDirectives {
			directive := directiveLineRe.Exec(trimmed)
			readingDirectives = directive != nil
			if directive != nil && jskit.ToLowerCase(directive.Groups[1]) == "escape" &&
				(directive.Groups[2] == "\\" || directive.Groups[2] == "`") {
				escape = directive.Groups[2]
			}
		}
		// Docker skips empty and comment lines, also inside a continuation.
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		content, continued := strings.CutSuffix(trimmed, escape)
		if continued && strings.HasSuffix(content, escape) {
			content, continued = trimmed, false
		}
		if pendingLine > 0 {
			pendingText += " " + content
		} else {
			pendingLine, pendingText = index+1, content
		}
		if !continued {
			finishPending()
		}
	}
	// A continuation on the last line still ends the instruction.
	if pendingLine > 0 {
		finishPending()
	}
	return instructions
}

func finalStageInstructions(text string) []dockerInstruction {
	instructions := logicalInstructions(text)
	for index := len(instructions) - 1; index >= 0; index-- {
		if instructions[index].name == "FROM" {
			return instructions[index+1:]
		}
	}
	return nil
}

func previousNumericUser(text string, rootLine int) string {
	final := finalStageInstructions(text)
	if len(final) == 0 {
		return ""
	}
	index := -1
	for i, instr := range final {
		if instr.line == rootLine && instr.name == "USER" {
			index = i
			break
		}
	}
	if index < 0 {
		return ""
	}
	for _, instr := range final[index+1:] {
		if !dockerfileNonExec.Has(instr.name) {
			return ""
		}
	}
	user := ""
	for i := index - 1; i >= 0; i-- {
		if final[i].name == "USER" {
			user = final[i].args
			break
		}
	}
	if user == "" || !numericUserRe.Test(user) {
		return ""
	}
	const maxID = (1 << 32) - 2
	for _, part := range strings.Split(user, ":") {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id > maxID {
			return ""
		}
	}
	return user
}

func dockerfileRunsAsRootRaw(input sitefix.Input) *sitefix.Result {
	if input.File == nil {
		return nil
	}
	line, ok := input.Finding.Int("line")
	if !ok {
		return nil
	}
	text := input.File.Text
	lines := strings.Split(text, "\n")
	lineIndex := line - 1
	if lineIndex < 0 || lineIndex >= len(lines) {
		return nil
	}
	match := explicitRootRe.Exec(lines[lineIndex])
	if match == nil {
		return nil
	}
	user := previousNumericUser(text, line)
	if user == "" {
		return nil
	}
	g1, _ := match.Group(1)
	g2, _ := match.Group(2)
	start := len(strings.Join(lines[:lineIndex], "\n"))
	if lineIndex > 0 {
		start++
	}
	start += len(g1)
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: start, End: start + len(g2), NewText: user}},
		Note:  "Restores the numeric USER selected earlier in the final stage.",
	}
}

func dockerfileAddRemoteUrlRaw(input sitefix.Input) *sitefix.Result {
	if input.File == nil {
		return nil
	}
	line, ok := input.Finding.Int("line")
	if !ok {
		return nil
	}
	text := input.File.Text
	lines := strings.Split(text, "\n")
	lineIndex := line - 1
	if lineIndex < 0 || lineIndex >= len(lines) {
		return nil
	}
	match := addRemoteUrlRe.Exec(lines[lineIndex])
	if match == nil {
		return nil
	}
	full, _ := match.Group(0)
	url, _ := match.Group(1)
	destination, _ := match.Group(2)
	if badDestinationRe.Test(destination) || dockerMetaCharRe.Test(full) {
		return nil
	}
	start := len(strings.Join(lines[:lineIndex], "\n"))
	if lineIndex > 0 {
		start++
	}
	end := start + len(trailingCrRe.Replace(lines[lineIndex], func(*jsre.Match) string { return "" }))
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: start, End: end, NewText: "RUN curl -fsSL '" + url + "' -o '" + destination + "'"}},
		Note:  "Replaces `ADD <url>` with `RUN curl -fsSL`; add a checksum verification step if available.",
	}
}

var (
	dockerfileRunsAsRootFix = fixkit.RequireReview(
		"Confirm the earlier UID is appropriate for runtime and can access the required files.",
		dockerfileRunsAsRootRaw,
		nil,
	)
	dockerfileAddRemoteUrlFix = fixkit.RequireReview(
		"Ensure `curl` is installed in the image and verify a SHA-256 checksum for the downloaded file.",
		dockerfileAddRemoteUrlRaw,
		nil,
	)
)
