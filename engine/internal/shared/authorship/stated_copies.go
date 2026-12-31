package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	statedCopyReason       = "The documentation or page beside this file says that it is an unchanged copy from another project. Update it from there instead."
	configCopyFolderReason = "A configuration comment in this project says that this folder was copied from another repository. Check upstream before editing the copy."
	linguistReason         = "The repository's .gitattributes marks this file as somebody else's or generated. Change it where it comes from instead."
	twinCopyReason         = "The same file sits in this project's folder of downloaded libraries. Update both from upstream instead."
)

// marksForeign reads the statements that a project makes about a file outside the file itself.
func (copies *Judge) marksForeign(file, text string) string {
	switch {
	case copies.linguist().marks(file):
		return linguistReason
	case copies.inDeclaredExamples(file):
		return linguistReason
	case copies.inListedUpstream(file):
		return upstreamListedReason
	case copies.inStatedConfigFolder(file):
		return configCopyFolderReason
	case copies.besideCopied(path.Dir(file))[path.Base(file)]:
		return statedCopyReason
	case isPlainScript(file) && copies.hasVendoredOriginal(file, text):
		return twinCopyReason
	case copies.isTemplateGuide(file, text):
		return templateGuideReason
	}
	return ""
}

// linguistRules are the entries of .gitattributes that say who wrote a file.
type linguistRules struct{ entries []linguistRule }

type linguistRule struct {
	pattern string
	foreign bool
}

func (rules *linguistRules) marks(file string) bool {
	foreign := false
	// The last matching entry counts.
	for _, entry := range rules.entries {
		if matched, _ := path.Match(entry.pattern, file); matched {
			foreign = entry.foreign
		}
	}
	return foreign
}

var (
	linguistMark = regexp.MustCompile(`^\s*([^\s#]\S*)\s(?:.*\s)?(-?)linguist-(?:vendored|generated)(?:=(\w+))?(?:\s|$)`)
	// The names of a folder of libraries, where a pattern for all its files says what the name says.
	libraryFolder = regexp.MustCompile(`(?i)(?:^|/)[_.]*(?:vendors?|vendored|third[-_]?party|3(?:rd[-_]?)?party|externals?|libs?)/\*$`)
)

// Projects mark whole languages and folders to correct the statistics that GitHub shows, their own code included. Only
// an entry for one file, or for a folder of libraries, is about authorship.
func (copies *Judge) linguist() *linguistRules {
	if copies.attributes != nil {
		return copies.attributes
	}
	rules := &linguistRules{}
	copies.attributes = rules
	text := copies.text(".gitattributes")
	if !strings.Contains(text, "linguist-") {
		return rules
	}
	for line := range strings.Lines(text) {
		match := linguistMark.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		foreign := match[2] == "" && match[3] != "false"
		pattern := strings.TrimPrefix(match[1], "/")
		if foreign && !libraryFolder.MatchString(pattern) && (strings.ContainsAny(pattern, "*?[") || !strings.Contains(match[1], "/")) {
			continue
		}
		rules.entries = append(rules.entries, linguistRule{pattern, foreign})
	}
	return rules
}

var (
	besidePage = regexp.MustCompile(`(?i)^(?:readme[\w.-]*|vendor(?:ed|ing)?\.(?:md|txt)|.*\.html?)$`)
	// The names come first: "acorn.js and interpreter.js are copied from the JS-Interpreter project without modification".
	unchangedCopy = regexp.MustCompile("(?i)((?:[\\w@-][\\w.@-]*\\.\\w{1,4}\\b[`\"']?(?:,|\\)|\\||&|\\s|`|\\(|and\\b){1,8}){1,20})(?:(?:is|are|was|were)\\s+)?(?:an?\\s+)?" +
		"(?:(?:copied|taken|vendored)\\s+(?:directly\\s+)?from\\s[^.]{0,100}?\\b(?:without\\s+(?:any\\s+)?(?:modifications?|changes?)|unmodified|unchanged|verbatim)|" +
		"(?:unmodified|unchanged|verbatim)\\s+(?:cop(?:y|ies)\\s+(?:of|from)|from)|(?:copied|taken)\\s+(?:verbatim|unmodified|unchanged)\\s+from)\\b")
	// A readme also compares a file with an earlier step or release of the project itself, so the source has to be somebody
	// else's: an address, a path outside the project, a named project, or a name with a version.
	foreignSource = regexp.MustCompile(`https?://|\$[({\w]|\bstandard library\b|\bupstream\b|\b\w*[A-Z][\w.-]*(?:\s+(?:project|library|repository|package)\b|[\s@]v?\d+\.\d)`)
	sentenceEnd   = regexp.MustCompile(`\.\s|\n\s*\n|\|`)
	namedFile     = regexp.MustCompile(`[\w@-][\w.@-]*\.\w{1,4}\b`)
)

const (
	maxBesidePages = 6
	besideBytes    = 32 * 1024
)

// besideCopied returns the names of the files in folder that a page or a readme there calls unchanged copies.
func (copies *Judge) besideCopied(folder string) map[string]bool {
	if known, checked := copies.copied[folder]; checked {
		return known
	}
	copied := make(map[string]bool)
	copies.copied[folder] = copied
	read := 0
	for _, name := range copies.filesIn(folder) {
		if !besidePage.MatchString(name) {
			continue
		}
		if read++; read > maxBesidePages {
			break
		}
		text := firstBytes(copies.recentText(path.Join(folder, name)), besideBytes)
		if lower := strings.ToLower(text); !containsAny(lower, []string{"unmodified", "unchanged", "verbatim", "without"}) || !mentionsCopy(lower) {
			continue
		}
		for _, statement := range unchangedCopy.FindAllStringSubmatchIndex(text, -1) {
			names, claim := text[statement[2]:statement[3]], text[statement[3]:]
			if end := sentenceEnd.FindStringIndex(claim); end != nil {
				claim = claim[:end[0]]
			}
			if !foreignSource.MatchString(claim) {
				continue
			}
			for _, file := range namedFile.FindAllString(names, -1) {
				copied[file] = true
			}
		}
	}
	return copied
}

// hasVendoredOriginal recognises js/shiv.js beside js/vendor/shiv.js, the same text in a folder of libraries. The copy
// there has to be a library: a project also puts copies of its own files under such a name.
func (copies *Judge) hasVendoredOriginal(file, text string) bool {
	if vendorPath.MatchString(file) {
		return false
	}
	return slices.ContainsFunc(copies.vendoredNames()[path.Base(file)], func(other string) bool {
		return copies.text(other) == text && copies.copyReason(other) != ""
	})
}

func (copies *Judge) vendoredNames() map[string][]string {
	if copies.vendored == nil {
		copies.vendored = make(map[string][]string)
		for _, file := range copies.inventory() {
			if isPlainScript(file) && vendorPath.MatchString(file) {
				copies.vendored[path.Base(file)] = append(copies.vendored[path.Base(file)], file)
			}
		}
	}
	return copies.vendored
}

var (
	configSourceFile = regexp.MustCompile(`(?i)(?:^|/)(?:config|domains?|routes?|static|vendor|external|manifest|sources?|games?|sites?)\.(?:[cm]?[jt]sx?|py|go|rb|php)$`)
	configCopyLine   = regexp.MustCompile(`(?i)(?://|/\*|#|\*)\s*[^\n]{0,80}?\b(?:taken|copied|vendored)\s+(?:directly\s+|verbatim\s+)?from\s+https?://(?:www\.)?(?:github\.com|gitlab\.com|bitbucket\.org)/([\w.-]+)/([\w.-]+)`)
	configDirEntry   = regexp.MustCompile(`(?i)\b(?:(?:sub)?dir(?:ectory)?|folder|root)\b`)
	configDirValue   = regexp.MustCompile(`(?i)\b(?:(?:sub)?dir(?:ectory)?|folder|root)\s*[:=]\s*["']([\w.-]{4,})["']`)
)

const configEntryLookahead = 6

// inStatedConfigFolder tells whether a file under a served or vendor folder sits in a directory that a config comment
// explicitly states was copied from an external repository.
func (copies *Judge) inStatedConfigFolder(file string) bool {
	if !libraryPath.MatchString(file) && !servedLibrary.MatchString(file) {
		return false
	}
	folders := copies.indexes.statedFolders()
	if len(folders) == 0 {
		return false
	}
	segments := strings.Split(path.Dir(file), "/")
	return slices.ContainsFunc(segments, func(segment string) bool { return folders[segment] })
}

// configStatedFolders are the folder names that a configuration comment states were copied from another repository.
func (copies *Judge) configStatedFolders() map[string]bool {
	folders := make(map[string]bool)
	for _, file := range copies.inventory() {
		if !configSourceFile.MatchString(file) {
			continue
		}
		text := firstBytes(copies.text(file), besideBytes)
		lower := strings.ToLower(text)
		if !strings.Contains(lower, "://") || !containsAny(lower, copyVerbs) {
			continue
		}
		copies.collectConfigFolders(text, folders)
	}
	return folders
}

func (copies *Judge) collectConfigFolders(text string, folders map[string]bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for index, line := range lines {
		match := configCopyLine.FindStringSubmatch(line)
		if match == nil || isLocalWork(line) {
			continue
		}
		owner, repo := strings.ToLower(match[1]), strings.TrimSuffix(match[2], ".git")
		if copies.identity().owns(owner) || copies.identity().names[repositoryName(repo)] {
			continue
		}
		limit := min(len(lines), index+1+configEntryLookahead)
		block := strings.Join(lines[index:limit], "\n")
		if isLocalWork(block) {
			continue
		}
		if name, ok := findConfigDir(lines, index+1, limit); ok && !commonFileNames[productName(name)] && copies.namesLibrary(name) {
			folders[name] = true
		}
	}
}

func findConfigDir(lines []string, start, limit int) (string, bool) {
	for next := start; next < limit; next++ {
		trimmed := strings.TrimSpace(lines[next])
		if trimmed == "" || strings.HasPrefix(trimmed, "}") {
			return "", false
		}
		if !configDirEntry.MatchString(trimmed) {
			continue
		}
		value := configDirValue.FindStringSubmatch(trimmed)
		if value == nil {
			continue
		}
		return value[1], true
	}
	return "", false
}
