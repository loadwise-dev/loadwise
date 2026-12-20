// Port of lib/security/files/nginx.ts.
//
// Web server configuration checks for Nginx (nginx.conf, *.conf under nginx/ or conf.d/) and Apache (httpd.conf,
// apache2.conf, .htaccess). Directive names of the two servers do not overlap, so every candidate file is read with
// both grammars.
package filesnginx

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesindex"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	directoryListingRule = "web-server-directory-listing"
	versionRule          = "web-server-version-exposed"
	legacyTlsRule        = "web-server-legacy-tls"
	proxyHostRule        = "nginx-proxy-pass-request-host"
)

// The patterns that end in `$` are tested through endsAtTextEnd: the regexp engine lets `$` match before a final line
// feed, JavaScript's `$` (without the m flag) does not.
var (
	configName       = jsre.MustCompile(`(?:^|\/)(?:(?:nginx|httpd|apache2?)(?:\.[\w-]+)*\.conf(?:\.template)?|\.htaccess)$`, "i")
	configFolderFile = jsre.MustCompile(`(?:^|\/)(?:nginx|conf\.d|sites-(?:available|enabled)|apache2?|httpd)\/(?:[^/]+\/)*[^/]+\.conf(?:\.template)?$`, "i")
	legacyProtocols  = jskit.NewSet("sslv2", "sslv3", "tlsv1", "tlsv1.1")
	// Nginx variables that hold request text: headers, query arguments, cookies, and the Host value ($hostname, the
	// machine's own name, is not one of them).
	requestVariable     = jsre.MustCompile(`\$\{?(host|http_\w+|arg_\w+|cookie_\w+)(?!\w)\}?`, "i")
	proxyTarget         = jsre.MustCompile(`^(?:(?:[a-z]+|\$\{?scheme\}?):\/\/)?`, "i")
	literalServerName   = jsre.MustCompile(`^[a-z0-9-]+(?:\.[a-z0-9-]+)+$`, "i")
	exposingTokens      = jskit.NewSet("full", "os", "min", "minor", "minimal")
	apacheDirectives    = jskit.NewSet("options", "servertokens", "sslprotocol", "header")
	apacheHeaderActions = jskit.NewSet("set", "add", "append", "merge")
	originVariable      = jsre.MustCompile(`^\$\{?http_origin\}?$`, "i")
	// Origin regex checks: an alternative starting at the scheme cannot match inside another origin, and a `.*` or `.+`
	// not followed by `\.` lets any text complete the host (`evilexample.com`, or every origin for `^https://.*$`). A
	// leading inline option such as `(?i)` is skipped.
	inlineOptions    = jsre.MustCompile(`^\(\?[a-z]+\)`, "i")
	startsWithScheme = jsre.MustCompile(`^\(?https?`, "i")
	hostWildcard     = jsre.MustCompile(`(?<!\\)(?:\.|\[\^\/\])[*+](?!\\\.)`, "")
	// A wildcard followed by just one label (such as .com) has no fixed domain owner.
	wildcardWithOnlyTld = jsre.MustCompile(`(?<!\\)(?:\.|\[\^\/\])[*+]\\\.[a-z0-9-]+(?=\$|:|\(:)`, "i")
	// Map entries that configure the map instead of matching a value.
	mapParameters = jskit.NewSet("hostnames", "volatile", "include")

	variableNamePattern  = jsre.MustCompile(`^\$\{?(\w+)\}?$`, "")
	tildePattern         = jsre.MustCompile(`^~\*?$`, "")
	hostVariablePattern  = jsre.MustCompile(`^(?:host|http_host)$`, "i")
	apacheIndexesPattern = jsre.MustCompile(`^\+?(?:indexes|all)$`, "i")
	apacheNoIndexes      = jsre.MustCompile(`^-indexes$`, "i")
	apacheHeaderScope    = jsre.MustCompile(`^(?:always|onsuccess)$`, "i")
	apacheWordPattern    = jsre.MustCompile(`"((?:[^"\\]|\\.)*)"|'([^']*)'|(\S+)`, "g")
)

// Real configurations nest a few levels; deeper braces are not tracked as blocks.
const maxBlockDepth = 64

// endsAtTextEnd is pattern.test(text) for a pattern whose `$` must mean the very end of the text.
func endsAtTextEnd(pattern *jsre.Regexp, text string) bool {
	return pattern.Test(text) && !strings.HasSuffix(text, "\n")
}

// IsWebServerConfig is isWebServerConfig of nginx.ts.
func IsWebServerConfig(file string) bool {
	normalized := system.NormalizeSlashes(file)
	return endsAtTextEnd(configName, normalized) || endsAtTextEnd(configFolderFile, normalized)
}

// directive is the Directive of nginx.ts.
type directive struct {
	name   string
	args   []string
	line   int
	column int
	parent *directive
	// children keeps the directives in source order.
	children []*directive
	// server and location are the nearest enclosing blocks, copied from the parent when the directive is created so
	// no check walks up a deeply nested file.
	server   *directive
	location *directive
}

func childOf(block *directive, name string, args []string, line int, column int) *directive {
	child := &directive{name: name, args: args, line: line, column: column, parent: block}
	if block.name == "server" {
		child.server = block
	} else {
		child.server = block.server
	}
	if block.name == "location" {
		child.location = block
	} else {
		child.location = block.location
	}
	return child
}

// argument is args[index] with the TypeScript's `?? ”`.
func (d *directive) argument(index int) string {
	if index < len(d.args) {
		return d.args[index]
	}
	return ""
}

// nginxReader reads Nginx words, directives and blocks in one pass; quotes, `#` comments and `${var}` are honoured,
// and an unbalanced `}` is ignored. It walks code points; columns count UTF-16 units like the TypeScript's string
// indexes.
type nginxReader struct {
	text []rune
	// units[index] is the UTF-16 offset of text[index]; the last entry is the length.
	units []int
	root  *directive
	block *directive
	depth int
	// flattenedBlocks counts braces past maxBlockDepth, read as plain statement ends so they cost no block objects.
	flattenedBlocks int
	words           []string
	hasStart        bool
	startLine       int
	startColumn     int
	word            strings.Builder
	inWord          bool
	line            int
	lineStart       int
}

func newNginxReader(text string) *nginxReader {
	runes := []rune(text)
	units := make([]int, len(runes)+1)
	for index, character := range runes {
		units[index+1] = units[index] + 1
		if character > 0xFFFF {
			units[index+1]++
		}
	}
	root := &directive{}
	return &nginxReader{text: runes, units: units, root: root, block: root, line: 1}
}

func (r *nginxReader) read() *directive {
	for index := 0; index < len(r.text); index++ {
		index = r.readAt(index)
	}
	return r.root
}

func isAsciiSpace(character rune) bool {
	return character == ' ' || character == '\t' || character == '\r' || character == '\f' || character == '\v'
}

// readAt handles the character at index and returns the index of the last character it consumed.
func (r *nginxReader) readAt(index int) int {
	character := r.text[index]
	switch {
	case character == '\n':
		r.endWord()
		r.newLine(index)
	case character == '"' || character == '\'':
		return r.readQuoted(index, character)
	case character == '#' && !r.inWord:
		return r.lineEnd(index)
	case character == ';':
		r.endStatement(false)
	case character == '{' && !(r.inWord && strings.HasSuffix(r.word.String(), "$")):
		r.endStatement(true)
	case character == '}':
		r.closeBlock()
	case isAsciiSpace(character):
		r.endWord()
	default:
		return r.readWordCharacter(index, character)
	}
	return index
}

func (r *nginxReader) newLine(index int) {
	r.line++
	r.lineStart = index + 1
}

func (r *nginxReader) lineEnd(index int) int {
	for end := index; end < len(r.text); end++ {
		if r.text[end] == '\n' {
			return end - 1
		}
	}
	return len(r.text) - 1
}

func (r *nginxReader) readQuoted(index int, quote rune) int {
	r.beginWord(index)
	cursor := index + 1
	for ; cursor < len(r.text) && r.text[cursor] != quote; cursor++ {
		// Nginx drops the backslash only before a quote or a backslash; regexes keep `\.` as written.
		if r.text[cursor] == '\\' && cursor+1 < len(r.text) && (r.text[cursor+1] == quote || r.text[cursor+1] == '\\') {
			cursor++
		}
		if r.text[cursor] == '\n' {
			r.newLine(cursor)
		}
		r.word.WriteRune(r.text[cursor])
	}
	return cursor
}

func (r *nginxReader) readWordCharacter(index int, character rune) int {
	r.beginWord(index)
	r.word.WriteRune(character)
	if character != '{' {
		return index
	}
	// `${name}` stays one word.
	cursor := index + 1
	for cursor < len(r.text) && r.text[cursor] != '}' && r.text[cursor] != '\n' {
		cursor++
	}
	r.word.WriteString(string(r.text[index+1 : cursor]))
	if cursor < len(r.text) && r.text[cursor] == '}' {
		r.word.WriteByte('}')
	}
	return cursor
}

func (r *nginxReader) endWord() {
	if r.inWord {
		r.words = append(r.words, r.word.String())
	}
	r.word.Reset()
	r.inWord = false
}

func (r *nginxReader) beginWord(index int) {
	if len(r.words) == 0 && !r.inWord {
		r.hasStart = true
		r.startLine = r.line
		r.startColumn = r.units[index] - r.units[r.lineStart] + 1
	}
	r.inWord = true
}

func (r *nginxReader) endStatement(requestsBlock bool) {
	r.endWord()
	opensBlock := requestsBlock && r.depth < maxBlockDepth
	if requestsBlock && !opensBlock {
		r.flattenedBlocks++
	}
	if opensBlock {
		r.depth++
	}
	if len(r.words) > 0 && r.hasStart {
		child := childOf(r.block, r.words[0], r.words[1:], r.startLine, r.startColumn)
		r.block.children = append(r.block.children, child)
		if opensBlock {
			r.block = child
		}
	} else if opensBlock {
		anonymous := childOf(r.block, "", nil, r.line, 1)
		r.block.children = append(r.block.children, anonymous)
		r.block = anonymous
	}
	r.words = nil
	r.hasStart = false
}

func (r *nginxReader) closeBlock() {
	r.endStatement(false)
	if r.flattenedBlocks > 0 {
		r.flattenedBlocks--
		return
	}
	if r.block == r.root {
		return
	}
	r.depth--
	if r.block.parent != nil {
		r.block = r.block.parent
	} else {
		r.block = r.root
	}
}

func parseNginx(text string) *directive {
	return newNginxReader(text).read()
}

func directivesOf(root *directive) []*directive {
	var all []*directive
	pending := make([]*directive, 0, len(root.children))
	for index := len(root.children) - 1; index >= 0; index-- {
		pending = append(pending, root.children[index])
	}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		all = append(all, current)
		for index := len(current.children) - 1; index >= 0; index-- {
			pending = append(pending, current.children[index])
		}
	}
	return all
}

// hostReason: only a server block that can receive arbitrary Host values (the default server, or one with a wildcard,
// regex or catch-all name) lets the client choose $host. The second result is false where the TypeScript returns
// undefined.
func hostReason(current *directive) (string, bool) {
	server := current.server
	if server == nil {
		return "", false
	}
	var names []string
	for _, child := range server.children {
		if child.name == "server_name" {
			names = append(names, child.args...)
		}
	}
	for _, child := range server.children {
		if child.name != "listen" {
			continue
		}
		for _, argument := range child.args {
			if argument == "default_server" || argument == "default" {
				return "", false
			}
		}
	}
	if len(names) == 0 {
		return "", false
	}
	for _, name := range names {
		if !endsAtTextEnd(literalServerName, name) {
			return "", false
		}
	}
	return "The server block matches only its listed server_name values unless it is the default server for its port.", true
}

// regexCapture is /^\$\{?([1-9])\}?(?=$|[/:$?])/.exec(host)?.[1]: a numbered capture such as `$1` or `${2}`, followed
// by the end of the text or one of `/:$?`.
func regexCapture(host string) (string, bool) {
	if !strings.HasPrefix(host, "$") {
		return "", false
	}
	rest := strings.TrimPrefix(host[1:], "{")
	if rest == "" || rest[0] < '1' || rest[0] > '9' {
		return "", false
	}
	digit := rest[:1]
	after := rest[1:]
	endsOrSeparator := func(text string) bool {
		return text == "" || strings.ContainsRune("/:$?", rune(text[0]))
	}
	if strings.HasPrefix(after, "}") && endsOrSeparator(after[1:]) {
		return digit, true
	}
	if endsOrSeparator(after) {
		return digit, true
	}
	return "", false
}

// pathCapture: a numbered capture of a regex location holds part of the request path, which the client chooses.
func pathCapture(current *directive, host string) (string, bool) {
	capture, found := regexCapture(host)
	if !found {
		return "", false
	}
	locationKind := ""
	if current.location != nil {
		locationKind = current.location.argument(0)
	}
	if endsAtTextEnd(tildePattern, locationKind) {
		return capture, true
	}
	return "", false
}

func checkProxyPass(current *directive) model.FileFinding {
	target := current.argument(0)
	host := target
	if match := proxyTarget.Exec(target); match != nil {
		host = target[len(match.Groups[0]):]
	}
	if separator := strings.IndexAny(host, "/:?#"); separator >= 0 {
		host = host[:separator]
	}
	variable := ""
	if match := requestVariable.Exec(host); match != nil {
		variable, _ = match.Group(1)
	}
	if variable == "" {
		captured, found := pathCapture(current, host)
		if !found {
			return nil
		}
		variable = captured
	}
	contextualReason := ""
	if endsAtTextEnd(hostVariablePattern, variable) {
		contextualReason, _ = hostReason(current)
	}
	finding := rule.EmptyFinding().Set("ruleId", proxyHostRule).Set("line", current.line).Set("column", current.column)
	finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
	finding.Set("message", "proxy_pass uses the client-controlled value $"+variable+" in its upstream host. The client may be able to redirect requests to unintended services. Proxy to a fixed upstream or a map of allowed hosts.")
	return finding
}

// variableName is variableName of nginx.ts; the second result is false where the TypeScript returns undefined.
func variableName(word string) (string, bool) {
	if strings.HasSuffix(word, "\n") {
		return "", false
	}
	match := variableNamePattern.Exec(word)
	if match == nil {
		return "", false
	}
	name, _ := match.Group(1)
	return jskit.ToLowerCase(name), true
}

// conditionWords are the words of an `if` condition without the parentheses the reader keeps on the first and last.
func conditionWords(args []string) []string {
	var words []string
	for index, argument := range args {
		opened := argument
		if index == 0 {
			opened = strings.TrimPrefix(argument, "(")
		}
		if index == len(args)-1 {
			opened = strings.TrimSuffix(opened, ")")
		}
		if opened != "" {
			words = append(words, opened)
		}
	}
	return words
}

// jsSlice is characters.slice(start, end) for an end within range.
func jsSlice(characters []rune, start int, end int) string {
	if start >= end || start >= len(characters) {
		return ""
	}
	return string(characters[start:end])
}

// regexBranches are the top-level alternatives of a regex, after removing one group around the whole pattern. It
// walks code points, which equal the TypeScript's characters for everything it tests.
func regexBranches(regex string, unwrap bool) []string {
	characters := []rune(regex)
	var branches []string
	depth := 0
	inClass := false
	start := 0
	outerGroupEnd := -1
	for index := 0; index < len(characters); index++ {
		character := characters[index]
		switch {
		case character == '\\':
			index++
		case inClass:
			inClass = character != ']'
		case character == '[':
			inClass = true
		case character == '(':
			depth++
		case character == ')':
			depth--
			if depth == 0 && characters[0] == '(' && outerGroupEnd < 0 {
				outerGroupEnd = index
			}
		case character == '|' && depth == 0:
			branches = append(branches, jsSlice(characters, start, index))
			start = index + 1
		}
	}
	if unwrap && len(branches) == 0 && outerGroupEnd == len(characters)-1 {
		return regexBranches(jsSlice(characters, 1, len(characters)-1), false)
	}
	return append(branches, jsSlice(characters, start, len(characters)))
}

// endsWithUnescapedDollar is /(?<!\\)\$$/.test(branch).
func endsWithUnescapedDollar(branch string) bool {
	if !strings.HasSuffix(branch, "$") {
		return false
	}
	return len(branch) == 1 || branch[len(branch)-2] != '\\'
}

// isAnchoredOriginRegex is true when every alternative ends with `$` and starts with `^` or a scheme, with no `.*`
// running into a host name, so `evil-example.com` and `example.com.evil.net` cannot match.
func isAnchoredOriginRegex(regex string) bool {
	stripped := inlineOptions.Replace(regex, func(*jsre.Match) string { return "" })
	for _, branch := range regexBranches(stripped, true) {
		anchored := strings.HasPrefix(branch, "^") || startsWithScheme.Test(branch)
		if !(anchored && endsWithUnescapedDollar(branch) && !hostWildcard.Test(branch) && !wildcardWithOnlyTld.Test(branch)) {
			return false
		}
	}
	return true
}

// wordAt is words[index] with the TypeScript's default of ”.
func wordAt(words []string, index int) string {
	if index < len(words) {
		return words[index]
	}
	return ""
}

// testsListedOrigins is true for a test that passes only listed origins: $http_origin compared (or, negated, rejected)
// with `=` or an anchored regex.
func testsListedOrigins(words []string, negated bool) bool {
	subject, operator, pattern := wordAt(words, 0), wordAt(words, 1), wordAt(words, 2)
	if !endsAtTextEnd(originVariable, subject) || pattern == "" || strings.HasPrefix(operator, "!") != negated {
		return false
	}
	comparison := strings.TrimPrefix(operator, "!")
	return comparison == "=" || (endsAtTextEnd(tildePattern, comparison) && isAnchoredOriginRegex(pattern))
}

// originVariables holds the variables that reflect the request origin and the variables that only a listed origin
// makes true.
type originVariables struct {
	reflecting map[string]bool
	trusted    map[string]bool
}

// classifyOriginMap: a map from $http_origin reflects any origin when a default or unanchored entry copies
// $http_origin, and is a trusted check when every such entry yields an empty value or 0.
func classifyOriginMap(mapDirective *directive, variables *originVariables) {
	target, found := variableName(mapDirective.argument(1))
	if !found {
		return
	}
	var values []string
	for _, child := range mapDirective.children {
		if mapParameters.Has(child.name) {
			continue
		}
		unlisted := child.name == "default"
		if !unlisted && strings.HasPrefix(child.name, "~") {
			regex := strings.TrimPrefix(strings.TrimPrefix(child.name, "~"), "*")
			unlisted = !isAnchoredOriginRegex(regex)
		}
		if unlisted {
			values = append(values, child.args...)
		}
	}
	for _, value := range values {
		if endsAtTextEnd(originVariable, value) {
			variables.reflecting[target] = true
			return
		}
	}
	for _, value := range values {
		if value != "" && value != "0" {
			return
		}
	}
	variables.trusted[target] = true
}

// flagValues are the values flags are set to outside listed-origin blocks, and the flags given a true value there.
type flagValues struct {
	values *jskit.Map[string, *jskit.Set[string]]
	truthy map[string]bool
}

func newFlagValues() *flagValues {
	return &flagValues{values: jskit.NewMap[string, *jskit.Set[string]](), truthy: map[string]bool{}}
}

// passesElsewhere is true when a value the flag gets for any origin passes the `if` test: `= value` matches it, and a
// plain test passes anything but empty and 0. Other comparisons are not modelled.
func passesElsewhere(words []string, elsewhere *flagValues) bool {
	name, _ := variableName(wordAt(words, 0))
	if len(words) > 1 && words[1] == "=" {
		set, found := elsewhere.values.Get(name)
		return found && set.Has(wordAt(words, 2))
	}
	return len(words) < 2 && elsewhere.truthy[name]
}

// listedOriginBlocks are the blocks where only listed origins arrive: inside an `if` that matches them, or one that
// tests a trusted variable, and blocks holding an `if` that returns for every other origin. A variable set inside such
// a block becomes trusted. A value it is also set to elsewhere reaches every origin, so a test that this value (or, for
// a plain test, any value but empty and 0) passes is not trusted. A `set` in an outer block runs before a nested `if`
// wherever it is written, so the values a first pass finds are applied again in a second one.
func listedOriginBlocks(directives []*directive, variables *originVariables) map[*directive]bool {
	guarded := map[*directive]bool{}
	for _, current := range directives {
		var words []string
		if current.name == "if" {
			words = conditionWords(current.args)
		}
		returns := false
		for _, child := range current.children {
			if child.name == "return" {
				returns = true
			}
		}
		if returns && testsListedOrigins(words, true) {
			guarded[current.parent] = true
		}
	}
	_, firstElsewhere := flagPass(directives, variables, guarded, newFlagValues())
	blocks, _ := flagPass(directives, variables, guarded, firstElsewhere)
	return blocks
}

// flagPass is one pass in document order, which reaches each block before its children. It returns the blocks and the
// values flags get elsewhere.
func flagPass(directives []*directive, variables *originVariables, guarded map[*directive]bool, known *flagValues) (map[*directive]bool, *flagValues) {
	blocks := map[*directive]bool{}
	for block := range guarded {
		blocks[block] = true
	}
	elsewhere := newFlagValues()
	for _, current := range directives {
		inListed := blocks[current.parent]
		var words []string
		if current.name == "if" {
			words = conditionWords(current.args)
		}
		tested, _ := variableName(wordAt(words, 0))
		testsTrusted := variables.trusted[tested] && !passesElsewhere(words, known) && !passesElsewhere(words, elsewhere)
		if inListed || testsListedOrigins(words, false) || testsTrusted {
			blocks[current] = true
		}
		flag, hasFlag := "", false
		if current.name == "set" {
			flag, hasFlag = variableName(current.argument(0))
		}
		value := current.argument(1)
		if hasFlag && inListed {
			variables.trusted[flag] = true
		} else if hasFlag {
			set, found := elsewhere.values.Get(flag)
			if !found {
				set = jskit.NewSet[string]()
			}
			set.Add(value)
			elsewhere.values.Set(flag, set)
			if value != "" && value != "0" {
				elsewhere.truthy[flag] = true
			}
		}
	}
	return blocks, elsewhere
}

func nginxHeaderFindings(directives []*directive) []model.FileFinding {
	variables := &originVariables{reflecting: map[string]bool{}, trusted: map[string]bool{}}
	for _, current := range directives {
		if current.name == "map" && endsAtTextEnd(originVariable, current.argument(0)) {
			classifyOriginMap(current, variables)
		}
	}
	listedOrigins := listedOriginBlocks(directives, variables)
	byBlock := jskit.NewMap[*directive, []filesindex.ConfiguredHeader]()
	for _, current := range directives {
		if current.name != "add_header" || len(current.args) < 2 {
			continue
		}
		headers, _ := byBlock.Get(current.parent)
		column := current.column
		headers = append(headers, filesindex.ConfiguredHeader{Name: current.args[0], Value: current.args[1], Line: current.line, Column: &column})
		byBlock.Set(current.parent, headers)
	}
	reflects := func(value string) bool {
		if endsAtTextEnd(originVariable, value) {
			return true
		}
		name, _ := variableName(value)
		return variables.reflecting[name]
	}
	var findings []model.FileFinding
	byBlock.Each(func(block *directive, headers []filesindex.ConfiguredHeader) {
		findings = append(findings, filesindex.CheckConfiguredHeaders(headers, func(value string) bool {
			return !listedOrigins[block] && reflects(value)
		})...)
	})
	return findings
}

func newFileFinding(ruleID string, line int, column int, message string) model.FileFinding {
	return rule.EmptyFinding().Set("ruleId", ruleID).Set("line", line).Set("column", column).Set("message", message)
}

func checkNginx(text string) []model.FileFinding {
	directives := directivesOf(parseNginx(text))
	var findings []model.FileFinding
	for _, current := range directives {
		value := ""
		if len(current.args) > 0 {
			value = jskit.ToLowerCase(current.args[0])
		}
		switch {
		case current.name == "autoindex" && len(current.args) > 0 && value == "on":
			findings = append(findings, newFileFinding(directoryListingRule, current.line, current.column,
				"autoindex on lists every file in the served folder, including backups and files nobody linked to. Turn it off unless the folder is meant to be browsed."))
		case current.name == "server_tokens" && len(current.args) > 0 && value == "on":
			findings = append(findings, newFileFinding(versionRule, current.line, current.column,
				"server_tokens on adds the Nginx version to the Server header and error pages, which helps match the server to known vulnerabilities. Use server_tokens off."))
		case current.name == "ssl_protocols":
			var legacy []string
			for _, protocol := range current.args {
				if legacyProtocols.Has(jskit.ToLowerCase(protocol)) {
					legacy = append(legacy, protocol)
				}
			}
			if len(legacy) > 0 {
				findings = append(findings, legacyTlsFinding(legacy, current.line, current.column))
			}
		case current.name == "proxy_pass":
			if finding := checkProxyPass(current); finding != nil {
				findings = append(findings, finding)
			}
		}
	}
	return append(findings, nginxHeaderFindings(directives)...)
}

func legacyTlsFinding(protocols []string, line int, column int) model.FileFinding {
	return newFileFinding(legacyTlsRule, line, column,
		"The TLS configuration enables "+strings.Join(protocols, ", ")+", which are deprecated (RFC 8996) and open to downgrade attacks. Allow only TLSv1.2 and TLSv1.3.")
}

// apacheLegacyProtocols: Apache's `all` always includes TLSv1 and TLSv1.1 (SSLv3 depends on the OpenSSL build), so
// those two count unless a later `-TLSv1` or `-TLSv1.1` removes them.
func apacheLegacyProtocols(args []string) []string {
	enabled := jskit.NewMap[string, string]()
	for _, argument := range args {
		unsigned := argument
		if argument != "" && (argument[0] == '+' || argument[0] == '-') {
			unsigned = argument[1:]
		}
		protocol := jskit.ToLowerCase(unsigned)
		switch {
		case strings.HasPrefix(argument, "-"):
			if protocol == "all" {
				enabled = jskit.NewMap[string, string]()
			} else {
				enabled.Delete(protocol)
			}
		case protocol == "all":
			enabled.Set("tlsv1", "TLSv1")
			enabled.Set("tlsv1.1", "TLSv1.1")
		case legacyProtocols.Has(protocol):
			enabled.Set(protocol, strings.TrimPrefix(argument, "+"))
		}
	}
	return enabled.Values()
}

// apacheWords splits one Apache directive line into words, keeping quoted text together.
func apacheWords(line string) []string {
	var words []string
	for _, match := range apacheWordPattern.All(line) {
		for group := 1; group <= 3; group++ {
			if text, matched := match.Group(group); matched {
				words = append(words, text)
				break
			}
		}
	}
	return words
}

func checkApacheDirective(words []string, line int, column int, headers *[]filesindex.ConfiguredHeader) model.FileFinding {
	var args []string
	if len(words) > 1 {
		args = words[1:]
	}
	directiveName := jskit.ToLowerCase(wordAt(words, 0))
	if directiveName == "options" {
		enablesIndexes, disablesIndexes := false, false
		for _, argument := range args {
			if endsAtTextEnd(apacheIndexesPattern, argument) {
				enablesIndexes = true
			}
			if endsAtTextEnd(apacheNoIndexes, argument) {
				disablesIndexes = true
			}
		}
		if enablesIndexes && !disablesIndexes {
			return newFileFinding(directoryListingRule, line, column,
				"Options enables Indexes, so Apache lists every file in a folder without an index page. Use Options -Indexes unless the folder is meant to be browsed.")
		}
	}
	if directiveName == "servertokens" && len(args) > 0 && exposingTokens.Has(jskit.ToLowerCase(args[0])) {
		return newFileFinding(versionRule, line, column,
			"ServerTokens "+args[0]+" adds the Apache version to the Server header, which helps match the server to known vulnerabilities. Use ServerTokens Prod.")
	}
	if directiveName == "sslprotocol" {
		legacy := apacheLegacyProtocols(args)
		if len(legacy) > 0 {
			return legacyTlsFinding(legacy, line, column)
		}
		return nil
	}
	if directiveName == "header" {
		rest := args
		if endsAtTextEnd(apacheHeaderScope, wordAt(args, 0)) {
			rest = args[1:]
		}
		if len(rest) >= 3 && apacheHeaderActions.Has(jskit.ToLowerCase(rest[0])) {
			*headers = append(*headers, filesindex.ConfiguredHeader{Name: rest[1], Value: rest[2], Line: line, Column: &column})
		}
	}
	return nil
}

// splitLines is text.split(/\r?\n/).
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for index := 0; index < len(lines)-1; index++ {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	return lines
}

func checkApache(text string) []model.FileFinding {
	var findings []model.FileFinding
	sections := []*[]filesindex.ConfiguredHeader{{}}
	var finished []*[]filesindex.ConfiguredHeader
	for index, line := range splitLines(text) {
		trimmed := jskit.Trim(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		column := tsx.UTF16Len(line) - tsx.UTF16Len(jskit.TrimStart(line)) + 1
		if strings.HasPrefix(trimmed, "</") {
			if len(sections) > 1 {
				finished = append(finished, sections[len(sections)-1])
				sections = sections[:len(sections)-1]
			}
			continue
		}
		if strings.HasPrefix(trimmed, "<") {
			sections = append(sections, &[]filesindex.ConfiguredHeader{})
			continue
		}
		// Only the directives this check reads are split into words.
		firstWord := trimmed
		for position, character := range trimmed {
			if jskit.IsWhitespace(character) {
				firstWord = trimmed[:position]
				break
			}
		}
		if !apacheDirectives.Has(jskit.ToLowerCase(firstWord)) {
			continue
		}
		finding := checkApacheDirective(apacheWords(trimmed), index+1, column, sections[len(sections)-1])
		if finding != nil {
			findings = append(findings, finding)
		}
	}
	for _, headers := range append(finished, sections...) {
		findings = append(findings, filesindex.CheckConfiguredHeaders(*headers, nil)...)
	}
	return findings
}

// CheckWebServerConfig is checkWebServerConfig of nginx.ts.
func CheckWebServerConfig(text string) []model.FileFinding {
	findings := append(checkNginx(text), checkApache(text)...)
	jskit.SortStable(findings, func(first, second model.FileFinding) int { return first.Line() - second.Line() })
	return findings
}
