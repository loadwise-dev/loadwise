// Package completion is `loadwise completion <shell>`. The commands, their subcommands and options are read from the
// help texts of internal/clihelp.
package completion

import (
	"errors"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/clihelp"
	"github.com/loadwise-dev/loadwise/engine/internal/explain"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const crashFlag = "--report-crashes"

var helpFlags = []string{"--help", "-h"}

var subcommandParents = []string{"perf", "rel", "maint", "sec", "agent", "agent verdicts", "editor", "baseline"}

// "[directory]" is always the project operand, never an option value, even right after a boolean option.
var optionPattern = jsre.MustCompile(
	`(?:^|[\s[|,(])(--[a-z][a-z0-9-]*|-[a-z])(?:[ =]+(<[^>]+>|\[(?!-|directory\])[^\]]+\]|[A-Z][A-Z_0-9-]+\b|[a-z][a-z0-9.-]*\.json\b))?`, "g")

var (
	directoryOperand = jsre.MustCompile(`(?:^|\s)\[directory\]`, "")
	pathValue        = jsre.MustCompile(`file|path|directory|project|\.json`, "i")
	fileSignature    = jsre.MustCompile(`^(?:<files?\b|[<\[]paths?\b|<[\w.-]+\.json|\[-p <project>)`, "")
	usagePrefixLabel = jsre.MustCompile(`^Usage:\s*`, "")
	lineBreak        = regexp.MustCompile(`\r?\n`)
	columnGap        = jsre.MustCompile(`\s{2,}`, "")
	commandName      = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// scope is one CompletionScope; the field order is the order JSON.stringify writes it in.
type scope struct {
	Options            []string `json:"options"`
	Paths              []string `json:"paths"`
	Subcommands        []string `json:"subcommands"`
	Operands           string   `json:"operands"`
	CheckerOptions     []string `json:"checkerOptions"`
	PositionalCheckers bool     `json:"positionalCheckers"`
}

type namedScope struct {
	name string
	scope
}

type model struct {
	commands []string
	// scopes keeps the order the scripts list them in.
	scopes   []namedScope
	checkers []string
}

func (m *model) set(name string, value scope) {
	for index := range m.scopes {
		if m.scopes[index].name == name {
			m.scopes[index].scope = value
			return
		}
	}
	m.scopes = append(m.scopes, namedScope{name, value})
}

func helpOf(command string) string {
	if help := clihelp.Text(command); help != "" {
		return help + "\n"
	}
	return ""
}

// optionLines are the lines of a help text that name options or operands of `loadwise <command>`.
func optionLines(help, command string) []string {
	usagePrefix := "loadwise " + command + " "
	// A long usage line wraps onto indented lines that start with "[".
	afterUsage := false
	var lines []string
	for _, line := range lineBreak.Split(help, -1) {
		trimmed := strings.TrimLeft(line, " \t")
		continuesUsage := afterUsage && trimmed != line && strings.HasPrefix(trimmed, "[")
		afterUsage = continuesUsage
		if continuesUsage {
			lines = append(lines, trimmed)
			continue
		}
		if trimmed != line && strings.HasPrefix(trimmed, "-") {
			lines = append(lines, leadingOptions(trimmed)...)
			continue
		}
		usageLine := usagePrefixLabel.Replace(trimmed, func(*jsre.Match) string { return "" })
		after, matches := strings.CutPrefix(usageLine, usagePrefix)
		if !matches {
			continue
		}
		afterUsage = true
		if after != "" && strings.ContainsRune("<[-", rune(after[0])) {
			lines = append(lines, after)
		}
	}
	return lines
}

// leadingOptions are the option columns that start an option line, up to its description.
func leadingOptions(line string) []string {
	columns := columnGap.Split(line)
	for index, column := range columns {
		if !strings.HasPrefix(column, "-") {
			return columns[:index]
		}
	}
	return columns
}

func sorted(values []string) []string {
	result := slices.Clone(values)
	slices.Sort(result)
	result = slices.Compact(result)
	if result == nil {
		result = []string{}
	}
	return result
}

func scopeFromHelp(command, help string, subcommands []string) scope {
	var options, paths []string
	if command != "lsp" {
		options = slices.Clone(helpFlags)
	}
	lines := optionLines(help, command)
	for _, line := range lines {
		for _, match := range optionPattern.All(line) {
			option, _ := match.Group(1)
			options = append(options, option)
			if value, ok := match.Group(2); ok && value != "" && pathValue.Test(value) {
				paths = append(paths, option)
			}
		}
	}
	operands := ""
	switch {
	case slices.ContainsFunc(lines, directoryOperand.Test):
		operands = "directory"
	case command == "agent verify" || slices.ContainsFunc(lines, func(line string) bool {
		return (strings.HasPrefix(line, "[") || strings.HasPrefix(line, "<")) && fileSignature.Test(line)
	}):
		operands = "file"
	}
	options = sorted(options)
	checkerOptions := []string{}
	for _, name := range []string{"--checker", "--checkers"} {
		if slices.Contains(options, name) {
			checkerOptions = append(checkerOptions, name)
		}
	}
	switch command {
	case "check", "baseline prune":
		checkerOptions = append(checkerOptions, "--only", "--skip")
	case "fix", "agent triage":
		checkerOptions = append(checkerOptions, "--only")
	}
	if subcommands == nil {
		subcommands = []string{}
	}
	return scope{options, sorted(paths), subcommands, operands, checkerOptions,
		command == "fix" || command == "agent history"}
}

func discoverSubcommands(command, help string) []string {
	if !slices.Contains(subcommandParents, command) {
		return []string{}
	}
	layout := regexp.MustCompile(`(?m)^\s*(?:Usage:\s*)?loadwise ` + regexp.QuoteMeta(command) + ` ([a-z][a-z0-9-]*)(?:\s|$)`)
	var found []string
	for _, match := range layout.FindAllStringSubmatch(help, -1) {
		found = append(found, match[1])
	}
	return sorted(found)
}

func childScope(fullName, help string) scope {
	nested := discoverSubcommands(fullName, help)
	result := scopeFromHelp(fullName, help, nested)
	if len(nested) == 0 {
		return result
	}
	options := slices.Clone(result.Options)
	for _, grandchild := range nested {
		options = append(options, scopeFromHelp(fullName+" "+grandchild, help, nil).Options...)
	}
	result.Options = sorted(options)
	return result
}

func buildModel() *model {
	recognized := lwconfig.RecognizedCommands()
	var commands, rootOptions []string
	for _, name := range recognized {
		if commandName.MatchString(name) {
			commands = append(commands, name)
		}
		if strings.HasPrefix(name, "-") {
			rootOptions = append(rootOptions, name)
		}
	}
	slices.Sort(commands)
	result := &model{commands: commands}
	check := scopeFromHelp("check", helpOf("check"), nil)
	root := check
	root.Options = sorted(append(append(rootOptions, crashFlag), check.Options...))
	root.Subcommands = commands
	result.set("", root)
	result.set("check", check)
	for _, command := range commands {
		if command == "check" {
			continue
		}
		help := helpOf(command)
		subcommands := discoverSubcommands(command, help)
		current := scopeFromHelp(command, help, subcommands)
		if command == "fix" {
			current.Operands = "directory"
		}
		result.set(command, current)
		for _, child := range subcommands {
			fullName := command + " " + child
			if childHelp := helpOf(fullName); childHelp != "" {
				result.set(fullName, childScope(fullName, childHelp))
			}
		}
	}
	for index := range result.scopes {
		if result.scopes[index].name == "completion" {
			result.scopes[index].Subcommands = shellNames()
		}
	}
	for _, checker := range explain.Checkers {
		result.checkers = append(result.checkers, checker.Name, checker.JSONKey)
	}
	return result
}

// Run is runCompletion: the script of the shell args name, or the usage.
func Run(args []string) (string, error) {
	usage := clihelp.Text("completion")
	if len(args) == 1 && slices.Contains(helpFlags, args[0]) {
		return usage + "\n", nil
	}
	if len(args) == 1 {
		for _, shell := range shells {
			if shell.name == args[0] {
				return shell.generate(buildModel()) + "\n", nil
			}
		}
	}
	return "", errors.New(usage)
}
