package analysismodule

import (
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type writtenName struct {
	name string
	line int
}

// nameSearch finds where a text uses the name of an export without saying where the name comes from. That is a global
// of a page, a template or a list of names.
type nameSearch struct{ proofs map[string]*soughtName }

type soughtName struct {
	proofs  []*disuseProof
	foundIn firstDocument
}

func newNameSearch(proofs []*disuseProof) *nameSearch {
	search := &nameSearch{proofs: map[string]*soughtName{}}
	for _, proof := range proofs {
		for _, name := range proof.names {
			if !isSearchable(name) {
				continue
			}
			if search.proofs[name] == nil {
				search.proofs[name] = &soughtName{}
			}
			search.proofs[name].proofs = append(search.proofs[name].proofs, proof)
		}
	}
	return search
}

// foundAt lets the documents after this one skip the name. The file that exports it says nothing about its use.
func (sought *soughtName) foundAt(document *mentionDocument) {
	if !slices.ContainsFunc(sought.proofs, func(proof *disuseProof) bool { return proof.finding != nil && proof.finding.File() == document.file }) {
		sought.foundIn.lower(document.index)
	}
}

// addUses gives the proofs the names that the documents use.
func (search *nameSearch) addUses(documents []string, written [][]writtenName) {
	for index, uses := range written {
		for _, use := range uses {
			for _, proof := range search.proofs[use.name].proofs {
				proof.addUse(documents[index], use)
			}
		}
	}
}

// explainWrittenNames looks only for the names of the proofs, in documents whose mentions of files are known.
func explainWrittenNames(project scannedProject, documents []string, proofs []*disuseProof) {
	project.root = platformNormalize(project.root)
	names := newNameSearch(proofs)
	words, written := newWordTable(nil, names.proofs), make([][]writtenName, len(documents))
	parallel.For(len(documents), project.host.WorkerLimit, func(index int) {
		if text := readSmallFile(project.fileSystem, project.root, documents[index]); mayHoldKey(text, names.proofs) {
			written[index] = names.namesAt(newMentionDocument(index, documents[index], text), words.placesIn(text))
		}
	})
	names.addUses(documents, written)
}

// namesAt returns the first use of each name in a document. words are the places of at least the names. It leaves out a
// name that an earlier document uses.
func (search *nameSearch) namesAt(document *mentionDocument, words []placeToCheck) []writtenName {
	text := document.text
	words = slices.DeleteFunc(slices.Clone(words), func(place placeToCheck) bool {
		sought := search.proofs[text[place.start:place.end]]
		return sought == nil || sought.foundIn.isBefore(document.index)
	})
	if len(words) == 0 || document.kind == styleMentions || document.kind == documentMentions || isTestFile(document.file) {
		return nil
	}
	document.holdsQuery = document.kind == scriptMentions && strings.Contains(text, "gql`")
	var found []writtenName
	var ownNames map[string]bool
	importedNames := sync.OnceValue(document.importedNames)
	settled := map[string]bool{}
	comments := commentWalk{document: document}
	for _, place := range words {
		name := text[place.start:place.end]
		if comments.skips(place.start) || settled[name] || !document.usesName(name, place.start, place.end) || comments.covers(place.start) {
			continue
		}
		settled[name] = true
		if ownNames[name] || importedNames()[name] {
			continue
		}
		if ownNames == nil {
			ownNames = document.ownNames()
		}
		if !ownNames[name] {
			found = append(found, writtenName{name: name, line: strings.Count(text[:place.start], "\n") + 1})
			search.proofs[name].foundAt(document)
		}
	}
	return found
}

// usesName is whether the name is written as something to run or to look up: a tag, a call, a base class or a whole
// string. A string or a value in markup has to look like the name of a component, or it could be any setting.
func (document *mentionDocument) usesName(name string, start, end int) bool {
	before, after := byte('\n'), byte('\n')
	if start > 0 {
		before = document.text[start-1]
	}
	if end < len(document.text) {
		after = document.text[end]
	}
	if before == '<' {
		if start > 1 && wordBytes[document.text[start-2]] {
			return false // The argument of a generic type.
		}
		return document.kind != configMentions && strings.IndexByte(" \t\r\n/>", after) >= 0
	}
	if !hasSeveralWords(name) && !strings.Contains(name, "-") {
		return false
	}
	quoted := strings.IndexByte("\"'`", before) >= 0 && after == before
	capital := isComponentName(name)
	switch document.kind {
	case templateMentions:
		return capital || after == '(' || before == '.'
	case scriptMentions:
		if quoted {
			// Alone it is a route, a translation or a label. In a list it can be looked up.
			return capital && listedBefore.MatchString(document.text[max(0, start-40):start-1])
		}
		return before != '.' && (after == '(' && !document.holdsQuery || constructorBefore.MatchString(document.text[max(0, start-12):start]))
	default:
		if quoted && strings.HasPrefix(strings.TrimLeft(document.text[end+1:min(len(document.text), end+4)], " "), ":") {
			return false // The key of a group, as in a file of translations.
		}
		return quoted && capital && !typedLanguage.MatchString(document.file)
	}
}

// typedLanguage has classes and types of its own, which often share a name with those of the client.
var typedLanguage = regexp.MustCompile(`\.(?:cs|java|kts?|go|rs|py)$`)

var listedBefore = regexp.MustCompile("[\\[,]\\s*$")

var constructorBefore = regexp.MustCompile(`\b(?:new|extends)\s+$`)

func (document *mentionDocument) lineEnd(position int) int {
	if length := strings.IndexByte(document.text[position:], '\n'); length >= 0 {
		return position + length
	}
	return len(document.text)
}

// commentWalk follows the comments of a text while its words are read from start to end.
type commentWalk struct {
	document *mentionDocument
	// position is how far the text was read.
	position int
	// codeFrom is where the last closed comment block ended. What the line holds before that says nothing about the rest.
	codeFrom int
	// commentedUntil is the end of the last line found to be commented. Looking at a line once keeps a long one cheap.
	commentedUntil int
}

// skips reads up to a word and is whether a closed comment block holds it.
func (walk *commentWalk) skips(word int) bool {
	for walk.position < word {
		if character := walk.document.text[walk.position]; character == '<' || character == '/' {
			walk.position = walk.next(walk.position)
		} else {
			walk.position++
		}
	}
	return walk.position > word
}

// next is the position to read after one that holds no word: behind the comment block that opens there, if any.
func (walk *commentWalk) next(position int) int {
	next := walk.document.afterCommentBlock(position)
	if next > position+1 && !walk.covers(position) {
		walk.codeFrom = next
	}
	return next
}

// covers is whether a line comment, or a block that is still open, holds the position.
func (walk *commentWalk) covers(position int) bool {
	if position < walk.commentedUntil {
		return true
	}
	unread := walk.document.text[walk.codeFrom:position]
	if !walk.document.opensComment(unread[strings.LastIndexByte(unread, '\n')+1:]) {
		return false
	}
	walk.commentedUntil = walk.document.lineEnd(position)
	return true
}

// afterCommentBlock is the position after the comment that opens at position, or the next one when none does.
func (document *mentionDocument) afterCommentBlock(position int) int {
	if document.kind != scriptMentions && document.kind != templateMentions {
		return position + 1
	}
	text := document.text[position:]
	closing := ""
	switch {
	case strings.HasPrefix(text, "<!--") && document.holdsMarkup():
		closing = "-->"
	case strings.HasPrefix(text, "/*") && (position == 0 || strings.IndexByte(" \t\n({;,", document.text[position-1]) >= 0):
		// A pattern such as `src/*` also holds the start of a comment, so that has to follow a space or a bracket.
		closing = "*/"
	default:
		return position + 1
	}
	const openingLength = 2
	length := strings.Index(text[openingLength:], closing)
	if length < 0 {
		return len(document.text)
	}
	return position + openingLength + length + len(closing)
}

// importedNames are those of the ownNames that the imports of a script give. Most names that a script uses are among
// them, and only the start of the text has to be parsed for that.
func (document *mentionDocument) importedNames() map[string]bool {
	if document.kind != scriptMentions || sharedmisc.IsImporterFile(document.file) {
		return nil
	}
	start := throughLastImport(document.text)
	if len(start) > len(document.text)/2 {
		return nil
	}
	names := map[string]bool{}
	for _, statement := range createSourceFile("/"+document.file, start).Statements.Nodes {
		// Without a module it is not known to be complete.
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) {
			addGivenNames(names, statement)
		}
	}
	return names
}

func addGivenNames(names map[string]bool, below *ast.Node) {
	tsx.ForEachDescendant(below, func(node *ast.Node) {
		if !namingKinds.Has(node.Kind) {
			return
		}
		if name := node.Name(); name != nil && ast.IsIdentifier(name) {
			names[name.Text()] = true
		}
	})
}

// ownNames are the names that the code in the text declares, imports or takes as a parameter. There they mean something
// other than the export of a file that the text does not import.
func (document *mentionDocument) ownNames() map[string]bool {
	names := map[string]bool{}
	var source *ast.SourceFile
	switch {
	case document.kind == templateMentions:
		source = createSourceFile("/"+document.file+".jsx", inlineScripts(document.text))
	case document.kind != scriptMentions:
		return names
	case sharedmisc.IsImporterFile(document.file):
		source = parseComponentText("/"+document.file, document.text)
		for _, binding := range markupBinding.FindAllString(document.text, -1) {
			for _, name := range identifier.FindAllString(binding, -1) {
				names[name] = true
			}
		}
	default:
		source = createSourceFile("/"+document.file, document.text)
	}
	if source != nil {
		addGivenNames(names, source.AsNode())
	}
	return names
}

// namingKinds are the nodes that give a name a meaning. `{ name }` in an object and `export { name }` only use one.
var namingKinds = tsx.NewKindSet(
	ast.KindVariableDeclaration, ast.KindParameter, ast.KindTypeParameter, ast.KindBindingElement, ast.KindImportClause, ast.KindNamespaceImport,
	ast.KindImportSpecifier, ast.KindImportEqualsDeclaration, ast.KindFunctionDeclaration, ast.KindFunctionExpression,
	ast.KindClassDeclaration, ast.KindClassExpression, ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration,
	ast.KindEnumDeclaration, ast.KindModuleDeclaration, ast.KindMethodDeclaration, ast.KindMethodSignature,
	ast.KindPropertyDeclaration, ast.KindPropertySignature, ast.KindPropertyAssignment, ast.KindGetAccessor, ast.KindSetAccessor,
)

// markupBinding is where the markup of a Svelte or Astro component names a value.
var markupBinding = regexp.MustCompile(`\{(?:@const|#snippet|#each\s[^}]*?\sas)\s+[^=(]*|\([^()]*\)\s*=>`)

var identifier = regexp.MustCompile(`[\w$]+`)

var inlineScript = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script`)

func inlineScripts(markup string) string {
	var code strings.Builder
	for _, script := range inlineScript.FindAllStringSubmatch(markup, -1) {
		code.WriteString(script[1] + "\n;")
	}
	return code.String()
}
