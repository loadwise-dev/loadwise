// Port of lib/security/files/hosting-config.ts.
package filesindex

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const redirectRule = "hosting-redirect-external-wildcard"

var hostingNames = jskit.NewSet("vercel.json", "netlify.toml", "_headers", "_redirects")

var (
	externalDestination = jsre.MustCompile(`^(?:https?:)?\/\/([^/?#]*)`, "i")
	// placeholderHost: the last host label is a path parameter (`:name`, `:path*`, `:splat`), a `*` or a `$1` capture.
	placeholderHost = jsre.MustCompile(`(?:^|\.)(?::[A-Za-z_]\w*\*?|\*|\$\d+)$`, "")
	redirectStatus  = jsre.MustCompile(`^30[1-8]!?$`, "")
	tomlTable       = jsre.MustCompile(`^\s*(\[\[?)\s*([\w."-]+)\s*\]\]?\s*(?:#.*)?$`, "")
	tomlKey         = jsre.MustCompile(`^\s*("(?:[^"\\]|\\.)*"|'[^']*'|[\w.-]+)\s*=(.*)$`, "")

	hostingPathSeparator = jsre.MustCompile(`[\\/]`, "")
	portSuffix           = jsre.MustCompile(`:\d+$`, "")
	tomlQuotedValue      = jsre.MustCompile(`^"((?:[^"\\]|\\.)*)`, "")
	tomlEscape           = jsre.MustCompile(`\\(.)`, "g")
	lineBreak            = jsre.MustCompile(`\r?\n`, "")
	startsWithWhitespace = jsre.MustCompile(`^\s`, "")
	headerLine           = jsre.MustCompile(`^(\s*)([\w-]+)\s*:(.*)$`, "")
	whitespaceRun        = jsre.MustCompile(`\s+`, "")
	keyedRedirectWord    = jsre.MustCompile(`^[^=?/#]+=`, "u")
	statusWord           = jsre.MustCompile(`^\d{3}!?$`, "")
)

func hostingBaseName(file string) string {
	segments := hostingPathSeparator.Split(file)
	return segments[len(segments)-1]
}

// IsHostingConfigFile is isHostingConfigFile of hosting-config.ts.
func IsHostingConfigFile(file string) bool {
	return hostingNames.Has(hostingBaseName(file))
}

func hostFromRequest(destination string) bool {
	match := externalDestination.Exec(jskit.Trim(destination))
	if match == nil {
		return false
	}
	host, _ := match.Group(1)
	return placeholderHost.Test(portSuffix.Replace(host, func(*jsre.Match) string { return "" }))
}

func redirectFinding(destination string, line int, column *int) model.FileFinding {
	finding := rule.EmptyFinding().Set("ruleId", redirectRule).Set("line", line)
	if column != nil {
		finding.Set("column", *column)
	}
	return finding.Set("message", "The redirect destination "+destination+" takes its host from the request path, so a crafted link sends visitors to any site (open redirect). Use a fixed host and keep only the path dynamic.")
}

func columnPointer(column int) *int {
	return &column
}

func checkVercel(text string) []model.FileFinding {
	// typescript-go requires an absolute, normalized name where ts.parseJsonText takes any; the name reaches no output.
	root := filesci.ParseJsonValue("/vercel.json", text)
	findings := []model.FileFinding{}
	for _, entry := range filesci.ItemsOf(filesci.Member(root, "headers")) {
		headers := []ConfiguredHeader{}
		for _, header := range filesci.ItemsOf(filesci.Member(entry, "headers")) {
			name := filesci.StringOf(filesci.Member(header, "key"))
			value := filesci.StringOf(filesci.Member(header, "value"))
			if name != nil && value != nil {
				headers = append(headers, ConfiguredHeader{Name: name.Value, Value: value.Value, Line: value.Line, Column: columnPointer(value.Column)})
			}
		}
		findings = append(findings, CheckConfiguredHeaders(headers, nil)...)
	}
	for _, redirect := range filesci.ItemsOf(filesci.Member(root, "redirects")) {
		destination := filesci.StringOf(filesci.Member(redirect, "destination"))
		if destination != nil && hostFromRequest(destination.Value) {
			findings = append(findings, redirectFinding(destination.Value, destination.Line, columnPointer(destination.Column)))
		}
	}
	return findings
}

func tomlString(raw string) string {
	if strings.HasPrefix(raw, "'") {
		return strings.SplitN(raw[1:], "'", 2)[0]
	}
	if !strings.HasPrefix(raw, `"`) {
		return jskit.TrimEnd(strings.SplitN(raw, "#", 2)[0])
	}
	// Stop at the first unescaped closing quote, regardless of any quotes in a trailing comment.
	value := ""
	if match := tomlQuotedValue.Exec(raw); match != nil {
		value, _ = match.Group(1)
	}
	return tomlEscape.Replace(value, func(match *jsre.Match) string { return match.Groups[1] })
}

type tomlTableValue struct {
	name   string
	keys   map[string]tomlKeyValue
	values []ConfiguredHeader
}

type tomlKeyValue struct {
	value string
	line  int
}

// readNetlifyTables is a line-based reader for the netlify.toml tables these checks need: [[redirects]], [[headers]]
// and [headers.values], including multi-line strings.
func readNetlifyTables(text string) []*tomlTableValue {
	tables := []*tomlTableValue{}
	var current *tomlTableValue
	inValues := false
	lines := lineBreak.Split(text)
	for index := 0; index < len(lines); index++ {
		if table := tomlTable.Exec(lines[index]); table != nil {
			opening, _ := table.Group(1)
			name, _ := table.Group(2)
			if opening == "[[" {
				current = &tomlTableValue{name: name, keys: map[string]tomlKeyValue{}}
				tables = append(tables, current)
				inValues = false
				continue
			}
			inValues = current != nil && current.name == "headers" && name == "headers.values"
			if !inValues {
				current = nil
			}
			continue
		}
		pair := tomlKey.Exec(lines[index])
		if pair == nil || current == nil {
			continue
		}
		key := tomlString(pair.Groups[1])
		raw := jskit.Trim(pair.Groups[2])
		line := index + 1
		delimiter := jskit.Slice(raw, 0, 3)
		if delimiter == `"""` || delimiter == "'''" {
			parts := []string{jskit.SliceFrom(raw, 3)}
			for !strings.Contains(parts[len(parts)-1], delimiter) && index+1 < len(lines) {
				index++
				parts = append(parts, lines[index])
			}
			raw = strings.Join(parts, " ")
			if position := strings.Index(raw, delimiter); position != -1 {
				raw = raw[:position]
			}
		} else {
			raw = tomlString(raw)
		}
		if inValues {
			current.values = append(current.values, ConfiguredHeader{Name: key, Value: raw, Line: line})
		} else {
			current.keys[key] = tomlKeyValue{value: raw, line: line}
		}
	}
	return tables
}

func checkNetlifyToml(text string) []model.FileFinding {
	findings := []model.FileFinding{}
	for _, table := range readNetlifyTables(text) {
		if table.name == "headers" {
			findings = append(findings, CheckConfiguredHeaders(table.values, nil)...)
		}
		if table.name != "redirects" {
			continue
		}
		destination, hasDestination := table.keys["to"]
		status := "301"
		if statusKey, found := table.keys["status"]; found {
			status = statusKey.value
		}
		if hasDestination && redirectStatus.Test(status) && hostFromRequest(destination.value) {
			findings = append(findings, redirectFinding(destination.value, destination.line, nil))
		}
	}
	return findings
}

func checkHeadersFile(text string) []model.FileFinding {
	blocks := [][]ConfiguredHeader{}
	for index, line := range lineBreak.Split(text) {
		trimmed := jskit.Trim(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !startsWithWhitespace.Test(line) {
			blocks = append(blocks, []ConfiguredHeader{})
			continue
		}
		header := headerLine.Exec(line)
		if header != nil && len(blocks) > 0 {
			indent, _ := header.Group(1)
			blocks[len(blocks)-1] = append(blocks[len(blocks)-1], ConfiguredHeader{
				Name:   header.Groups[2],
				Value:  jskit.TrimStart(header.Groups[3]),
				Line:   index + 1,
				Column: columnPointer(tsx.UTF16Len(indent) + 1),
			})
		}
	}
	findings := []model.FileFinding{}
	for _, headers := range blocks {
		findings = append(findings, CheckConfiguredHeaders(headers, nil)...)
	}
	return findings
}

func checkRedirectsFile(text string) []model.FileFinding {
	findings := []model.FileFinding{}
	for index, line := range lineBreak.Split(text) {
		trimmed := jskit.Trim(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		words := whitespaceRun.Split(trimmed)
		rest := words[1:]
		targetIndex := -1
		for position, word := range rest {
			if !keyedRedirectWord.Test(word) {
				targetIndex = position
				break
			}
		}
		if targetIndex == -1 || rest[targetIndex] == "" {
			continue
		}
		destination := rest[targetIndex]
		status := "301"
		for _, word := range rest[targetIndex+1:] {
			if statusWord.Test(word) {
				status = word
				break
			}
		}
		if redirectStatus.Test(status) && hostFromRequest(destination) {
			column := tsx.UTF16Offset(line, strings.Index(line, destination)) + 1
			findings = append(findings, redirectFinding(destination, index+1, &column))
		}
	}
	return findings
}

func init() {
	rule.RegisterDirect(rule.Direct{
		Entry: "checkHostingConfig", Checker: "sec", Unit: filesIndexUnit, Run: replayCheckHostingConfig,
		Rules: []string{"hosting-redirect-external-wildcard"},
	})
}

func replayCheckHostingConfig(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := directTargetText(call)
	if err != nil {
		return nil, err
	}
	file, err := directFileArgument(call)
	if err != nil {
		return nil, err
	}
	return CheckHostingConfig(file, text), nil
}

// CheckHostingConfig is checkHostingConfig of hosting-config.ts.
func CheckHostingConfig(file string, text string) []model.FileFinding {
	name := hostingBaseName(file)
	if name == "vercel.json" {
		return checkVercel(text)
	}
	if name == "netlify.toml" {
		return checkNetlifyToml(text)
	}
	if name == "_headers" {
		return checkHeadersFile(text)
	}
	return checkRedirectsFile(text)
}
