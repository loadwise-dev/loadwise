package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// A mark is code that one tool writes in every output and that nobody types. A tool that people can also use by hand
// needs a second piece.
type toolMark struct {
	needle  string
	pattern *regexp.Regexp
}

var (
	bundleMarks = []toolMark{
		{"__webpack_require__", regexp.MustCompile(`(?m)^[ \t/*!-]*function __webpack_require__\(|^/\*{3,}/`)},
		{"webpackChunk", regexp.MustCompile(`\(\s*(?:self|window|globalThis|this)(?:\.|\[["'])webpackChunk[\w$-]*(?:["']\])?\s*=`)},
		{"webpackJsonp", regexp.MustCompile(`\(?window(?:\.|\[["'])webpackJsonp[\w$-]*(?:["']\])?\s*=`)},
		// Browserify opens each module table with a numbered function and closes it with the module's requires.
		{"[function", regexp.MustCompile(`\(\{\s*["']?[\w./@-]+["']?\s*:\s*\[\s*function\s*\(\s*(?:require|_dereq_|\w)\s*,\s*(?:module|\w)\s*,\s*(?:exports|\w)\s*\)`)},
		{"__getOwnPropNames", regexp.MustCompile(`(?m)^(?:var|let|const) __getOwnPropNames\s*=\s*Object\.getOwnPropertyNames;`)},
		{"__defProp", regexp.MustCompile(`(?m)^(?:var|let|const) __defProp\s*=\s*Object\.defineProperty;`)},
		{"parcelRequire", regexp.MustCompile(`(?m)^(?:parcelRequire|var parcelRequire|\$parcel\$)\w*\s*=`)},
		// Hand-written modules use these parameters without a name of their own.
		{`["require"`, regexp.MustCompile(`(?m)^(?:[\w$]+\.)?define\(\s*["'][\w.$@-]+(?:/[\w.$@-]+)+["'],\s*\["require",\s*["']exports["']`)},
		{"System.register(", regexp.MustCompile(`(?m)^System\.register\((?:["'][^"'\n]+["'],\s*)?\[[^\]]*\],\s*function\s*\(\s*(?:exports_\d+|\w+),\s*(?:context_\d+|\w+)\)`)},
	}
	compilerMarks = []toolMark{
		{"(this && this.__", regexp.MustCompile(`(?m)^(?:var|const|let) (__\w+) = \(this && this\.__\w+\)`)},
		{"_interopRequire", regexp.MustCompile(`(?m)^\s*function _interopRequire(?:Default|Wildcard)\(`)},
		{"@babel/runtime/helpers/", regexp.MustCompile(`(?m)^(?:var|const|let) _\w+ = (?:_interopRequire\w+\()?require\(["']@babel/runtime/helpers/`)},
		{"function _", regexp.MustCompile(`(?m)^function _(?:extends|objectSpread2?|defineProperty|objectWithoutProperties(?:Loose)?|slicedToArray|toConsumableArray|createClass|inherits(?:Loose)?|asyncToGenerator|typeof)\(`)},
		// Minifiers turn the comparison around, and a formatter may have run over their output.
		{"typeof exports", regexp.MustCompile(`"object"\s*==\s*typeof exports\s*&&\s*(?:"undefined"\s*!=|"object"\s*==)\s*typeof module`)},
		{"_classCallCheck", regexp.MustCompile(`(?:function _classCallCheck\(|_classCallCheck = function)`)},
		{"@swc/helpers", regexp.MustCompile(`(?m)^(?:var|const|let) _\w+ = require\(["']@swc/helpers/`)},
		// People copy the flag alone; the cleared or numbered names after it come from a compiler.
		{"Object.defineProperty(exports,", regexp.MustCompile(`(?m)^Object\.defineProperty\(exports, ["']__esModule["'], \{ ?\s*value: true ?\s*\}\);(?s:.*?)^(?:exports\.\w+ = (?:exports\.\w+ = )*void 0;|(?:const|var|let) (?:\w+_\d+ = |_\w+ = _interop))`)},
		// An enum maps its numbers back to its names.
		{"\"] = 0] = \"", regexp.MustCompile(`(?m)^\s*(\w+)\[\w+\["\w+"\] = 0\] = "\w+";`)},
		{"typeof Module", regexp.MustCompile(`(?m)^\s*(?:var Module\s*=\s*typeof Module|.*typeof Module\s*!==?\s*["']undefined["']\s*\?\s*Module\b|// (?:The Module object: Our interface|include: shell\.js))`)},
		{"__wbindgen_", regexp.MustCompile(`\b(?:module\.exports|export function|imports\.wbg)\W*__wbindgen_|\bwasm\.__wbindgen_`)},
		{"Clazz", regexp.MustCompile(`(?m)^\s*Clazz[._](?:declarePackage|load) ?\(`)},
		// The Closure compiler adds its polyfills under this name.
		{"$jscomp.", regexp.MustCompile(`\$jscomp\s*=\s*\$jscomp\s*\|\|\s*\{\}`)},
		{"$protobuf.Reader", nil},
		{"performAction: function anonymous(", nil},
		{"__hasProp = {}.hasOwnProperty", nil},
	}
	// These hold in TypeScript too.
	clientMarks = []toolMark{
		{"const injectedRtkApi = ", regexp.MustCompile(`(?m)^const injectedRtkApi = \w+(?s:.*?)\bqueryArg\b`)},
		// GraphQL Code Generator builds a document from an operation file next to it.
		{"Doc = gql`", regexp.MustCompile(`^(?:\s*import [^\n]+\n)*import \* as Types from ["'][^\n]+\n(?:\s*import [^\n]+\n)*(?s:.*?)\nexport const \w+Doc = gql` + "`")},
		{"Document = {\"kind\":\"Document\"", nil},
		{"\nexport const protobufPackage = \"", nil},
	}
)

func hasMark(text string, marks []toolMark) bool {
	return slices.ContainsFunc(marks, func(mark toolMark) bool {
		return strings.Contains(text, mark.needle) && (mark.pattern == nil || mark.pattern.MatchString(text))
	})
}

// Modularized Emscripten output renames the Module parameter to the exported name
// (e.g. `var Module = typeof Foo !== 'undefined' ? Foo : {};`).
// Require matching identifiers on both sides and a second Emscripten runtime mark.
var (
	emscriptenModuleInit = regexp.MustCompile(`(?m)^\s*var Module\s*=\s*typeof\s+([A-Za-z_$][\w$]*)\s*!==?\s*["']undefined["']\s*\?\s*([A-Za-z_$][\w$]*)\s*:\s*\{\s*\}`)
	emscriptenRuntime    = regexp.MustCompile(`(?m)^\s*(?:(?:var|let|const)\s+ENVIRONMENT_IS_(?:NODE|WEB)\s*=|//\s*EMSCRIPTEN_START_ASM\b)|["']\./this\.program["']`)
)

func isEmscriptenOutput(text string) bool {
	if !strings.Contains(text, "var Module") || !strings.Contains(text, "undefined") {
		return false
	}
	if !emscriptenRuntime.MatchString(text) {
		return false
	}
	for _, match := range emscriptenModuleInit.FindAllStringSubmatch(text, -1) {
		if match[1] == match[2] {
			return true
		}
	}
	return false
}

// Rollup keeps every module in one scope and numbers the names that collide.
var numberedName = regexp.MustCompile(`(?m)^(?:var|let|const|function|class) [\w$]*\w\$(?:\d{1,3}|[0-9a-z]{1,2})\b`)

const minNumberedNames = 5

func isFlattened(text string) bool {
	return strings.Contains(text, "$1") && len(numberedName.FindAllStringIndex(text, minNumberedNames)) == minNumberedNames
}

// Tools that join files put the name of each one above its text.
var joinedSource = regexp.MustCompile(`(?mi)^(?://|/\*)[ \t/*=#-]*(?:(?:file|begin|start|source)\b[: ]*)?((?:[\w.@-]+/)*[\w.@-]+\.(?:[cm]?[jt]sx?|coffee))[ \t\r/*=#-]*$`)

const minJoinedSources = 3

// The Closure compiler numbers the files it joins.
var numberedSource = regexp.MustCompile(`(?m)^// Input \d+$`)

func namesJoinedSources(text string) bool {
	if strings.HasPrefix(text, "// Input 0") && len(numberedSource.FindAllStringIndex(strings.ReplaceAll(text, "\r\n", "\n"), minJoinedSources)) == minJoinedSources {
		return true
	}
	names := make(map[string]bool)
	markers := joinedSource.FindAllStringSubmatchIndex(text, -1)
	for index, marker := range markers {
		end := len(text)
		if index+1 < len(markers) {
			end = markers[index+1][0]
		}
		if decoratedMarker.MatchString(text[marker[0]:marker[1]]) || holdsSource(text[marker[1]:end]) {
			names[moduleStem(text[marker[2]:marker[3]])] = true
		}
	}
	return len(names) >= minJoinedSources && !loadsOneOf(text, names)
}

// A person also writes "// users.js" above the line that loads the file.
var decoratedMarker = regexp.MustCompile(`(?i)[*=#-]{2,}[ \t]*[\w.@/-]+\.\w+|^\W*(?:file|begin|start|source)\b`)

// Fewer lines below a name are a section of a hand-written file.
const minSourceLines = 5

func holdsSource(body string) bool {
	lines := 0
	for line := range strings.Lines(body) {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	return lines >= minSourceLines
}

func moduleStem(file string) string {
	name := path.Base(file)
	return strings.TrimSuffix(name, path.Ext(name))
}

// The text of a joined file is there already, so nothing loads it. Only its comments still show an import.
func loadsOneOf(text string, stems map[string]bool) bool {
	return slices.ContainsFunc(quotedImport.FindAllStringSubmatchIndex(text, -1), func(match []int) bool {
		module := text[match[2]:match[3]]
		line := strings.TrimSpace(text[strings.LastIndexByte(text[:match[0]], '\n')+1 : match[1]])
		inComment := strings.HasPrefix(line, "*") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*")
		return !inComment && strings.HasPrefix(module, ".") && (stems[path.Base(module)] || stems[moduleStem(module)])
	})
}

const (
	packedLine       = 400
	packedStatements = 8
	packedBlocks     = 2
	// One statement in this many characters, and one block in five times as many, still reads as code.
	packedDensity = 250
)

// Most of the text sits on very long lines of statements and blocks. Data and markup in a string have neither, and a
// readable script may contain one packed helper.
func isPacked(text string) bool {
	packed, statements, blocks := 0, 0, 0
	for rest := text; len(rest) > packedLine; {
		if end := strings.LastIndexByte(rest[:packedLine+1], '\n'); end >= 0 {
			rest = rest[end+1:]
			continue
		}
		line, after, _ := strings.Cut(rest, "\n")
		packed += len(line)
		statements += strings.Count(line, ";")
		blocks += strings.Count(line, "){")
		rest = after
	}
	return packed > len(text)/2 && statements >= max(packedStatements, packed/packedDensity) &&
		blocks >= max(packedBlocks, packed/(5*packedDensity))
}

var (
	contentHash = regexp.MustCompile(`[.-]([0-9a-f]{8,64})(?:\.(?:chunk|bundle))?\.[cm]?js$`)
	// A folder that says it holds generated code. Words around it say what was generated, so they come from a short list.
	generatedFolder = regexp.MustCompile(`(?i)(?:^|/)_*(?:auto[-_]?)?generated_*(?:[-_](?:api|apis|client|clients|code|fetch|types?|sources?|src|sdk|graphql|gql|proto|protos|models?|schemas?|rest|openapi))?/|/(?:api|rest|graphql|proto|openapi|client|types|code)[-_]?generated/|/generated(?:api|types|client|sources|ipc)/`)
	// Folders that a site builder, a framework or a coverage tool names itself.
	builtFolder   = regexp.MustCompile(`(?:^|/)(?:_site|\.next|\.nuxt|\.output|\.svelte-kit|\.docusaurus|\.vitepress/(?:dist|cache)|\.astro|\.keystone|storybook-static|__sapper__|\.nyc_output|htmlcov|lcov-report)/`)
	generatedName = regexp.MustCompile(`(?i)(?:^|/)(?:[^/]+\.)?generated\.\w+$|/[^/]+\.gen\.[cm]?[jt]sx?$`)
	// Files here are named after what happened: invoice.generated.ts handles the event.
	eventFolder = regexp.MustCompile(`(?i)(?:^|/)(?:events?|emails?|mailers?|templates?|listeners?|handlers?)/`)
)

// Bundlers put a content hash in a name; a date or a word is not one.
func hasContentHash(file string) bool {
	match := contentHash.FindStringSubmatch(path.Base(file))
	return match != nil && strings.ContainsAny(match[1], "0123456789") && strings.ContainsAny(match[1], "abcdef")
}

// A compiled file stands next to the source it was written from.
var twinSources = []string{".src.js", ".src.mjs", ".coffee", ".litcoffee", ".pegjs", ".peggy", ".jison"}

func (copies *Judge) hasSourceTwin(file string) bool {
	stem := strings.TrimSuffix(file, path.Ext(file))
	return slices.ContainsFunc(twinSources, func(extension string) bool {
		return copies.files.FileExists(copies.root + "/" + stem + extension)
	})
}

func isPlainScript(file string) bool {
	extension := path.Ext(file)
	return extension == ".js" || extension == ".mjs" || extension == ".cjs"
}

// Only a tool appends this trailer. Code after it is a local addition.
func hasOwnSourceMap(text string) bool {
	const longestLine = 1024
	tail := strings.TrimSpace(text[max(0, len(text)-longestLine):])
	last := tail[strings.LastIndexByte(tail, '\n')+1:]
	name, found := strings.CutPrefix(last, "//# sourceMappingURL=")
	return found && strings.HasSuffix(name, ".map") && !strings.ContainsAny(name, " \t'\"`")
}
