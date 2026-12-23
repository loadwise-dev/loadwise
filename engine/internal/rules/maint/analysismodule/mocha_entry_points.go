package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Files mocha loads, read from package.json scripts and .mocharc.yml, which the config entry point
// parsers do not read.
var (
	mochaConfigYaml = jsre.MustCompile(`^\.mocharc\.ya?ml$`, "")
	commandBoundary = jsre.MustCompile(`&&|\|\||[;|]`, "")
	whitespaceRun   = jsre.MustCompile(`\s+`, "")
	mochaWord       = jsre.MustCompile(`(?:^|[\\/])mocha(?:\.cmd)?$`, "")
	mochaOption     = jsre.MustCompile(`^(spec|file|require):(.*)$`, "")
	yamlListItem    = jsre.MustCompile(`^\s+-(.*)$`, "")
	nonSpaceStart   = jsre.MustCompile(`^\S`, "")
	lineBreak       = jsre.MustCompile(`\r?\n`, "")
)

// Mocha options that take a value; the value is not a spec.
var mochaValueFlags = map[string]bool{
	"--config": true, "--reporter": true, "-R": true, "--reporter-option": true, "-O": true, "--timeout": true,
	"-t": true, "--ui": true, "-u": true, "--grep": true, "-g": true, "--fgrep": true, "-f": true, "--exclude": true,
	"--extension": true, "--slow": true, "-s": true, "--jobs": true, "-j": true, "--retries": true, "--package": true,
	"--watch-files": true, "--watch-ignore": true, "--node-option": true, "--require": true, "-r": true, "--file": true,
}
var mochaLoadFlags = map[string]bool{"--require": true, "-r": true, "--file": true}

func isQuote(character byte) bool {
	return character == '\'' || character == '"'
}

// Adjacent launchers are evidence only for a literal, standalone invocation.
func mochaRunsSibling(script, name string) bool {
	command := "mocha ./" + name
	if !strings.Contains(script, command) {
		return false
	}
	for raw := range strings.SplitSeq(script, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, "\\") || shellBreakout.Test(line) ||
			strings.Count(line, "'")%2 != 0 || strings.Count(line, `"`)%2 != 0 {
			return false
		}
		switch strings.Fields(line)[0] {
		case "exit", "return", "exec":
			return false
		}
		if strings.TrimPrefix(line, "npx ") == command {
			return true
		}
	}
	return false
}

// withoutOuterQuotes is `value.replaceAll(/^['"]|['"]$/g, ”)`: one quote off each end.
func withoutOuterQuotes(value string) string {
	start, end := 0, len(value)
	if end > 0 && isQuote(value[0]) {
		start = 1
	}
	if end > start && isQuote(value[end-1]) {
		end--
	}
	return value[start:end]
}

// withoutOuterBrackets is `value.replaceAll(/^\[|\]$/g, ”)`.
func withoutOuterBrackets(value string) string {
	start, end := 0, len(value)
	if end > 0 && value[0] == '[' {
		start = 1
	}
	if end > start && value[end-1] == ']' {
		end--
	}
	return value[start:end]
}

// appendMochaPaths adds the spec arguments of one mocha command and the files its options load.
func appendMochaPaths(paths []string, rest []string) []string {
	for index := 0; index < len(rest); index++ {
		word := rest[index]
		if !strings.HasPrefix(word, "-") {
			paths = append(paths, word)
			continue
		}
		parts := strings.Split(word, "=")
		flag := parts[0]
		value, hasValue := "", false
		if len(parts) > 1 {
			value, hasValue = parts[1], true
		} else if mochaValueFlags[flag] {
			index++
			if index < len(rest) {
				value, hasValue = rest[index], true
			}
		}
		if hasValue && value != "" && mochaLoadFlags[flag] {
			paths = append(paths, value)
		}
	}
	return paths
}

// Specs and loaded files that `mocha ...` names in one shell script, such as `mocha --recursive
// "spec/**/*.js"`.
func mochaScriptPaths(script string) []string {
	paths := []string{}
	for _, command := range commandBoundary.Split(script) {
		words := []string{}
		for _, word := range whitespaceRun.Split(command) {
			if word != "" {
				words = append(words, word)
			}
		}
		mochaIndex := -1
		for index, word := range words {
			if mochaWord.Test(strings.NewReplacer("'", "", "\"", "").Replace(word)) {
				mochaIndex = index
				break
			}
		}
		if mochaIndex == -1 {
			continue
		}
		rest := []string{}
		for _, word := range words[mochaIndex+1:] {
			rest = append(rest, withoutOuterQuotes(word))
		}
		paths = appendMochaPaths(paths, rest)
	}
	return paths
}

// Values of one `key: value` or `key: [a, b]` line, unquoted, without blanks.
func yamlScalarValues(rawValue string) []string {
	values := []string{}
	for value := range strings.SplitSeq(withoutOuterBrackets(rawValue), ",") {
		trimmed := jskit.Trim(value)
		if trimmed != "" {
			values = append(values, withoutOuterQuotes(trimmed))
		}
	}
	return values
}

func yamlPathValue(raw string) string {
	characters := []rune(raw)
	var quote rune
	cursor := 0
	for cursor < len(characters) {
		index := cursor
		cursor++
		character := characters[index]
		if quote != 0 {
			var escaped bool
			if quote == '"' {
				escaped = character == '\\'
			} else {
				escaped = character == '\'' && cursor < len(characters) && characters[cursor] == '\''
			}
			if escaped {
				cursor++
			} else if character == quote {
				quote = 0
			}
			continue
		}
		var previous rune
		if index > 0 {
			previous = characters[index-1]
		}
		separated := index == 0 || jskit.IsWhitespace(previous)
		if character == '#' && separated {
			return jskit.Trim(string(characters[:index]))
		}
		if (character == '"' || character == '\'') && (separated || previous == '[' || previous == ',') {
			quote = character
		}
	}
	return jskit.Trim(raw)
}

// `spec`, `file` and `require` entries of a .mocharc.yml: a scalar, an inline list or a block list.
func mochaYamlPaths(text string) []string {
	paths := []string{}
	listing := false
	for _, line := range lineBreak.Split(text) {
		if option := mochaOption.Exec(line); option != nil {
			rawValue, _ := option.Group(2)
			value := yamlPathValue(rawValue)
			listing = value == ""
			paths = append(paths, yamlScalarValues(value)...)
			continue
		}
		var item *jsre.Match
		if listing {
			item = yamlListItem.Exec(line)
		}
		if item != nil {
			rawItem, _ := item.Group(1)
			paths = append(paths, withoutOuterQuotes(yamlPathValue(rawItem)))
		} else if nonSpaceStart.Test(line) {
			listing = false
		}
	}
	return paths
}
