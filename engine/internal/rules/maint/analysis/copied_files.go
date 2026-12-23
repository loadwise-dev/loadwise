package analysis

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Rules whose fix edits the reported file. In a copy or in build output the
// next update overwrites that edit, so the finding is context, not work.
var editsInPlace = map[string]bool{
	"arguments-object": true, "deep-control-flow": true, "deprecated-node-api": true, "duplicate-implementation": true,
	"high-branch-complexity": true, "large-class": true, "large-module": true, "long-parameter-list": true,
	"unused-export": true, "unused-import": true, "unused-local-function": true, "unused-local-variable": true,
	"var-declaration": true,
}

const (
	emittedReason  = "This file ends with its own source map, so a compiler or bundler wrote it. Review the original source."
	writtenReason  = "A script or generator configuration in this project writes this file. Review that source instead."
	upstreamReason = "This file carries another project's attribution and matches its published name or location. Check upstream before editing the copy."
	copiesReason   = "Every implementation in this group belongs to a library copy or build output. Review the original sources."
)

// ContextualizeCopies marks findings in files this project does not author.
// It runs once the whole scan has its findings, and reads through the scan's
// file system, which still holds the text of every analysed file.
func ContextualizeCopies(files vfs.FS, root string, inventory []string, findings []*rule.Finding) {
	if files == nil || root == "" {
		return
	}
	copies := newCopiedFiles(files, root, inventory)
	for _, finding := range findings {
		if !editsInPlace[finding.RuleID()] || finding.String("contextualReason") != "" {
			continue
		}
		if finding.RuleID() == "duplicate-implementation" {
			if copies.coverDuplicates(finding) {
				finding.Set("contextualReason", copiesReason)
			}
		} else if reason := copies.reason(finding.File()); reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
}

type copiedFiles struct {
	files     vfs.FS
	root      string
	inventory []string
	reasons   map[string]string
	outputs   *writtenFiles
	project   *projectIdentity
	licensed  map[string]bool
	// Keyed by the text of a header comment.
	attributions map[string]*attribution
}

func newCopiedFiles(files vfs.FS, root string, inventory []string) *copiedFiles {
	return &copiedFiles{
		files: files, root: strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/"), inventory: inventory,
		reasons: make(map[string]string), licensed: make(map[string]bool), attributions: make(map[string]*attribution),
	}
}

func (copies *copiedFiles) text(file string) string {
	text, _ := copies.files.ReadFile(copies.root + "/" + file)
	return text
}

func (copies *copiedFiles) reason(file string) string {
	known, checked := copies.reasons[file]
	if !checked {
		known = copies.classify(file)
		copies.reasons[file] = known
	}
	return known
}

var scriptExtensions = []string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".tsx", ".mts", ".cts"}

func (copies *copiedFiles) classify(file string) string {
	if !slices.Contains(scriptExtensions, path.Ext(file)) {
		return ""
	}
	text := copies.text(file)
	switch {
	case text == "":
		return ""
	case isPlainScript(file) && hasOwnSourceMap(text):
		return emittedReason
	case copies.isWritten(file):
		return writtenReason
	case copies.isUpstream(file, text):
		return upstreamReason
	}
	return ""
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

func (copies *copiedFiles) isWritten(file string) bool {
	if copies.outputs == nil {
		copies.outputs = findWrittenFiles(copies.inventory, copies.text)
	}
	return copies.outputs.include(file)
}

// A shared helper can still be extracted when two authored sites remain, and a
// library can still be imported when one does.
func (copies *copiedFiles) coverDuplicates(finding *rule.Finding) bool {
	sites := duplicateFiles(finding)
	for _, site := range sites {
		if copies.reason(site) == "" {
			return false
		}
	}
	return len(sites) > 1
}

func duplicateFiles(finding *rule.Finding) []string {
	sites := []string{finding.File()}
	related, _ := finding.Get("related")
	entries, _ := related.([]any)
	for _, entry := range entries {
		switch site := entry.(type) {
		case *rule.Object:
			sites = append(sites, site.String("file"))
		case *rule.Finding:
			sites = append(sites, site.File())
		default:
			sites = append(sites, "")
		}
	}
	return sites
}
