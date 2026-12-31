package reportfp

// The redaction of false-positive reports. The patterns are run with JavaScript semantics.

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const (
	redactedPath  = "<redacted-path>"
	redactedToken = "<redacted-token>"
)

// What a path on someone's machine starts with: a drive, a UNC share, a file URL, a home or relative prefix, an
// environment variable, or an absolute folder.
const pathRoot = `(?:(?<![A-Za-z])[A-Za-z]:(?=[\\/])|(?<![\w\\])\\\\(?=[^\s\\])|(?<![\w:/.])\/\/(?=[\w.$-]+\/)|\bfile:(?=[\\/])|(?<![\w.])(?:~[\w.-]*|\.{1,2})[\\/]|(?:%\w+%|\$\{?\w+\}?)[\\/]|(?<![\w.<\\/-])\/(?=[\w.@~-]+\/)|(?<![\w\\])\\(?=[\w.-]{2,}\\))`

// An apostrophe between letters belongs to a name such as O'Brien, not to a quotation.
const pathCharacter = `(?:[^\s'"\x60<>|]|(?<=\w)'(?=\w))`

var (
	rootedPath     = jsre.MustCompile(pathRoot+pathCharacter+"*", "g")
	startsWithRoot = jsre.MustCompile("^"+pathRoot, "")
	followingWord  = jsre.MustCompile(`[ \t]+(?!-)(`+pathCharacter+`+)`, "y")
	fileExtension  = jsre.MustCompile(`\.[A-Za-z0-9]{1,10}(?::\d+){0,2}[),.;]*$`, "")
	// A path that stops at a user's own folder may go on with the rest of a name, in any letter case.
	endsAtUserFolder = jsre.MustCompile(`[\\/](?:users|home)[\\/][^\\/]*$`, "i")
	startsUpperCase  = jsre.MustCompile(`^[A-Z(]`, "")
)

const maximumPendingWords = 4

// pathEnd is where the path that matched up to end really ends. Folder names may hold spaces, so following words belong
// to it while they lead to another separator, look like the rest of a name, or finish a user's folder. Each word is
// read once, so this stays linear.
func pathEnd(input *jsre.Input, path string, end int) int {
	committed := end
	last := path
	userFolder := endsAtUserFolder.Test(path)
	position := end
	for pending := 0; pending < maximumPendingWords; pending++ {
		match := followingWord.ExecInput(input, position)
		// The pattern is sticky: a word that does not start here is no continuation.
		if match == nil || match.Index != position {
			break
		}
		position = match.End()
		word := match.Groups[1]
		if startsWithRoot.Test(word) || strings.Contains(word, "://") {
			break
		}
		continuesPath := strings.ContainsAny(word, `\/`)
		nameLike := !fileExtension.Test(last) && (startsUpperCase.Test(word) || fileExtension.Test(word))
		if !continuesPath && !userFolder && !(nameLike && pending == 0) {
			continue
		}
		committed = position
		last = word
		pending = -1
	}
	return committed
}

func redactRootedPaths(text string) string {
	var result strings.Builder
	copied := 0
	input := jsre.NewInput(text)
	for found := rootedPath.ExecInput(input, 0); found != nil; {
		end := pathEnd(input, found.Groups[0], found.End())
		result.WriteString(text[copied:found.Index] + redactedPath)
		copied = end
		found = rootedPath.ExecInput(input, end)
	}
	result.WriteString(text[copied:])
	return result.String()
}

var (
	commonSourceFolder = jsre.MustCompile(
		`^(?:src|apps?|packages|libs?|clients|projects|services|tests?|users|home|dist|modules|internal|cmd|node_modules)$`, "i")
	lineAndColumn  = jsre.MustCompile(`(?::\d+){1,2}$`, "")
	pathSeparator  = jsre.MustCompile(`[\\/]`, "")
	onlyDigits     = jsre.MustCompile(`^\d+$`, "")
	nameWithMarker = jsre.MustCompile(`[-_\d]`, "")
)

// redactRelativePath tells a relative path from prose such as `read/write` or a date.
func redactRelativePath(candidate string) string {
	var segments []string
	trimmed := lineAndColumn.Replace(candidate, func(*jsre.Match) string { return "" })
	for _, segment := range pathSeparator.Split(trimmed) {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	allDigits, marked := true, false
	for _, segment := range segments {
		allDigits = allDigits && onlyDigits.Test(segment)
		marked = marked || nameWithMarker.Test(segment)
	}
	if allDigits {
		return candidate
	}
	first := ""
	if len(segments) > 0 {
		first = segments[0]
	}
	if strings.Contains(candidate, `\`) || strings.HasPrefix(candidate, "@") || len(segments) > 2 ||
		fileExtension.Test(candidate) || commonSourceFolder.Test(first) || marked {
		return redactedPath
	}
	return candidate
}

const (
	secretName   = `(?:token|password|passwd|passphrase|pwd|secret|api[-_]?key|private[-_]?key|access[-_]?key|credential|auth|cookie)`
	quotedOrWord = `(?:"(?:\\[^\r\n]|[^"\\\r\n])*"?|'(?:\\[^\r\n]|[^'\\\r\n])*'?|(?!-)[^\s'"<]+)`
	// The name is checked by a lookahead from the start of the word, so a long word without `=` is read only once.
	secretVariable = `\b(?=[A-Z0-9_]*(?:KEY|TOKEN|SECRET|PASSWORD|PASS|PWD|DSN|AUTH))[A-Z0-9_]+=`
)

// redaction is one replacement; its text may name the groups $1 and $2, as String.prototype.replace does.
type redaction struct {
	pattern     *jsre.Regexp
	replacement string
}

func redacting(pattern, flags, replacement string) redaction {
	return redaction{jsre.MustCompile(pattern, flags), replacement}
}

var quotedSecrets = []redaction{
	// Remove complete quoted assignments before path and token replacements can consume their closing quotes.
	redacting(secretVariable+`(?:"(?:\\[^\r\n]|[^"\\\r\n])*"?|'(?:\\[^\r\n]|[^'\\\r\n])*'?)`, "gi", "<redacted-env>"),
	redacting(`\b((?:proxy-)?authorization["']?[ \t]*[:=][ \t]*["']?)((?:bearer|basic|token|apikey)[ \t]+|digest[ \t]+)?(?!<)[^\s'"]+`, "gi", "$1$2"+redactedToken),
	redacting(`\b((?:set-)?cookie["']?[ \t]*:[ \t]*)[^"'\r\n]+`, "gi", "$1"+redactedToken),
	redacting(`\b(x-[\w-]{0,40}(?:key|token|auth)["']?[ \t]*:[ \t]*)[^\s'"]+`, "gi", "$1"+redactedToken),
	redacting(`(?<![\w-])(--?[\w-]{0,40}?(?:`+secretName+`|key|user)[\w-]{0,40})([ \t]+|=)`+quotedOrWord, "gi", "$1$2"+redactedToken),
}

// Quoted paths run before the URL rule so a credentialed URL inside one cannot eat the closing quote;
// in POSIX paths a backslash before the quote is an escaped quote; in Windows paths it is a trailing separator.
var quotedPathsAndURLs = []redaction{
	redacting(`(['"`+"`"+`])(?:[A-Za-z]:|\\\\)[\\/]?(?:(?!\1)[^\r\n])+\1`, "g", "$1"+redactedPath+"$1"),
	redacting(`(['"`+"`"+`])(?:~|\.{1,2}|file:)?\/(?:\\\1|(?!\1)[^\r\n])+\1`, "g", "$1"+redactedPath+"$1"),
	redacting(`(['"`+"`"+`])[\w.@-]+\\(?:(?!\1)[^\r\n])+\1`, "g", "$1"+redactedPath+"$1"),
	redacting(`(?<![a-z\d+.-])[a-z][a-z\d+.-]*:\/\/[^/\s]+@\S+`, "gi", "<redacted-url>"),
	// `user:password@host` and Git's `user@host:path`, neither of which has a scheme.
	redacting(`(?<![\w.+:-])[\w.+-]+:[^\s/@'"]+@[\w.-]+`, "g", "<redacted-url>"),
	redacting(`(?<![\w.+-])[\w.+-]+@[A-Za-z][\w.-]*:[^\s'"]+`, "g", "<redacted-url>"),
}

var assignmentsAndTokens = []redaction{
	redacting(secretVariable+`(?!=)(?!<redacted-token>)[^\s'"]+`, "gi", "<redacted-env>"),
	// `password: value` and `token = value`; `===` in a code description is not an assignment.
	redacting(`\b(`+secretName+`)(["']?(?:[ \t]*:[ \t]*|[ \t]+=[ \t]*(?!=)))(?!<)`+quotedOrWord, "gi", "$1$2"+redactedToken),
	redacting(`\bBearer[ \t]+(?!<)\S+`, "gi", "Bearer "+redactedToken),
	redacting(`\b(?:gh[pousr]_[A-Za-z0-9_]+|github_pat_[A-Za-z0-9_]+|sk-[A-Za-z0-9_-]{8,}|(?:AKIA|ASIA)[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]+|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*)\b`, "g", redactedToken),
}

var relativePath = jsre.MustCompile(`(?<![\w@./\\-])@?[\w.-]+(?:[\\/][\w.@-]+)+[\\/]?(?::\d+){0,2}`, "g")

var addresses = []redaction{
	redacting(`(?<![\w.%+-])[\w.%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`, "g", "<redacted-email>"),
	// `user@host` without a domain; a package version or tag such as `loadwise@latest` stays.
	redacting(`(?<![\w.%+-])[\w.+-]+@(?!(?:latest|next|beta)\b)[A-Za-z][\w-]*\b`, "g", "<redacted-email>"),
}

var (
	longRun    = jsre.MustCompile(`[A-Za-z0-9+_=]{32,}`, "g")
	hasDigit   = jsre.MustCompile(`\d`, "")
	hasLetter  = jsre.MustCompile(`[A-Za-z]`, "")
	whitespace = jsre.MustCompile(`\s+`, "g")
)

const maximumLength = 400

func redact(text string, redactions []redaction) string {
	for _, step := range redactions {
		text = step.pattern.Replace(text, func(match *jsre.Match) string {
			var references []string
			for number := 1; number < len(match.Groups); number++ {
				references = append(references, "$"+strconv.Itoa(number), match.Groups[number])
			}
			// One pass, so a group's own text is never read as a reference.
			return strings.NewReplacer(references...).Replace(step.replacement)
		})
	}
	return text
}

// Sanitize redacts local paths, credentials and addresses before text is placed in a public issue URL.
func Sanitize(text string) string {
	text = redact(text, quotedSecrets)
	text = redact(text, quotedPathsAndURLs)
	text = redactRootedPaths(text)
	text = redact(text, assignmentsAndTokens)
	text = relativePath.Replace(text, func(match *jsre.Match) string { return redactRelativePath(match.Groups[0]) })
	text = redact(text, addresses)
	// A long run mixing letters and digits is most likely a key under a name nothing above knows.
	text = longRun.Replace(text, func(match *jsre.Match) string {
		if run := match.Groups[0]; !hasDigit.Test(run) || !hasLetter.Test(run) {
			return run
		}
		return redactedToken
	})
	text = whitespace.Replace(text, func(*jsre.Match) string { return " " })
	return jskit.Slice(jskit.Trim(text), 0, maximumLength)
}
