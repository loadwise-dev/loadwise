package analysismodule

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
)

const toolFolderReason = "This file is in a hidden folder, which belongs to the tool that reads it. Check that tool before removing it."

// explainMentionedFiles gives an unreferenced file its context when something other than an import names it: a build
// file, a configuration, a template, a worker or script loader, a command, or a list of names joined into a path. The
// texts are read only when such a finding is left, and only once for all of them, so the search for the names of proofs
// is part of the same walk. It returns the documents that it searched.
func explainMentionedFiles(project scannedProject, inventory []string, findings []*rule.Finding, proofs []*disuseProof) searchedDocuments {
	var candidates []*mentionCandidate
	for _, finding := range findings {
		if finding.RuleID() != "unreferenced-file" || finding.String("contextualReason") != "" {
			continue
		}
		if inHiddenFolder(finding.File()) {
			finding.Set("contextualReason", toolFolderReason)
			continue
		}
		candidates = append(candidates, newMentionCandidate(finding))
	}
	if len(candidates) == 0 {
		return searchedDocuments{}
	}
	project.root = platformNormalize(project.root)
	search, names := newMentionSearch(inventory, candidates), newNameSearch(proofs)
	var searched searchedDocuments
	parallel.For(2, project.host.WorkerLimit, func(index int) {
		if index == 0 {
			searched.listed = mentionDocuments(inventory, candidateFolders(candidates))
		} else {
			searched.ofCommands = filesOfCommands(project, inventory)
		}
	})
	documents := searched.all()
	for _, file := range searched.ofCommands {
		search.unscanned[file] = true
	}
	words := newWordTable(search.byWord, names.proofs)
	found, written := make([][]fileMention, len(documents)), make([][]writtenName, len(documents))
	parallel.For(len(documents), project.host.WorkerLimit, func(index int) {
		document := newMentionDocument(index, documents[index], readSmallFile(project.fileSystem, project.root, documents[index]))
		places := words.placesIn(document.text)
		written[index] = names.namesAt(document, places)
		if text := withoutTemplateComments(document.file, document.text); text != document.text {
			document.text = text
			places = words.placesIn(text)
		}
		found[index] = search.mentionsAt(document, places)
	})
	names.addUses(documents, written)
	for _, mentions := range found {
		for _, mention := range mentions {
			if finding := mention.candidate.finding; finding.String("contextualReason") == "" {
				finding.Set("contextualReason", mention.file+":"+strconv.Itoa(mention.line)+
					" names this file, so it may be loaded without an import. Check that use before removing it.")
			}
		}
	}
	return searched
}

// searchedDocuments are the documents of the inventory, and those that only a package command names.
type searchedDocuments struct{ listed, ofCommands []string }

func (searched searchedDocuments) all() []string {
	return slices.Concat(searched.listed, searched.ofCommands)
}

// near leaves out the documents that are not worth reading for files in the given folders.
func (searched searchedDocuments) near(folders []string) []string {
	return slices.Concat(mentionDocuments(searched.listed, folders), searched.ofCommands)
}

var commandFile = regexp.MustCompile(`(?:^|\s)(?:(?:--config|-c)(?:\s+|=)|node\s+(?:-[\w=./-]+\s+)*)["']?([\w./-]+\.(?:[cm]?[jt]s|json))\b`)

// filesOfCommands are the scripts that package commands run, and the configuration files that they start a tool with, which
// the inventory leaves out, such as build/webpack.client.js in a folder named like build output.
func filesOfCommands(project scannedProject, inventory []string) []string {
	listed := map[string]bool{}
	for _, file := range inventory {
		listed[file] = true
	}
	var files []string
	for folder, command := range packageCommands(project, inventory) {
		for _, match := range commandFile.FindAllStringSubmatch(command, -1) {
			file := nodepath.Posix.Join(folder, match[1])
			if !listed[file] && !strings.HasPrefix(file, "..") && !inGeneratedFolder(file) {
				listed[file] = true
				files = append(files, file)
			}
		}
	}
	return files
}

func inHiddenFolder(file string) bool {
	folder := nodepath.Posix.Dirname(file)
	return folder != "." && strings.Contains("/"+folder, "/.")
}

// mentionCandidate is an unreferenced file and the names it can go by.
type mentionCandidate struct {
	finding *rule.Finding
	file    string
	folder  string
	// module is the path an import would use: no extension, and the folder for an index file.
	module string
	// sharesModule is whether an import without an extension could also be of another script beside the file.
	sharesModule bool
	// names are the last path segments that name the file with its extension, as written or as compiled.
	names []string
	stem  string
	// distinctive is whether the stem alone is unlikely to be an ordinary word of the project.
	distinctive bool
	foundIn     firstDocument
}

// firstDocument is the first document, in their order, with an answer. The documents after it need no search, and
// leaving them out does not depend on which worker is ahead.
type firstDocument struct{ after atomic.Int64 }

func (first *firstDocument) isBefore(index int) bool {
	after := first.after.Load()
	return after != 0 && after <= int64(index)
}

func (first *firstDocument) lower(index int) {
	position := int64(index) + 1
	for known := first.after.Load(); known == 0 || position < known; known = first.after.Load() {
		if first.after.CompareAndSwap(known, position) {
			return
		}
	}
}

func newMentionCandidate(finding *rule.Finding) *mentionCandidate {
	file := finding.File()
	base := nodepath.Posix.Basename(file)
	extension := nodepath.Posix.Extname(base)
	stem := strings.TrimSuffix(base, extension)
	candidate := &mentionCandidate{
		finding: finding, file: file, folder: nodepath.Posix.Dirname(file), module: rootunused.ModulePath(file), stem: stem,
		names: []string{base}, distinctive: isDistinctiveName(stem),
	}
	for _, compiled := range compiledExtensions[extension] {
		candidate.names = append(candidate.names, stem+compiled)
	}
	return candidate
}

var compiledExtensions = map[string][]string{
	".ts": {".js"}, ".tsx": {".js", ".jsx"}, ".jsx": {".js"}, ".mts": {".mjs"}, ".cts": {".cjs"},
}

const distinctiveNameLength = 8

// isDistinctiveName: at least two words, so not index, utils, types, main or config.
func isDistinctiveName(name string) bool {
	return len(name) >= distinctiveNameLength && (strings.ContainsAny(name, "-_.") || componentWord.MatchString(name))
}

// canBe is a quick test of the last part of a path, before the text around it is read.
func (candidate *mentionCandidate) canBe(name string) bool {
	return strings.HasPrefix(name, candidate.stem) || name == nodepath.Posix.Basename(candidate.module)
}

type fileMention struct {
	candidate *mentionCandidate
	file      string
	line      int
}

// mentionSearch finds all candidates in one walk over the words of a text.
type mentionSearch struct {
	candidates []*mentionCandidate
	// byWord holds the first word of every name a candidate goes by.
	byWord map[string][]*mentionCandidate
	// moduleFiles are the script files with the same module name as a candidate.
	moduleFiles map[string][]string
	// unscanned are the documents whose imports the scan did not resolve, because it leaves them out.
	unscanned map[string]bool
}

func newMentionSearch(inventory []string, candidates []*mentionCandidate) *mentionSearch {
	search := &mentionSearch{
		candidates: candidates, byWord: map[string][]*mentionCandidate{}, moduleFiles: map[string][]string{}, unscanned: map[string]bool{},
	}
	for _, candidate := range candidates {
		moduleName := nodepath.Posix.Basename(candidate.module)
		search.moduleFiles[moduleName] = nil
		var seen [3]string
		count := 0
		for _, name := range [3]string{candidate.stem, moduleName, pascalCase(candidate.stem)} {
			word := firstWord(name)
			if slices.Contains(seen[:count], word) {
				continue
			}
			seen[count] = word
			count++
			search.addWord(word, candidate)
		}
	}
	for _, file := range inventory {
		module := rootunused.ModulePath(file)
		moduleName := module[strings.LastIndexByte(module, '/')+1:]
		if files, wanted := search.moduleFiles[moduleName]; wanted && isAnalyzableSource(file) {
			search.moduleFiles[moduleName] = append(files, file)
		}
	}
	for _, candidate := range candidates {
		for _, file := range search.moduleFiles[nodepath.Posix.Basename(candidate.module)] {
			if file == candidate.file || rootunused.ModulePath(file) != candidate.module {
				continue
			}
			candidate.sharesModule = true
			// The compiled name is that of the script beside it.
			candidate.names = slices.DeleteFunc(candidate.names, func(name string) bool { return name == nodepath.Posix.Basename(file) })
		}
	}
	return search
}

func (search *mentionSearch) addWord(word string, candidate *mentionCandidate) {
	if !isSearchable(word) {
		return
	}
	list := search.byWord[word]
	if len(list) == 0 || list[len(list)-1] != candidate {
		search.byWord[word] = append(list, candidate)
	}
}

func isWordByte(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
		character >= '0' && character <= '9' || character == '_' || character == '-'
}

func firstWord(name string) string {
	start := 0
	for start < len(name) && !isWordByte(name[start]) {
		start++
	}
	end := start
	for end < len(name) && isWordByte(name[end]) {
		end++
	}
	return name[start:end]
}

func pascalCase(name string) string {
	var pascal strings.Builder
	for word := range strings.FieldsFuncSeq(name, func(character rune) bool { return character == '-' || character == '_' }) {
		pascal.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	return pascal.String()
}

var wordBytes = func() (table [256]bool) {
	for character := range table {
		table[character] = isWordByte(byte(character))
	}
	return table
}()

// mentionsAt returns the first mention of each candidate in a document. words are the places of at least the words that
// the search looks for. It leaves out a candidate that an earlier document mentions.
func (search *mentionSearch) mentionsAt(document *mentionDocument, words []placeToCheck) []fileMention {
	document.search = search
	configuresBundler := isBundlerConfig(document.file)
	if !configuresBundler && !search.mayName(document.text) && !strings.Contains(document.text, "glob") {
		document.checkFilledPaths()
		document.checkJoinedLoads()
		return document.mentions
	}
	for _, place := range document.placesToCheck(words, configuresBundler) {
		switch place.kind {
		case filledPlace:
			document.checkFilledPath(place.start)
		case patternPlace:
			document.checkEntryPattern(place.start)
		case joinedPlace:
			document.addLoaded(place.start)
		case wordPlace:
			for _, candidate := range search.byWord[document.text[place.start:place.end]] {
				if candidate.file != document.file && !document.has(candidate) && document.names(candidate, place.start, place.end) {
					document.add(candidate, place.start)
				}
			}
		}
	}
	return document.mentions
}

// maxSoughtWords is up to how many words it is faster to look for each of them in a text than to walk over it.
const maxSoughtWords = 12

// mayName is whether the text has a word of a candidate.
func (search *mentionSearch) mayName(text string) bool {
	return mayHoldKey(text, search.byWord)
}

// mayHoldKey is whether a text has one of the words. It is always so for more words than are worth looking for.
func mayHoldKey[Value any](text string, words map[string]Value) bool {
	if len(words) > maxSoughtWords {
		return true
	}
	for word := range words {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// mentionDocument is one text and the candidates found in it so far.
type mentionDocument struct {
	search *mentionSearch
	// index is the position of the document in the order they are read in.
	index      int
	file       string
	folder     string
	text       string
	kind       mentionSource
	mentions   []fileMention
	lastImport importAnswer
	// holdsQuery is whether a script holds a GraphQL query, whose fields look like calls.
	holdsQuery   bool
	examples     pageExamples
	examplesRead bool
}

func newMentionDocument(index int, file, text string) *mentionDocument {
	return &mentionDocument{index: index, file: file, folder: nodepath.Posix.Dirname(file), text: text, kind: mentionSourceOf(file)}
}

// has is whether this document or an earlier one mentions the candidate.
func (document *mentionDocument) has(candidate *mentionCandidate) bool {
	return candidate.foundIn.isBefore(document.index) || slices.ContainsFunc(document.mentions, func(known fileMention) bool { return known.candidate == candidate })
}

func (document *mentionDocument) add(candidate *mentionCandidate, position int) {
	candidate.foundIn.lower(document.index)
	line := strings.Count(document.text[:position], "\n") + 1
	document.mentions = append(document.mentions, fileMention{candidate: candidate, file: document.file, line: line})
}

// names is whether the word at start names the candidate in a place that loads or lists it.
func (document *mentionDocument) names(candidate *mentionCandidate, start, end int) bool {
	if document.kind == templateMentions && document.namesTag(candidate, start, end) {
		return !document.inComment(start)
	}
	from, to := document.pathAround(start, end)
	if document.kind == styleMentions && !styleScript.MatchString(document.lineBefore(from)) {
		return false
	}
	if document.namesLoader(candidate, from, to) {
		return !document.inComment(from)
	}
	if needsQuotedPath(document.file) && !document.inQuotesOrAttribute(from) {
		return false
	}
	written := strings.TrimRight(document.text[from:to], "./")
	if !candidate.canBe(nodepath.Posix.Basename(written)) ||
		document.kind == scriptMentions && !strings.Contains(written, "/") && !document.startsValue(from) {
		return false
	}
	folders := document.joinedFolders(from)
	reference := pathReference{path: folders + written, start: from, end: from + len(written), importing: document.importedAt(from), joined: folders != ""}
	reference = document.withoutScheme(reference)
	if reference.importing == mockedImport || !document.refersTo(candidate, reference) {
		return false
	}
	if document.kind == documentMentions {
		return document.inCommand(from) || reference.importing == moduleImport && document.importsFromSite(written) && !document.inExample(from)
	}
	return !document.inComment(from) && !document.inExclusion(from)
}

var styleScript = regexp.MustCompile(`^\s*@(?:plugin|config)\s+["']$`)

func isPathByte(character byte) bool {
	return wordBytes[character] || character == '/' || character == '.' || character == '@' || character == '~' || character == '+'
}

func (document *mentionDocument) pathAround(start, end int) (int, int) {
	for start > 0 && isPathByte(document.text[start-1]) {
		start--
	}
	for end < len(document.text) && isPathByte(document.text[end]) {
		end++
	}
	return start, end
}

// importsFromSite is an import that the scan does not resolve because it starts at the root of a site. A site generator
// reads `@site/` in a .md page too.
func (document *mentionDocument) importsFromSite(written string) bool {
	return strings.HasPrefix(written, "@site/") || strings.HasPrefix(written, "/") && strings.HasSuffix(document.file, ".mdx")
}
