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
	dockerInstrRe     = jsre.MustCompile(`^([A-Za-z]+)(?:\s+(.*))?$`, "")
	dockerContRe      = jsre.MustCompile(`\\\r?$`, "")
	numericUserRe     = jsre.MustCompile(`^[1-9]\d*(?::(?:0|[1-9]\d*))?$`, "")
	dockerfileNonExec = jskit.NewSet("CMD", "ENTRYPOINT", "LABEL", "EXPOSE", "HEALTHCHECK", "STOPSIGNAL")
)

type dockerInstruction struct {
	line int
	name string
	args string
}

func parseFinalStageInstructions(text string) []dockerInstruction {
	lines := strings.Split(text, "\n")
	var instructions []dockerInstruction
	for i := 0; i < len(lines); i++ {
		trimmed := jskit.Trim(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		startLine := i + 1
		logical := strings.TrimSuffix(lines[i], "\r")
		for dockerContRe.Test(logical) && i+1 < len(lines) {
			i++
			logical = dockerContRe.Replace(logical, func(*jsre.Match) string { return "" }) + " " + jskit.Trim(lines[i])
		}
		match := dockerInstrRe.Exec(jskit.Trim(logical))
		if match == nil {
			continue
		}
		name, _ := match.Group(1)
		args, _ := match.Group(2)
		instructions = append(instructions, dockerInstruction{
			line: startLine,
			name: strings.ToUpper(name),
			args: jskit.Trim(args),
		})
	}
	lastFrom := -1
	for i, instr := range instructions {
		if instr.name == "FROM" {
			lastFrom = i
		}
	}
	if lastFrom < 0 {
		return nil
	}
	return instructions[lastFrom+1:]
}

func previousNumericUser(text string, rootLine int) string {
	final := parseFinalStageInstructions(text)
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
