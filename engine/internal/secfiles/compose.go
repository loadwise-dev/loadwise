package secfiles

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// compose-hardcoded-secret: secret-looking keys under `environment:` that carry a literal value.

const (
	localCredentialsReason = "Default credentials for a local service."
	localServiceReason     = "Credentials of a local datastore container."
)

var (
	composeName = jsre.MustCompile(`^(?:docker-)?compose(?:[.-].+)?\.ya?ml$|\.compose\.ya?ml$`, "i")
	// Stock datastore and object-store images are started with throwaway credentials next to the code that uses them.
	datastoreImage    = jsre.MustCompile(`^\s*image:\s*["']?(?:[\w.-]+\/)*[\w.-]*(?:postgres|mysql|mariadb|mongo|redis|oracle|mssql|sqlserver|cockroach|minio|rustfs|localstack|rabbitmq|clickhouse|elasticsearch|opensearch)`, "i")
	environmentHeader = jsre.MustCompile(`^(\s*)environment:\s*(?:#.*)?$`, "")
	flowEnvironment   = jsre.MustCompile(`^\s*environment:\s*(?:\{|\[)`, "")
	// A list item or mapping value that opens a literal or folded block scalar; its deeper lines are text, not entries.
	blockScalarStart = jsre.MustCompile(`[:-]\s+[|>][+-]?\d?[+-]?\s*(?:#.*)?$`, "")
	sequenceLine     = jsre.MustCompile(`^\s*-(?:\s|$)`, "")
	listEntry        = jsre.MustCompile(`^([A-Za-z_][\w.]*)=(.*)$`, "s")
	mapEntry         = jsre.MustCompile(`^\s*["']?([A-Za-z_][\w.]*)["']?\s*:\s*(\S.*)$`, "")
	// A list item or mapping value that opens a quoted scalar; the scalar may continue on later lines.
	quotedScalarStart = jsre.MustCompile(`^\s*(?:-\s+)?(?:["']?[A-Za-z_][\w.]*["']?\s*:\s+)?(["'])`, "")
	flowClose         = jsre.MustCompile(`^(?:\}|\])`, "")
	lineBreak         = jsre.MustCompile(`\r?\n`, "g")
	quotedWhole       = jsre.MustCompile(`^(["'])(.*)\1$`, "")
	doubleQuoteEscape = jsre.MustCompile(`\\(?:x([0-9a-fA-F]{2})|u([0-9a-fA-F]{4})|(.))`, "g")
	// A quoted scalar ends at its closing quote, so a ` #` inside it belongs to the value.
	quotedScalar    = jsre.MustCompile(`^"((?:[^"\\]|\\.)*)"|^'((?:[^']|'')*)'`, "")
	listPrefix      = jsre.MustCompile(`^\s*-\s+`, "")
	trailingComment = jsre.MustCompile(`(?<!\s)\s+#.*$`, "")
	// applicationKey names a key the application signs or encrypts with, so knowing it forges sessions or reads data. A
	// bare SECRET_KEY is one; with another prefix it is often a vendor's credential, such as STRIPE_SECRET_KEY.
	applicationKey = jsre.MustCompile(`(?:^|_)(?:JWT_SECRET(?:_KEY)?|(?:NEXT)?AUTH_SECRET|SESSION_SECRET|COOKIE_SECRET|ENCRYPTION_KEY|KEY_VAULTS_SECRET|SECRET_KEY_BASE)$|^(?:(?:APP|DJANGO|FLASK)_)?SECRET_KEY$`, "")
	// keptRunning is a service that comes back after a crash or reboot, so the file describes a deployment.
	keptRunning = jsre.MustCompile(`^\s*restart:\s*["']?(?:always|unless-stopped)\b`, "")
	// developmentMode is a service of a development setup.
	developmentMode = jsre.MustCompile(`\bNODE_ENV["']?\s*[:=]\s*["']?development\b`, "")
	// throwawayValue says itself that it is not for a deployment.
	throwawayValue      = jsre.MustCompile(`(?:^|[-_ ])(?:dev|development|local|test|testing|demo|example)(?:[-_ ]|$)`, "i")
	localDevComposeFile = jsre.MustCompile(`(?:(?:^|\/)(?:e2e|tests?|__tests__|fixtures?|examples?|sandbox|local|dev)\/)|(?:[._-](?:dev|development|test|local)\.ya?ml$)`, "i")
)

type environmentEntry struct {
	key    string
	value  string
	line   int
	column int
}

// yamlEntries is yamlEntries: the value parsed in isolation, so a malformed service elsewhere does not suppress the
// rest of the file.
func yamlEntries(lines []string, start int, indent int, flow bool) []environmentEntry {
	end := start + 1
	for end < len(lines) && (jskit.Trim(lines[end]) == "" || indentOf(lines[end]) > indent) {
		end++
	}
	if flow {
		next := ""
		if end < len(lines) {
			next = jskit.TrimStart(lines[end])
		}
		if flowClose.Test(next) {
			end++
		}
	}
	lineCounter := &yamlkit.LineCounter{}
	options := yamlkit.NewOptions()
	options.LineCounter = lineCounter
	options.LogLevel = "silent"
	document := yamlkit.ParseDocument(strings.Join(lines[start:min(end, len(lines))], "\n"), options)
	if len(document.Errors) > 0 {
		return nil
	}
	var entries any = document.Contents
	if flow {
		entries = document.Get("environment", true)
	}
	locationLine, locationColumn := start+1, indent+1
	if sequence := yamlkit.AsSeq(entries); sequence != nil {
		var found []environmentEntry
		for _, item := range sequence.Items {
			scalar := yamlkit.AsScalar(item)
			if scalar == nil || !scalar.HasRange {
				continue
			}
			value, isString := scalar.Value.(string)
			if !isString {
				continue
			}
			match := listEntry.Exec(jskit.TrimEnd(value))
			if match == nil {
				continue
			}
			entry := environmentEntry{key: match.Groups[1], value: match.Groups[2], line: locationLine, column: locationColumn}
			if flow {
				position := lineCounter.LinePos(scalar.Range[0])
				entry.line, entry.column = start+position.Line, position.Column
			}
			found = append(found, entry)
		}
		return found
	}
	mapping := yamlkit.AsMap(entries)
	if mapping == nil {
		return nil
	}
	var found []environmentEntry
	for _, pair := range mapping.Items {
		key := yamlkit.AsScalar(pair.Key)
		value := yamlkit.AsScalar(pair.Value)
		if key == nil || !key.HasRange || value == nil || value.Value == nil {
			continue
		}
		name, isString := key.Value.(string)
		if !isString {
			continue
		}
		position := lineCounter.LinePos(key.Range[0])
		column := position.Column
		if position.Line == 1 {
			column = locationColumn
		}
		found = append(found, environmentEntry{key: name, value: jsString(value.Value), line: start + position.Line, column: column})
	}
	return found
}

// jsString is String(value) of a scalar's value.
func jsString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return jskit.NumberToString(typed)
	case []byte:
		parts := make([]string, len(typed))
		for index, unit := range typed {
			parts[index] = strconv.Itoa(int(unit))
		}
		return strings.Join(parts, ",")
	}
	return ""
}

var doubleQuoteEscapes = map[string]string{"n": "\n", "t": "\t", "r": "\r", "0": "\x00", `"`: `"`, `\`: `\`, "/": "/"}

// unquoteScalar is unquoteScalar: the quoted YAML scalar decoded, so classification sees the value the container
// receives.
func unquoteScalar(value string) string {
	match := quotedWhole.Exec(value)
	if match == nil {
		return value
	}
	if match.Groups[1] == "'" {
		return strings.ReplaceAll(match.Groups[2], "''", "'")
	}
	return doubleQuoteEscape.Replace(match.Groups[2], func(escape *jsre.Match) string {
		hex := escape.Groups[1]
		if hex == "" {
			hex = escape.Groups[2]
		}
		if hex != "" {
			code, _ := strconv.ParseUint(hex, 16, 32)
			return string(rune(code))
		}
		if replacement, known := doubleQuoteEscapes[escape.Groups[3]]; known {
			return replacement
		}
		return escape.Groups[0]
	})
}

// IsComposeFile is isComposeFile.
func IsComposeFile(file string) bool {
	return composeName.Test(file[strings.LastIndex(file, "/")+1:])
}

// indentOf is `line.length - line.trimStart().length`, in UTF-16 units.
func indentOf(line string) int {
	return tsx.UTF16Len(line[:len(line)-len(jskit.TrimStart(line))])
}

// openQuoteAfter is the quote still open after scanning text, honouring backslash escapes in double quotes and
// doubled quotes in single quotes; "" when none is.
func openQuoteAfter(text string, openQuote string) string {
	open := openQuote
	for index := 0; index < len(text); index++ {
		char := text[index : index+1]
		if open == "" {
			continue
		}
		switch {
		case open == `"` && char == `\`:
			index++
		case char == open && open == "'" && index+1 < len(text) && text[index+1] == '\'':
			index++
		case char == open:
			open = ""
		}
	}
	return open
}

type composeEntry struct {
	key   string
	value string
}

func entryOf(line string) (composeEntry, bool) {
	trimmed := jskit.TrimEnd(line)
	item := ""
	if prefix := listPrefix.Exec(trimmed); prefix != nil {
		item = trimmed[prefix.End():]
	}
	var scalar *jsre.Match
	if item != "" {
		scalar = quotedScalar.Exec(item)
	}
	var match *jsre.Match
	switch {
	case item != "" && scalar != nil:
		match = listEntry.Exec(unquoteScalar(scalar.Groups[0]))
	case item != "":
		match = listEntry.Exec(item)
	default:
		match = mapEntry.Exec(trimmed)
	}
	if match == nil {
		return composeEntry{}, false
	}
	key, rawValue := match.Groups[1], match.Groups[2]
	if quoted := quotedScalar.Exec(rawValue); quoted != nil {
		if value, matched := quoted.Group(1); matched {
			return composeEntry{key, value}, true
		}
		return composeEntry{key, quoted.Groups[2]}, true
	}
	if scalar != nil {
		return composeEntry{key, rawValue}, true
	}
	value := trailingComment.Replace(rawValue, func(*jsre.Match) string { return "" })
	value = quotedWhole.Replace(value, func(whole *jsre.Match) string { return whole.Groups[2] })
	return composeEntry{key, value}, true
}

// serviceRegion is the lines around an environment header that belong to its service, up to the line `end`.
type serviceRegion struct {
	end       int
	datastore bool
	deployed  bool
}

// serviceImages answers regionOf. Headers of one indent in one service share its region, so the service's
// lines are read once instead of once per header.
type serviceImages struct {
	lines []string
	// byIndent is the last region read for each header indent; the headers come in line order.
	byIndent map[int]serviceRegion
}

// regionOf is the service that owns the environment block at headerIndex: whether it runs a stock datastore image, and
// whether it is set up as a deployment.
func (services *serviceImages) regionOf(headerIndex int, headerIndent int) serviceRegion {
	region, known := services.byIndent[headerIndent]
	if !known || headerIndex >= region.end {
		region = readServiceRegion(services.lines, headerIndex, headerIndent)
		services.byIndent[headerIndent] = region
	}
	return region
}

func readServiceRegion(lines []string, headerIndex int, headerIndent int) serviceRegion {
	// A comment line, even at column 0, does not end the service.
	isServiceBoundary := func(line string) bool {
		return jskit.Trim(line) != "" && !strings.HasPrefix(jskit.TrimStart(line), "#") && indentOf(line) < headerIndent
	}
	isSiblingImage := func(line string) bool {
		return indentOf(line) == headerIndent && datastoreImage.Test(line)
	}
	first, end := headerIndex, headerIndex+1
	for first > 0 && !isServiceBoundary(lines[first-1]) {
		first--
	}
	for end < len(lines) && !isServiceBoundary(lines[end]) {
		end++
	}
	service := lines[first:end]
	return serviceRegion{
		end:       end,
		datastore: slices.ContainsFunc(service, isSiblingImage),
		deployed:  slices.ContainsFunc(service, keptRunning.Test) && !slices.ContainsFunc(service, developmentMode.Test),
	}
}

func contextualReasonFor(value string, datastoreService bool, file string) string {
	if datastoreService {
		return localServiceReason
	}
	if file != "" && localDevComposeFile.Test(strings.ReplaceAll(file, `\`, "/")) {
		return localCredentialsReason
	}
	if filesci.IsDefaultPassword(value) {
		return localCredentialsReason
	}
	return ""
}

// CheckCompose is checkCompose.
func CheckCompose(text string, file string) []*rule.Finding {
	var findings []*rule.Finding
	checkEntry := func(entry environmentEntry, service serviceRegion) {
		if !filesci.IsSecretKey(entry.key) || filesci.IsPlaceholderValue(entry.value, entry.key) {
			return
		}
		contextualReason := contextualReasonFor(entry.value, service.datastore, file)
		finding := rule.EmptyFinding().Set("ruleId", "compose-hardcoded-secret").Set("line", entry.line).Set("column", entry.column)
		finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
		finding.Set("message", `Compose environment sets "`+entry.key+`" to a literal value (`+filesci.RedactedValueNote(entry.value)+`). Read it from an env file or a secret instead.`)
		// A `$` means the value, or part of it, comes from the environment.
		if contextualReason == "" && service.deployed && applicationKey.Test(entry.key) &&
			!strings.Contains(entry.value, "$") && !throwawayValue.Test(entry.value) {
			finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.SharedComposeKey)
		}
		findings = append(findings, finding)
	}

	lines := lineBreak.Split(text)
	services := &serviceImages{lines: lines, byIndent: map[int]serviceRegion{}}
	environmentIndent := -1
	service := serviceRegion{}
	multilineIndent := -1
	openQuote := ""
	for index, line := range lines {
		if openQuote != "" {
			openQuote = openQuoteAfter(line, openQuote)
			continue
		}
		if jskit.Trim(line) == "" || strings.HasPrefix(jskit.Trim(line), "#") {
			continue
		}
		indent := indentOf(line)
		if environmentIndent >= 0 && (indent < environmentIndent || (indent == environmentIndent && !sequenceLine.Test(line))) {
			environmentIndent = -1
		}
		if multilineIndent >= 0 {
			if indent > multilineIndent {
				continue
			}
			multilineIndent = -1
		}
		flow := flowEnvironment.Test(line)
		if flow || blockScalarStart.Test(line) {
			multilineIndent = indent
			if !flow && environmentIndent < 0 {
				continue
			}
			owner := service
			if flow {
				owner = services.regionOf(index, indent)
			}
			for _, entry := range yamlEntries(lines, index, indent, flow) {
				checkEntry(entry, owner)
			}
			continue
		}
		if quotedStart := quotedScalarStart.Exec(line); quotedStart != nil {
			openQuote = openQuoteAfter(line[quotedStart.End():], quotedStart.Groups[1])
		}
		if header := environmentHeader.Exec(line); header != nil {
			environmentIndent = tsx.UTF16Len(header.Groups[1])
			service = services.regionOf(index, environmentIndent)
			continue
		}
		if environmentIndent < 0 {
			continue
		}
		if entry, found := entryOf(line); found {
			checkEntry(environmentEntry{key: entry.key, value: entry.value, line: index + 1, column: indent + 1}, service)
		}
	}
	return findings
}
