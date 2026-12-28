// package.json script checks: install lifecycle scripts that download code and run it, and scripts that turn off TLS
// certificate verification.
package filesnginx

import (
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
)

const (
	remoteCodeRule = "package-script-remote-code"
	tlsRule        = "package-script-tls-verification-disabled"
)

// Scripts npm, pnpm, Yarn and Bun run on `install` in the project or on a git dependency install.
var lifecycleScripts = []string{"preinstall", "install", "postinstall", "preprepare", "prepare", "postprepare"}

var (
	downloader  = jsre.MustCompile(`\b(?:curl|wget|iwr|irm|Invoke-WebRequest|Invoke-RestMethod)\b`, "i")
	interpreter = jsre.MustCompile(`^(?:(?:ba|z|da|k|fi)?sh|node|python[23]?|perl|ruby|pwsh|powershell|iex|Invoke-Expression)$`, "i")
	// `sh -c "$(curl ...)"`, `node -e "$(wget ...)"`, `eval "$(curl ...)"` and `bash <(curl ...)`.
	evaluatedDownload  = jsre.MustCompile(`(?:(?:(?:^|\s)-[ce]\s+|\beval\s+)["']?(?:\$\(|`+"`"+`)|\b(?:(?:ba|z)?sh|source|\.)\s+<\()\s*(?:[^\s()]*[\\/])?(?:curl|wget)(?:\.exe)?\b`, "i")
	downloadExecutable = jsre.MustCompile(`(?:^|[\\/])(curl|wget)(?:\.exe)?$`, "i")
	tlsDisabled        = jsre.MustCompile(strings.Join([]string{
		`\bNODE_TLS_REJECT_UNAUTHORIZED\s*=\s*["']?0(?!\d)`,
		`\bstrict-?ssl(?:\s*=\s*|\s+)["']?false\b`,
		`--no-strict-ssl\b`,
		`\bhttp\.sslVerify(?:\s*=\s*|\s+)["']?false\b`,
		`\bGIT_SSL_NO_VERIFY\s*=\s*["']?(?:1|true)\b`,
		`--no-check-certificate\b`,
		`--insecure(?![\w-])`,
	}, "|"), "i")
	// curl's short -k, alone or in a flag group such as -fsSLk; case-sensitive because -K reads a config file.
	curlShortFlags = jsre.MustCompile(`^-[a-zA-Z]+$`, "")
	// A > redirect of standard output; 2> and &> are other streams.
	stdoutRedirect  = jsre.MustCompile(`(?:^|[^\d&])>`, "")
	teeStage        = jsre.MustCompile(`^\s*(?:sudo\s+)?tee\b`, "")
	scriptReference = jsre.MustCompile(`\b(?:(?:npm|pnpm|bun)\s+run(?:-script)?|yarn(?:\s+run)?|pnpm)\s+([\w:.-]+)`, "g")

	shortWgetOutput = jsre.MustCompile(`^-[a-zA-Z]*O-$`, "")
	wgetOutputFlag  = jsre.MustCompile(`^-[a-zA-Z]*O$`, "")
	curlOutputFlag  = jsre.MustCompile(`^-[a-zA-Z]*[oO]$`, "")
	curlLongOutput  = jsre.MustCompile(`^--(?:output|remote-name)`, "")
	environmentSet  = jsre.MustCompile(`^[A-Za-z_]\w*=`, "")
	executableSplit = jsre.MustCompile(`[\\/]`, "")
	commandSplit    = jsre.MustCompile(`&&|\|\||[;&\n]`, "")
	curlSplit       = jsre.MustCompile(`[|;&\n]`, "")
	exeSuffix       = jsre.MustCompile(`\.exe$`, "i")
)

const (
	semicolon = ';'
	ampersand = '&'
	pipe      = '|'
	newline   = '\n'
	redirect  = '>'
)

// IsPackageManifest is isPackageManifest.
func IsPackageManifest(file string) bool {
	return file[strings.LastIndexAny(file, `\/`)+1:] == "package.json"
}

var wrapperValueFlags = jskit.NewSet("-u", "--user", "--unset", "-g", "--group", "-C", "--chdir")

func isWindowsSeparator(character byte) bool {
	return character == '\\' || character == '/'
}

// windowsBasename is path.win32.basename(word): the last segment after the drive prefix, ignoring trailing separators.
func windowsBasename(word string) string {
	start := 0
	if len(word) >= 2 && word[1] == ':' && (word[0] >= 'a' && word[0] <= 'z' || word[0] >= 'A' && word[0] <= 'Z') {
		start = 2
	}
	end := len(word)
	for end > start && isWindowsSeparator(word[end-1]) {
		end--
	}
	segmentStart := start
	for index := start; index < end; index++ {
		if isWindowsSeparator(word[index]) {
			segmentStart = index + 1
		}
	}
	return word[segmentStart:end]
}

func executableName(word string) string {
	return jskit.ToLowerCase(exeSuffix.Replace(windowsBasename(word), func(*jsre.Match) string { return "" }))
}

// splitWhitespace is text.trim().split(/\s+/): an empty text gives one empty word.
func splitWhitespace(text string) []string {
	trimmed := jskit.Trim(text)
	if trimmed == "" {
		return []string{""}
	}
	return strings.FieldsFunc(trimmed, jskit.IsWhitespace)
}

func wordOrEmpty(words []string, index int) string {
	if index >= 0 && index < len(words) {
		return words[index]
	}
	return ""
}

func wrappedCommandIndex(words []string) int {
	index := 0
	for index < len(words) {
		wrapper := executableName(words[index])
		if wrapper != "sudo" && wrapper != "env" {
			break
		}
		index++
		for index < len(words) && strings.HasPrefix(words[index], "-") {
			option := words[index]
			index++
			if option == "--" {
				break
			}
			if wrapperValueFlags.Has(option) {
				index++
			}
		}
		for environmentSet.Test(wordOrEmpty(words, index)) {
			index++
		}
	}
	return index
}

// readsProgramFromInput is true when the pipeline stage is an interpreter that reads its program from standard input:
// no script file argument (`sh`, `sudo -E bash`), or an explicit `-s`, `-` or `--`.
func readsProgramFromInput(stage string) bool {
	words := splitWhitespace(stage)
	index := wrappedCommandIndex(words)
	if !interpreter.Test(executableName(wordOrEmpty(words, index))) {
		return false
	}
	for position := index + 1; position < len(words); position++ {
		word := words[position]
		if word == "-s" || word == "-" || word == "--" {
			return true
		}
		if !strings.HasPrefix(word, "-") {
			return false
		}
	}
	return true
}

// streamsDownload is true when a download stage writes the response to standard output. wget saves to a file unless
// given -O-, and curl saves with -o, -O or a > redirect.
func streamsDownload(stage string) bool {
	if stdoutRedirect.Test(stage) {
		return false
	}
	words := splitWhitespace(stage)
	tool := ""
	for _, word := range words {
		if downloadExecutable.Test(word) {
			parts := executableSplit.Split(word)
			tool = jskit.ToLowerCase(parts[len(parts)-1])
			break
		}
	}
	toStdout := func(index int) bool {
		next := wordOrEmpty(words, index+1)
		return next == "-" || next == "/dev/stdout"
	}
	if strings.HasPrefix(tool, "wget") {
		for index, word := range words {
			if shortWgetOutput.Test(word) || word == "--output-document=-" ||
				((wgetOutputFlag.Test(word) || word == "--output-document") && toStdout(index)) {
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(tool, "curl") {
		for index, word := range words {
			if (curlOutputFlag.Test(word) || curlLongOutput.Test(word)) && !toStdout(index) {
				return false
			}
		}
		return true
	}
	return true
}

// runsDownloadedCode pipes a download into an interpreter within one command: `curl ... | sh`, `wget -O- ... | sudo
// bash`, also through `|&` and `tee`, which pass the downloaded bytes on.
func runsDownloadedCode(script string) bool {
	if evaluatedDownload.Test(script) {
		return true
	}
	for _, command := range commandSplit.Split(strings.ReplaceAll(script, "|&", "|")) {
		carriesDownload := false
		for _, stage := range strings.Split(command, "|") {
			if carriesDownload && readsProgramFromInput(stage) {
				return true
			}
			if downloader.Test(stage) {
				carriesDownload = streamsDownload(stage)
			} else {
				carriesDownload = carriesDownload && teeStage.Test(stage)
			}
		}
	}
	return false
}

// curlWordIndex is the first word that runs `curl`, -1 without one.
func curlWordIndex(words []string) int {
	for index, word := range words {
		match := downloadExecutable.Exec(word)
		if match == nil {
			continue
		}
		if name, _ := match.Group(1); jskit.ToLowerCase(name) == "curl" {
			return index
		}
	}
	return -1
}

// runsInsecureCurl goes word by word, so a script repeating `curl` many times is still scanned in linear time.
func runsInsecureCurl(script string) bool {
	for _, command := range curlSplit.Split(script) {
		words := splitWhitespace(command)
		curl := curlWordIndex(words)
		if curl < 0 {
			continue
		}
		for _, word := range words[curl+1:] {
			if strings.Contains(word, "k") && curlShortFlags.Test(word) {
				return true
			}
		}
	}
	return false
}

// redirectsOutput looks for an unquoted `>` between two UTF-16 offsets of the script.
func redirectsOutput(script []uint16, states []uint8, start int, end int) bool {
	for index := start; index < end; index++ {
		if script[index] == redirect && secmisc.IsUnquoted(states, index) {
			return true
		}
	}
	return false
}

func isCommandSeparator(unit uint16) bool {
	return unit == semicolon || unit == ampersand || unit == pipe || unit == newline
}

// withoutPrintedText is the script without its echo and printf commands: `echo "then run curl ... | sh"` only prints
// the words. A command whose output is piped or redirected, such as `echo strict-ssl=false >> .npmrc`, or that holds a
// command substitution still acts, so it stays. It works on UTF-16 units, like the quote states.
func withoutPrintedText(script string) string {
	var substitutions []secmisc.Substitution
	states := secmisc.QuoteStates(script, &substitutions)
	units := utf16.Encode([]rune(script))
	var kept []uint16
	// Later checks split commands on shell operators. Quoted and escaped ones are data.
	masked := make([]uint16, len(units))
	for index, unit := range units {
		masked[index] = unit
		if (isCommandSeparator(unit) || unit == redirect) && !secmisc.IsUnquoted(states, index) {
			masked[index] = '_'
		}
	}
	commandStart := 0
	nextSubstitution := 0
	for index := 0; index <= len(units); index++ {
		atEnd := index == len(units)
		if !atEnd && !isCommandSeparator(masked[index]) {
			continue
		}
		substitutes := false
		for ; nextSubstitution < len(substitutions) && substitutions[nextSubstitution].Start < index; nextSubstitution++ {
			substitutes = true
		}
		command := masked[commandStart:index]
		piped := !atEnd && units[index] == pipe && !(index+1 < len(units) && units[index+1] == pipe)
		printed := !piped && !substitutes &&
			secmisc.PrintsArguments.Test(string(utf16.Decode(command))) &&
			!redirectsOutput(units, states, commandStart, index)
		if !printed {
			kept = append(kept, command...)
		}
		if !atEnd {
			kept = append(kept, units[index])
		}
		commandStart = index + 1
	}
	return string(utf16.Decode(kept))
}

// scriptEntry is the `{ value, line, column }` of a script.
type scriptEntry struct {
	value  string
	line   int
	column int
}

// installScripts are the lifecycle script names, plus the scripts they start with `npm run <name>` and similar, mapped
// to the lifecycle script that reaches them.
func installScripts(scripts *jskit.Map[string, scriptEntry]) *jskit.Map[string, string] {
	reached := jskit.NewMap[string, string]()
	var pending []string
	for _, name := range lifecycleScripts {
		if !scripts.Has(name) {
			continue
		}
		reached.Set(name, name)
		pending = append(pending, name)
	}
	for len(pending) > 0 {
		name := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entry, _ := scripts.Get(name)
		for _, match := range scriptReference.All(entry.value) {
			target, _ := match.Group(1)
			if !scripts.Has(target) || reached.Has(target) {
				continue
			}
			origin, found := reached.Get(name)
			if !found {
				origin = name
			}
			reached.Set(target, origin)
			pending = append(pending, target)
		}
	}
	return reached
}

// CheckPackageScripts is checkPackageScripts.
func CheckPackageScripts(file string, text string) []model.FileFinding {
	scriptsValue := filesci.Member(filesci.ParseJsonValue(file, text), "scripts")
	if scriptsValue == nil || scriptsValue.Kind != filesci.JsonObject {
		return []model.FileFinding{}
	}
	scripts := jskit.NewMap[string, scriptEntry]()
	scriptsValue.Entries.Each(func(name string, value *filesci.JsonValue) {
		if value.Kind == filesci.JsonString {
			scripts.Set(name, scriptEntry{value: withoutPrintedText(value.Value), line: value.Line, column: value.Column})
		}
	})
	install := installScripts(scripts)
	findings := []model.FileFinding{}
	scripts.Each(func(name string, entry scriptEntry) {
		lifecycle, reachedByInstall := install.Get(name)
		if reachedByInstall && runsDownloadedCode(entry.value) {
			via := ""
			if lifecycle != name {
				via = ` through "` + lifecycle + `"`
			}
			findings = append(findings, rule.EmptyFinding().
				Set("ruleId", remoteCodeRule).Set("line", entry.line).Set("column", entry.column).
				Set("message", `The "`+name+`" script runs during install`+via+` and executes code downloaded at that moment, with no checksum or pinned version. Whoever controls the URL or the network path runs code on every machine that installs the package. Vendor the file or verify a checksum before running it.`))
		}
		if tlsDisabled.Test(entry.value) || runsInsecureCurl(entry.value) {
			findings = append(findings, rule.EmptyFinding().
				Set("ruleId", tlsRule).Set("line", entry.line).Set("column", entry.column).
				Set("message", `The "`+name+`" script turns off TLS certificate verification, so anyone on the network path can impersonate the registry or server it contacts. Trust the needed CA with NODE_EXTRA_CA_CERTS or the cafile setting instead.`))
		}
	})
	return findings
}
