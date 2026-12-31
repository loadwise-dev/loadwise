package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// documentConfig is what one code generator configuration reads.
type documentConfig struct {
	// packageFolder is all that a configuration whose documents cannot be read is taken to cover.
	packageFolder      string
	included, excluded []*system.GlobPattern
}

type generatorDocuments []documentConfig

var (
	documentsKey    = regexp.MustCompile(`(?m)(?:^|[\s{,])["']?documents["']?[ \t]*:[ \t]*`)
	yamlListElement = regexp.MustCompile(`^\s*-\s+["']?([^"'#]+?)["']?\s*(?:#.*)?$`)
	commentedLine   = regexp.MustCompile(`(?m)^[ \t]*(?://|#|/\*[^\n]*\*/[ \t]*\r?$|\* )[^\n]*`)
)

func readGeneratorDocuments(project scannedProject, inventory []string) generatorDocuments {
	var documents generatorDocuments
	var packages map[string]bool
	for _, file := range inventory {
		if !strings.Contains(file, "code") || !documentGenerator.MatchString(file) {
			continue
		}
		if packages == nil {
			packages = packageFolders(inventory)
		}
		folder := nodepath.Posix.Dirname(file)
		config := documentConfig{packageFolder: folder}
		for !packages[config.packageFolder] && config.packageFolder != "." && config.packageFolder != "/" {
			config.packageFolder = nodepath.Posix.Dirname(config.packageFolder)
		}
		for _, pattern := range documentPatterns(readSmallFile(project.fileSystem, project.root, file)) {
			config.add(folder, pattern)
		}
		documents = append(documents, config)
	}
	return documents
}

func packageFolders(inventory []string) map[string]bool {
	folders := map[string]bool{}
	for _, file := range inventory {
		if nodepath.Posix.Basename(file) == "package.json" {
			folders[nodepath.Posix.Dirname(file)] = true
		}
	}
	return folders
}

// add reads the pattern from the folder of its configuration and from each folder above it, where the generator may be
// started.
func (config *documentConfig) add(folder, pattern string) {
	path, negated := strings.CutPrefix(pattern, "!")
	for ; ; folder = nodepath.Posix.Dirname(folder) {
		expressions := toolGlobExpressions(nodepath.Posix.Join(folder, path))
		if negated {
			config.excluded = append(config.excluded, expressions...)
		} else {
			config.included = append(config.included, expressions...)
		}
		if folder == "." || folder == "/" {
			return
		}
	}
}

func (config *documentConfig) covers(file string) bool {
	if len(config.included) == 0 {
		return config.packageFolder == "." || strings.HasPrefix(file, config.packageFolder+"/")
	}
	return anyGlobMatches(config.included, file) && !anyGlobMatches(config.excluded, file)
}

// cover is whether a generator reads the file.
func (documents generatorDocuments) cover(file string) bool {
	return slices.ContainsFunc(documents, func(config documentConfig) bool { return config.covers(file) })
}

// documentPatterns reads `documents:` as a text, a list in brackets or a list of YAML lines.
func documentPatterns(config string) []string {
	config = commentedLine.ReplaceAllString(strings.ReplaceAll(config, "\r\n", "\n"), "")
	var patterns []string
	for _, key := range documentsKey.FindAllStringIndex(config, -1) {
		value := config[key[1]:]
		switch {
		case strings.HasPrefix(value, "["):
			patterns = append(patterns, listedPatterns(value)...)
		case value == "" || value[0] == '\n':
			patterns = append(patterns, yamlList(value)...)
		default:
			line, _, _ := strings.Cut(value, "\n")
			if strings.IndexByte("\"'`", line[0]) >= 0 {
				quoted, _, _ := strings.Cut(line[1:], line[:1])
				patterns = append(patterns, quoted)
			} else if unquoted := strings.TrimSuffix(strings.TrimSpace(line), ","); strings.Contains(unquoted, "/") && !strings.ContainsAny(unquoted, "\"'`(") {
				patterns = append(patterns, unquoted)
			}
		}
	}
	return slices.DeleteFunc(patterns, func(pattern string) bool { return !strings.ContainsAny(pattern, "/.*") })
}

// listedPatterns are the texts of the list that value starts with, up to its closing bracket.
func listedPatterns(value string) []string {
	var patterns []string
	depth := 0
	for position := 0; position < len(value); position++ {
		switch character := value[position]; character {
		case '[':
			depth++
		case ']':
			if depth--; depth == 0 {
				return patterns
			}
		case '"', '\'', '`':
			length := strings.IndexByte(value[position+1:], character)
			if length < 0 {
				return patterns
			}
			patterns = append(patterns, value[position+1:position+1+length])
			position += length + 1
		case '/':
			position += commentLength(value[position:])
		}
	}
	return patterns
}

// commentLength is how much to skip past a comment that starts the text, less the slash already read.
func commentLength(text string) int {
	end := ""
	switch {
	case strings.HasPrefix(text, "//"):
		end = "\n"
	case strings.HasPrefix(text, "/*"):
		end = "*/"
	default:
		return 0
	}
	if length := strings.Index(text[2:], end); length >= 0 {
		return length + len(end) + 1
	}
	return len(text)
}

func yamlList(value string) []string {
	var patterns []string
	for _, line := range strings.Split(strings.TrimLeft(value, "\r\n"), "\n") {
		element := yamlListElement.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if element == nil {
			break
		}
		patterns = append(patterns, element[1])
	}
	return patterns
}
