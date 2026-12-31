package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	hookPlayerReason     = "Nothing in the markup gives this player a source. The hook that supplies its ref hands it a live stream. Check when that happens and that people can stop it."
	companionFeedReason  = "Nothing in the markup gives this player a source. The script beside this page hands it a live stream later. Check when that happens and that people can stop it."
	scriptedSourceReason = "Nothing in the markup gives this player a source, so only a script can attach one. Check what the scripts of this page play and when."
)

const mediaFile = `["'` + "`" + `][^"'` + "`" + `\n]+\.(?:mp4|m4v|webm|ogv|ogg|mp3|wav|m4a|m3u8)\b`

const assignedStream = `[!?]?\.srcObject\s*=\s*([\w$]+|[^=\s])`

var (
	namedMediaFile = regexp.MustCompile(`(?i)` + mediaFile)
	// An address given to a player, unlike the object address of a stream in older code.
	playerAddress = regexp.MustCompile(`(?i)(?:audio|video|player|media)\w*(?:\.(?:current|value))?[!?]?\.src\s*=([^=][^;\n]*)`)
	inlineScript  = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script`)
)

// sourcelessPlayerReason says why a player without any source in the markup may play nothing, or "".
func sourcelessPlayerReason(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	if hasMarkupSource(element, document) {
		return ""
	}
	if !plainHtmlFile.Test(document.File) {
		if fedByHook(element, context) {
			return hookPlayerReason
		}
		return ""
	}
	companion := withoutComments(companionPageScript(context))
	if playsFile(companion) || slices.ContainsFunc(readablePageScripts(context), playsFile) {
		return ""
	}
	if id, _ := template.StaticAttributeText(element, "id"); id != "" && feedsStreamTo(lookupByID(id), companion) {
		return companionFeedReason
	}
	if loadsScript(document) {
		return scriptedSourceReason
	}
	return ""
}

// playsFile: the script names a media file or gives a player an address, so the page may play something by itself.
func playsFile(script string) bool {
	return namedMediaFile.MatchString(script) || slices.ContainsFunc(playerAddress.FindAllStringSubmatch(script, -1), func(match []string) bool {
		return !strings.Contains(match[1], "createObjectURL") && !emptyValue.MatchString(match[1])
	})
}

var emptyValue = regexp.MustCompile(`^\s*(?:null|undefined|""|'')\s*$`)

// readablePageScripts are the inline scripts of a page and the project files it loads.
func readablePageScripts(context *RuleContext) []string {
	document := context.Document
	var sources []string
	for _, match := range inlineScript.FindAllStringSubmatch(document.Text, -1) {
		sources = append(sources, match[1])
	}
	if context.FileSystem == nil || !isAbsolutePath(document.File) {
		return sources
	}
	for _, script := range document.Memo(pageScriptsKey{}, func() any { return readPageScripts(context) }).([]*pageScript) {
		sources = append(sources, script.source)
	}
	return sources
}

// hasMarkupSource: the markup names something to play, as a written, bound or lazily loaded attribute or as a child, or
// holds an expression that may.
func hasMarkupSource(element *template.MarkupElement, document *template.MarkupDocument) bool {
	namesSource := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.Contains(strings.ToLower(attribute.Name), "src") || namedMediaFile.MatchString(`"`+attribute.Value.Text)
	})
	if namesSource || slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool {
		return !child.IsIntrinsic || child.TagName != "track"
	}) {
		return true
	}
	markup := template.TextFrom(document, element.Line, element.Column)
	opening := openingTag.FindString(markup)
	// A server template can write any attribute into the tag.
	if opening == "" || document.StandaloneHtml && (strings.Contains(opening, "{{") || strings.Contains(opening, "{%")) {
		return true
	}
	if strings.HasSuffix(opening, "/>") {
		return false
	}
	content, _, _ := strings.Cut(markup[len(opening):], "</"+element.TagName)
	return strings.Contains(content, "{")
}

// Read from the source: the element model keeps no name for JSX `ref={name}`.
var refName = regexp.MustCompile(`^<[^<>]*?\sref=(?:\{\s*|["'])([A-Za-z_$][\w$]*)(?:\s*\}|["'])`)

// fedByHook: the ref comes from a hook of the project, whose own code assigns a stream to that ref.
func fedByHook(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	ref := refName.FindStringSubmatch(template.TextFrom(document, element.Line, element.Column))
	if ref == nil || playsFile(document.Text) || writesAddress(ref[1], document.Text) {
		return false
	}
	hook, returned := hookOfRef(ref[1], document.Text)
	if hook == "" {
		return false
	}
	source := withoutComments(hookSource(hook, context))
	if source == "" || playsFile(source) {
		return false
	}
	if returned == "" {
		return handsOverStream(source, `[\w$]`)
	}
	return handsOverStream(source, `(?:^|[^\w$.])`+regexp.QuoteMeta(returned)+`(?:[!?]?\.(?:current|value))`)
}

func writesAddress(ref, script string) bool {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(ref) + `[!?]?\.(?:current|value)[!?]?\.src\s*=[^=]`).MatchString(script)
}

// hookOfRef names the hook the ref comes from and, for a hook that returns several values, the one that is the ref. A
// second declaration of the name could be the one this player uses, so it leaves the hook unknown.
func hookOfRef(ref, script string) (hook, returned string) {
	name := regexp.QuoteMeta(ref)
	declarations := regexp.MustCompile(`(?:\b(?:const|let|var)\s+|\(\s*)(?:\{[^{}]*[^\w$]`+name+`\b[^{}]*\}|`+name+`\b)`).FindAllString(script, -1)
	call := regexp.MustCompile(`\bconst\s+(\{[^{}]*\}|` + name + `)\s*=\s*(use[A-Z]\w*)\s*[(<]`)
	if len(declarations) != 1 {
		return "", ""
	}
	for _, match := range call.FindAllStringSubmatch(script, -1) {
		if match[1] == ref {
			return match[2], ""
		}
		for _, property := range strings.Split(strings.Trim(match[1], "{} \t\r\n"), ",") {
			original, local, renamed := strings.Cut(property, ":")
			if !renamed {
				local = original
			}
			if strings.TrimSpace(local) == ref {
				return match[2], strings.TrimSpace(original)
			}
		}
	}
	return "", ""
}

// hookSource is the code of the imported hook, without the other hooks of its file, or "" when it is not found.
func hookSource(hook string, context *RuleContext) string {
	document := context.Document
	file := document.SourcePath
	if file == "" {
		file = document.File
	}
	file = tspath.NormalizePath(file)
	if context.FileSystem == nil || !isAbsolutePath(file) {
		return ""
	}
	imported := regexp.MustCompile(`\bimport\s[^;"']*\b` + hook + `\b[^;"']*\sfrom\s+["']([^"']+)["']`).FindStringSubmatch(document.Text)
	if imported == nil {
		return ""
	}
	path := resolveModule(context.FileSystem, file, nearestPackage(context.FileSystem, file), imported[1])
	if path == "" {
		return ""
	}
	source, err := system.ReadBoundedSource(context.FileSystem, path, "Hook")
	if err != nil {
		return ""
	}
	declaration := regexp.MustCompile(`\b(?:function|const)\s+` + hook + `\b`).FindStringIndex(source)
	if declaration == nil {
		return ""
	}
	body := source[declaration[0]:]
	if end := declarationEnd.FindStringIndex(body); end != nil {
		body = body[:end[1]]
	}
	return body
}

// The brace that closes a declaration at the start of a line, unlike the one that closes its destructured parameters.
var declarationEnd = regexp.MustCompile(`\n\}\)?;?[ \t\r]*(?:\n|$)`)

// companionPageScript is the script of the same name beside a page, such as `voice.js` for `voice.html`.
func companionPageScript(context *RuleContext) string {
	base, isPage := strings.CutSuffix(tspath.NormalizePath(context.Document.File), ".html")
	if !isPage || context.FileSystem == nil || !tspath.IsRootedDiskPath(base) {
		return coreautofocus.ComponentScript(context)
	}
	source, err := system.ReadBoundedSource(context.FileSystem, base+".js", "Page script")
	if err != nil {
		return coreautofocus.ComponentScript(context)
	}
	return source
}

func lookupByID(id string) string {
	quoted := regexp.QuoteMeta(id)
	return `document\.(?:getElementById\(\s*["']` + quoted + `["']\s*\)|querySelector(?:<[^<>]*>)?\(\s*["']#` + quoted + `["']\s*\))`
}

const lookupOfVideo = `document\.querySelector(?:<[^<>]*>)?\(\s*["']video["']\s*\)`

// feedsStreamTo: the script assigns a stream to the element it looks up, directly or through a variable.
func feedsStreamTo(lookup, script string) bool {
	if !strings.Contains(script, ".srcObject") {
		return false
	}
	if handsOverStream(script, lookup) {
		return true
	}
	holder := regexp.MustCompile(`([A-Za-z_$][\w$]*)(?:\s*:[^=;\n]+)?\s*=\s*` + lookup).FindStringSubmatch(script)
	return holder != nil && handsOverStream(script, `(?:^|[^\w$.])`+regexp.QuoteMeta(holder[1]))
}

// handsOverStream: the script assigns a stream to the receiver. Assigning null only takes one away.
func handsOverStream(script, receiver string) bool {
	assignments := regexp.MustCompile(receiver+assignedStream).FindAllStringSubmatch(script, -1)
	return slices.ContainsFunc(assignments, func(match []string) bool {
		return match[1] != "null" && match[1] != "undefined"
	})
}

// loadsScript: the page runs a script, unlike data and templates that only sit in a script element.
func loadsScript(document *template.MarkupDocument) bool {
	return slices.ContainsFunc(template.WalkElements(document.Roots), func(element *template.MarkupElement) bool {
		return element.TagName == "script" && (classicScriptType(element) || template.IsStaticValue(element, "type", "module"))
	})
}

// feedsOnlyVideo: the script picks up the one video of this document and assigns a stream to it.
func feedsOnlyVideo(element *template.MarkupElement, script string, document *template.MarkupDocument) bool {
	if element.TagName != "video" || !feedsStreamTo(lookupOfVideo, script) || playsFile(script) || hasMarkupSource(element, document) {
		return false
	}
	videos := 0
	for _, other := range template.WalkElements(document.Roots) {
		if other.TagName == "video" {
			videos++
		}
	}
	return videos == 1
}
