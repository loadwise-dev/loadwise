package analysismodule

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
)

const toolFolderReason = "This file is in a hidden folder, which belongs to the tool that reads it. Check that tool before removing it."

// explainMentionedFiles gives an unreferenced file its context when something other than an import names it: a build
// file, a configuration, a template, a worker or script loader, a command, or a list of names joined into a path. The
// texts are read only when such a finding is left, and only once for all of them, so the search for the names of proofs
// is part of the same walk.
func explainMentionedFiles(project scannedProject, inventory []string, findings []*rule.Finding, proofs []*disuseProof) {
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
		return
	}
	search, names := newMentionSearch(inventory, candidates), newNameSearch(proofs)
	documents := append(mentionDocuments(inventory, candidates), configsNamedByScripts(project, inventory)...)
	found, written := make([][]fileMention, len(documents)), make([][]writtenName, len(documents))
	parallel.For(len(documents), project.host.WorkerLimit, func(index int) {
		text := readSmallFile(project.fileSystem, project.root, documents[index])
		found[index] = search.mentionsIn(documents[index], text)
		written[index] = names.namesIn(documents[index], text)
	})
	for index, uses := range written {
		for _, use := range uses {
			for _, proof := range names.proofs[use.name] {
				proof.addUse(documents[index], use)
			}
		}
	}
	for _, mentions := range found {
		for _, mention := range mentions {
			if finding := mention.candidate.finding; finding.String("contextualReason") == "" {
				finding.Set("contextualReason", mention.file+":"+strconv.Itoa(mention.line)+
					" names this file, so it may be loaded without an import. Check that use before removing it.")
			}
		}
	}
}

var configFlag = regexp.MustCompile(`(?:^|\s)(?:--config|-c)(?:\s+|=)["']?([\w./-]+\.(?:[cm]?[jt]s|json))\b`)

// configsNamedByScripts are the configuration files that package scripts start a tool with and that the inventory leaves
// out, such as build/webpack.client.js in a folder named like build output.
func configsNamedByScripts(project scannedProject, inventory []string) []string {
	listed := map[string]bool{}
	for _, file := range inventory {
		listed[file] = true
	}
	var configs []string
	for folder, command := range packageCommands(project, inventory) {
		for _, match := range configFlag.FindAllStringSubmatch(command, -1) {
			config := nodepath.Posix.Join(folder, match[1])
			if !listed[config] && !strings.HasPrefix(config, "..") && !inGeneratedFolder(config) {
				listed[config] = true
				configs = append(configs, config)
			}
		}
	}
	return configs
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
	// byWord holds the first word of every name a candidate goes by, lengths a bit for the length of each of those words
	// by its first letter. Nearly every word of a text fails that test.
	byWord  map[string][]*mentionCandidate
	lengths [256]uint64
	// moduleFiles are the script files with the same module name as a candidate.
	moduleFiles map[string][]string
}

const maxWordLength = 63

func newMentionSearch(inventory []string, candidates []*mentionCandidate) *mentionSearch {
	search := &mentionSearch{
		candidates: candidates, byWord: map[string][]*mentionCandidate{}, moduleFiles: map[string][]string{},
	}
	for _, candidate := range candidates {
		moduleName := nodepath.Posix.Basename(candidate.module)
		search.moduleFiles[moduleName] = nil
		for _, name := range []string{candidate.stem, moduleName, pascalCase(candidate.stem)} {
			search.addWord(firstWord(name), candidate)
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
	if word == "" || len(word) > maxWordLength || slices.Contains(search.byWord[word], candidate) {
		return
	}
	search.byWord[word] = append(search.byWord[word], candidate)
	search.lengths[word[0]] |= 1 << len(word)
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

// mentionsIn returns the first mention of each candidate in the text of file.
func (search *mentionSearch) mentionsIn(file string, text string) []fileMention {
	text = withoutTemplateComments(file, text)
	document := &mentionDocument{search: search, file: file, folder: nodepath.Posix.Dirname(file), text: text, kind: mentionSourceOf(file)}
	if !search.mayName(text) && !bundlerConfig.MatchString(nodepath.Posix.Basename(file)) && !strings.Contains(text, "glob") {
		document.checkFilledPaths()
		return document.mentions
	}
	for position := 0; position < len(text); {
		character := text[position]
		if !wordBytes[character] {
			if document.opensFilledName(position) {
				document.checkFilledPath(position)
			} else if character == '*' {
				document.checkEntryPattern(position)
			}
			position++
			continue
		}
		start := position
		for position < len(text) && wordBytes[text[position]] {
			position++
		}
		if length := position - start; length > maxWordLength || search.lengths[character]&(1<<length) == 0 {
			continue
		}
		for _, candidate := range search.byWord[text[start:position]] {
			if candidate.file != file && !document.has(candidate) && document.names(candidate, start, position) {
				document.add(candidate, start)
			}
		}
	}
	return document.mentions
}

// maxSoughtWords is up to how many words it is faster to look for each of them in a text than to walk over it.
const maxSoughtWords = 12

// mayName is whether the text has a word of a candidate.
func (search *mentionSearch) mayName(text string) bool {
	if len(search.byWord) > maxSoughtWords {
		return true
	}
	for word := range search.byWord {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// mentionDocument is one text and the candidates found in it so far.
type mentionDocument struct {
	search   *mentionSearch
	file     string
	folder   string
	text     string
	kind     mentionSource
	mentions []fileMention
	// holdsQuery is whether a script holds a GraphQL query, whose fields look like calls.
	holdsQuery   bool
	examples     pageExamples
	examplesRead bool
}

func (document *mentionDocument) has(candidate *mentionCandidate) bool {
	return slices.ContainsFunc(document.mentions, func(known fileMention) bool { return known.candidate == candidate })
}

func (document *mentionDocument) add(candidate *mentionCandidate, position int) {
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
