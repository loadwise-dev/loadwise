// The files that a computed import or require can name, as far as its source text says.
package architecture

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	unknownText = "*"
	// anyPath is unknown text that may hold a path of its own, such as `../models/order`.
	anyPath = "\x01"
	// projectRoot starts a text that is a path from the root of the project.
	projectRoot = "\x00"
	// startFolder ends the folder that a path starts from. The names after it are folders that the load names itself.
	startFolder = "\x02"
	// An expression with more alternatives, or built from more constants in a row, counts as unknown.
	maximumAlternatives  = 32
	maximumConstantDepth = 4
)

// LoadedPaths are the paths that the argument of a dynamic load can have, where `*` stands for any text. A path from
// the project root starts with `./`; one whose start is unknown starts with `*`; any other starts with the name of a
// package or of a folder that a bundler looks in. The names of whole packages are left out, so the list is empty for a
// load that only takes a package. A script extension is left out as well, because a build can change it. base is the
// folder that relative paths start from, or nil when it is unknown. aliases may be nil.
func LoadedPaths(argument *ast.Node, file string, base *string, aliases AliasPaths) []string {
	reader := pathReader{file: file}
	paths := []string{}
	for _, text := range reader.read(argument, 0) {
		for _, path := range loadedPaths(text, base, aliases) {
			if !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

var scriptExtension = regexp.MustCompile(`\.[cm]?[jt]sx?$`)

// buildFolder is a folder that a build fills with copies of the sources, so what follows it names a source elsewhere.
var buildFolder = regexp.MustCompile(`^.*/(?:dist|build|built|out|output|lib|esm|cjs|es|target|\.\w+)/`)

func loadedPaths(text string, base *string, aliases AliasPaths) []string {
	text, _, _ = strings.Cut(strings.ReplaceAll(text, "\\", "/"), "?")
	switch {
	case strings.HasPrefix(text, projectRoot), startsUnknown(text):
	case relativeSpecifier.MatchString(text) || text == "." || text == "..":
		// The folder is what the load names, as it is for a bundler.
		text = strings.ReplaceAll(text, anyPath, unknownText)
		if base == nil {
			text = unknownText + "/" + text
		} else {
			text = projectRoot + *base + "/" + startFolder + "/" + text
		}
	default:
		return namedPaths(strings.ReplaceAll(text, anyPath, unknownText), aliases)
	}
	path := strings.Join(normalSegments(text), "/")
	if folder := buildFolder.FindString(path); folder != "" {
		path = unknownText + "/" + path[len(folder):]
	}
	return []string{scriptExtension.ReplaceAllString(path, "")}
}

// namedPaths are the files behind an alias, or behind a name that can be of a package or of a folder.
func namedPaths(text string, aliases AliasPaths) []string {
	if aliases != nil {
		if targets, known := aliases(text); known {
			paths := make([]string, len(targets))
			for index, target := range targets {
				paths[index] = scriptExtension.ReplaceAllString("./"+target, "")
			}
			return paths
		}
	}
	name, rest, inFolder := strings.Cut(text, "/")
	switch {
	case !inFolder || strings.Contains(name, ":"):
		return nil
	case projectAlias.MatchString(text):
		text = unknownText + "/" + rest
	case !strings.Contains(rest, unknownText):
		return nil
	}
	return []string{scriptExtension.ReplaceAllString(text, "")}
}

func startsUnknown(text string) bool {
	return strings.HasPrefix(text, unknownText) || strings.HasPrefix(text, anyPath)
}

// normalSegments resolves the `.` and `..` of a path. A path that leaves the project, or its start folder by an unknown
// path, can be of any file: the code may run from another folder than that of its source.
func normalSegments(text string) []string {
	var segments []string
	text, anchored := strings.CutPrefix(text, projectRoot)
	if anchored {
		segments = append(segments, ".")
	}
	namesFolder := false
	for _, segment := range strings.Split(text, "/") {
		switch {
		case segment == "" || segment == ".":
		case strings.HasPrefix(segment, startFolder+anyPath):
			// `__dirname + route`: the unknown text follows without a slash, and usually brings its own.
			segments = []string{unknownText}
			namesFolder = false
		case strings.HasPrefix(segment, startFolder):
			namesFolder = false
		case segment == "..":
			namesFolder = false
			// An unknown part can be several folders deep.
			if len(segments) < 2 || slices.ContainsFunc(segments, func(part string) bool { return strings.Contains(part, unknownText) }) {
				segments = []string{unknownText}
			} else {
				segments = segments[:len(segments)-1]
			}
		case strings.HasPrefix(segment, anyPath) && !namesFolder:
			segments = []string{strings.ReplaceAll(segment, anyPath, unknownText)}
		default:
			namesFolder = true
			segments = append(segments, strings.ReplaceAll(segment, anyPath, unknownText))
		}
	}
	return segments
}

// pathReader evaluates the expressions that paths are usually built from.
type pathReader struct{ file string }

func unknownPath() []string { return []string{anyPath} }

// read gives the texts an expression can have. Every unknown part is `*`.
func (reader pathReader) read(expression *ast.Node, depth int) []string {
	node := skipOuter(expression)
	switch {
	case ast.IsStringLiteralLike(node):
		return []string{node.Text()}
	case ast.IsTemplateExpression(node):
		return reader.readTemplate(node, depth)
	case ast.IsConditionalExpression(node):
		conditional := node.AsConditionalExpression()
		return eitherPath(reader.read(conditional.WhenTrue, depth), reader.read(conditional.WhenFalse, depth))
	case ast.IsBinaryExpression(node):
		return reader.readBinary(node, depth)
	case ast.IsIdentifier(node) && !isListedName(node):
		return reader.readIdentifier(node, depth)
	case maintanalysis.IsImportMetaUrl(node):
		return []string{projectRoot + reader.file}
	case isCurrentDirname(node):
		return []string{parentFolder(projectRoot + reader.file)}
	case isListedName(node):
		return []string{unknownText}
	case ast.IsPropertyAccessExpression(node) && (node.Name().Text() == "href" || node.Name().Text() == "pathname"):
		return reader.read(node.Expression(), depth)
	case ast.IsArrayLiteralExpression(node):
		return reader.readElements(node, depth)
	case ast.IsNewExpression(node):
		return reader.readURL(node, depth)
	case ast.IsCallExpression(node):
		return reader.readCall(node, depth)
	}
	return unknownPath()
}

func (reader pathReader) readTemplate(node *ast.Node, depth int) []string {
	template := node.AsTemplateExpression()
	texts := []string{template.Head.Text()}
	for _, span := range template.TemplateSpans.Nodes {
		texts = joinedTexts(texts, "", reader.read(span.Expression(), depth))
		texts = joinedTexts(texts, "", []string{span.AsTemplateSpan().Literal.Text()})
	}
	return texts
}

func (reader pathReader) readBinary(node *ast.Node, depth int) []string {
	binary := node.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindPlusToken:
		return joinedTexts(reader.read(binary.Left, depth), "", reader.read(binary.Right, depth))
	case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
		return eitherPath(reader.read(binary.Left, depth), reader.read(binary.Right, depth))
	}
	return unknownPath()
}

func (reader pathReader) readIdentifier(node *ast.Node, depth int) []string {
	// The variable of a loop hides a constant of the same name.
	if depth < maximumConstantDepth && listOfElement(node) == nil {
		if initializer := moduleUsageConstInitializer(node); initializer != nil {
			return reader.read(initializer, depth+1)
		}
	}
	switch {
	case IsLoaderShadowed(node):
	case node.Text() == "__dirname":
		return []string{parentFolder(projectRoot + reader.file)}
	case node.Text() == "__filename":
		return []string{projectRoot + reader.file}
	}
	return unknownPath()
}

// readElements reads the list of modules that an AMD loader takes.
func (reader pathReader) readElements(node *ast.Node, depth int) []string {
	texts := []string{}
	for _, element := range node.Elements() {
		texts = eitherPath(texts, reader.read(element, depth))
	}
	return texts
}

// readURL reads `new URL(path, base)`.
func (reader pathReader) readURL(node *ast.Node, depth int) []string {
	constructor, arguments := skipOuter(node.Expression()), tsx.Arguments(node)
	if !ast.IsIdentifier(constructor) || constructor.Text() != "URL" || len(arguments) == 0 {
		return unknownPath()
	}
	if len(arguments) == 1 {
		return reader.read(arguments[0], depth)
	}
	folders := []string{}
	for _, base := range reader.read(arguments[1], depth) {
		folders = eitherPath(folders, []string{parentFolder(base)})
	}
	return joinedTexts(folders, "/", reader.read(arguments[0], depth))
}

func (reader pathReader) readCall(node *ast.Node, depth int) []string {
	owner, name := calledName(node)
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return unknownPath()
	}
	switch name {
	case "pathToFileURL", "fileURLToPath", "String", "normalize", "realpathSync":
		return reader.read(arguments[0], depth)
	case "dirname":
		folders := []string{}
		for _, text := range reader.read(arguments[0], depth) {
			folders = eitherPath(folders, []string{parentFolder(text)})
		}
		return folders
	case "resolve":
		if strings.HasSuffix(strings.ToLower(owner), "require") {
			return reader.read(arguments[0], depth)
		}
		fallthrough
	case "join":
		// Lists have a join as well, and loaders a resolve that can answer with any path.
		if owner == "" || pathModule.MatchString(owner) {
			return reader.readJoin(arguments, depth)
		}
	}
	return unknownPath()
}

var pathModule = regexp.MustCompile(`(?i)path$|^(?:posix|win32)$`)

// calledName is the name of the function that a call names, and that of what it belongs to. A function without an owner
// has none; one of a computed value has the owner `*`.
func calledName(call *ast.Node) (owner string, name string) {
	callee := skipOuter(call.Expression())
	if ast.IsIdentifier(callee) {
		return "", callee.Text()
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return unknownText, ""
	}
	object := skipOuter(callee.Expression())
	if ast.IsPropertyAccessExpression(object) {
		// path.posix.join
		object = object.Name()
	}
	if ast.IsIdentifier(object) {
		return object.Text(), callee.Name().Text()
	}
	return unknownText, callee.Name().Text()
}

// readJoin reads path.join and path.resolve. A result that starts with a plain name is a path from the folder that the
// process runs in, which is unknown.
func (reader pathReader) readJoin(arguments []*ast.Node, depth int) []string {
	texts := []string{""}
	for _, argument := range arguments {
		// A spread list reads as unknown.
		texts = joinedTexts(texts, "/", reader.read(argument, depth))
	}
	joined := make([]string, len(texts))
	for index, text := range texts {
		joined[index] = strings.TrimPrefix(text, "/")
		if !strings.HasPrefix(joined[index], projectRoot) && !startsUnknown(joined[index]) {
			joined[index] = unknownText + "/" + joined[index]
		}
	}
	return joined
}

// parentFolder is the folder of a path, which is unknown when a part of the path is.
func parentFolder(text string) string {
	path, anchored := strings.CutPrefix(strings.ReplaceAll(text, "/"+startFolder, ""), projectRoot)
	if !anchored || path == "." || strings.ContainsAny(path, unknownText+anyPath) {
		return anyPath
	}
	return projectRoot + nodepath.Posix.Dirname(path) + "/" + startFolder
}

func eitherPath(left []string, right []string) []string {
	if len(left)+len(right) > maximumAlternatives {
		return unknownPath()
	}
	return slices.Concat(left, right)
}

func joinedTexts(starts []string, separator string, ends []string) []string {
	if len(starts)*len(ends) > maximumAlternatives {
		return unknownPath()
	}
	texts := make([]string, 0, len(starts)*len(ends))
	for _, start := range starts {
		for _, end := range ends {
			// An absolute part starts over.
			if strings.HasPrefix(end, projectRoot) {
				texts = append(texts, end)
				continue
			}
			texts = append(texts, start+separator+end)
		}
	}
	return texts
}
