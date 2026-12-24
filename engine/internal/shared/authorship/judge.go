// Package authorship tells which files of a project it does not author: third-party copies and generator output. A
// finding whose fix edits such a file is context, because the next update overwrites the edit.
package authorship

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	emittedReason   = "This file ends with its own source map, so a compiler or bundler wrote it. Review the original source."
	writtenReason   = "A script or generator configuration in this project writes this file. Review that source instead."
	upstreamReason  = "This file carries another project's attribution and matches its published name or location. Check upstream before editing the copy."
	generatorReason = "The page says a tool generated it. Change the source or the generator instead."
	bundleReason    = "This file holds several named modules, so a build tool joined it. Review the original sources."
	vendorReason    = "This file sits in a folder of downloaded libraries. Check upstream before editing the copy."
	groupReason     = "Every file in this group belongs to a library copy or build output. Review the original sources."
)

// A finding of these rules asks for the file to go, which holds for a copy too.
var keptInCopies = map[string]bool{"unreferenced-file": true}

// A finding of these rules names a group of files, and the project can change it while it authors any of them.
var needsEveryFile = map[string]bool{"duplicate-implementation": true, "dependency-cycle": true}

// Judge classifies the files of one project. It reads a file only when a finding asks about it, and is not safe for
// concurrent use.
type Judge struct {
	files   vfs.FS
	root    string
	list    func() []string
	listed  []string
	reasons map[string]string
	outputs *writtenFiles
	project *projectIdentity
	// Keyed by folder.
	licensed    map[string]bool
	vendorDumps map[string]bool
	// Keyed by the text of a header comment.
	attributions map[string]*attribution
}

// NewJudge returns nil without a project to judge. list names the project's files relative to root and runs at most
// once, when the first judgement needs it.
func NewJudge(files vfs.FS, root string, list func() []string) *Judge {
	if files == nil || root == "" || list == nil {
		return nil
	}
	return &Judge{
		files: files, root: strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/"), list: list,
		reasons: make(map[string]string), licensed: make(map[string]bool), vendorDumps: make(map[string]bool),
		attributions: make(map[string]*attribution),
	}
}

func (copies *Judge) inventory() []string {
	if copies.listed == nil {
		copies.listed = copies.list()
		if copies.listed == nil {
			copies.listed = []string{}
		}
	}
	return copies.listed
}

// Verdict returns why a finding of ruleID in file is context, or "". related are the other files of a finding about a
// group. Files are relative to the root. A nil Judge judges nothing.
func (copies *Judge) Verdict(ruleID, file string, related []string) string {
	if copies == nil || keptInCopies[ruleID] {
		return ""
	}
	if !needsEveryFile[ruleID] {
		return copies.Reason(file)
	}
	for _, site := range append([]string{file}, related...) {
		if copies.Reason(site) == "" {
			return ""
		}
	}
	return groupReason
}

// Contextualize marks the findings in files this project does not author.
func (copies *Judge) Contextualize(findings []*rule.Finding) {
	for _, finding := range findings {
		if copies == nil || finding.String("contextualReason") != "" {
			continue
		}
		var related []string
		if needsEveryFile[finding.RuleID()] {
			related = relatedFiles(finding)
		}
		if reason := copies.Verdict(finding.RuleID(), finding.File(), related); reason != "" {
			finding.Set("contextualReason", reason)
		}
	}
}

func relatedFiles(finding *rule.Finding) []string {
	sites := []string{}
	related, _ := finding.Get("related")
	switch entries := related.(type) {
	case []any:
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
	case []*rule.Object:
		for _, site := range entries {
			sites = append(sites, site.String("file"))
		}
	}
	return sites
}

func (copies *Judge) text(file string) string {
	text, _ := copies.files.ReadFile(copies.root + "/" + file)
	return text
}

// Reason returns why the project does not author file, or "".
func (copies *Judge) Reason(file string) string {
	known, checked := copies.reasons[file]
	if !checked {
		known = copies.classify(file)
		copies.reasons[file] = known
	}
	return known
}

var scriptExtensions = []string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".tsx", ".mts", ".cts"}

func (copies *Judge) classify(file string) string {
	switch extension := strings.ToLower(path.Ext(file)); {
	case extension == ".html" || extension == ".htm":
		if isGeneratedPage(copies.text(file)) {
			return generatorReason
		}
		return ""
	case !slices.Contains(scriptExtensions, extension):
		return ""
	}
	text := copies.text(file)
	switch {
	case text == "":
		return ""
	case isPlainScript(file) && hasOwnSourceMap(text):
		return emittedReason
	case isPlainScript(file) && isJoinedBundle(text):
		return bundleReason
	case copies.isWritten(file):
		return writtenReason
	case copies.isUpstream(file, text):
		return upstreamReason
	case isPlainScript(file) && copies.inVendorDump(file, text):
		return vendorReason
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

func (copies *Judge) isWritten(file string) bool {
	if copies.outputs == nil {
		copies.outputs = findWrittenFiles(copies.inventory(), copies.text)
	}
	return copies.outputs.include(file)
}
