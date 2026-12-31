// Package authorship tells which files of a project it does not author: third-party copies and generator output. A
// finding whose fix edits such a file is context, because the next update overwrites the edit.
package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	emittedReason   = "This file carries its own source map or a content hash, so a compiler or bundler wrote it. Review the original source."
	writtenReason   = "A script or generator configuration in this project writes this file. Review that source instead."
	upstreamReason  = "This file carries another project's attribution and matches its published name or location. Check upstream before editing the copy."
	generatorReason = "The markup of this page carries the marks of a tool that writes pages. Change the source or the generator instead."
	bundleReason    = "This file holds several named modules or source files, so a build tool joined it. Review the original sources."
	vendorReason    = "This file sits in a folder of downloaded libraries. Check upstream before editing the copy."
	groupReason     = "Every file in this group belongs to a library copy or build output. Review the original sources."
)

// A finding of these rules names a group of files, and the project can change it while it authors any of them.
var needsEveryFile = map[string]bool{duplicateRule: true, "dependency-cycle": true}

// The fix of this rule deletes the file. That is right for leftover tool output too, but not for part of a library.
const deletionRule = "unreferenced-file"

// Judge classifies the files of one project. It reads a file only when a finding asks about it, and is not safe for
// concurrent use.
type Judge struct {
	files   vfs.FS
	root    string
	list    func() []string
	listed  []string
	sorted  []string
	reasons map[string]string
	// What the text of a file says about the tool that wrote it.
	stated  map[string]string
	origins map[string]string
	project *projectIdentity
	// indexes are read from the whole project and shared by the judge's shards.
	indexes *projectIndexes
	// shards are nil until enough findings are open at once (shardsFor).
	shards []*Judge
	// The patterns of the project's own packages, nil until read.
	workspaces []string
	// Keyed by folder.
	licensed    map[string]bool
	vendorDumps map[string]bool
	folders     map[string]string
	independent map[string]bool
	importPaths map[string]bool
	unserved    map[string]bool
	// The versions of a built site, keyed by the folder that holds them.
	snapshotSites map[string]map[string]bool
	// The holders of the licence in a folder that also holds the readme of a library.
	documented map[string][]string
	entries    map[string][]string
	copied     map[string]map[string]bool
	// Keyed by file name, nil until read.
	vendored   map[string][]string
	attributes *linguistRules
	recent     []recentFile
	// Keyed by file.
	installations map[string]installation
	beyond        map[string]bool
	manifests     map[packageKey]*packageManifest
	// Keyed by package name, nil until read.
	published map[string]bool
	// Keyed by the text of a header comment.
	attributions map[string]*attribution
	// Keyed by file extension.
	notices map[string][]noticedFile
	// What the tests directly in a folder name their file snapshots.
	snapshots map[string][]*regexp.Regexp
	// The folders that are copies of well-known products, nil until asked.
	products *productIndex
	// The entries of the project's lint and format ignore files, nil until read.
	ignoredEntries *ignoreEntries
	// Keyed by file.
	regions map[string][]lineRange
	// Keyed by folder.
	vendoredSources map[string]string
	// Keyed by folder and the holders that sign it.
	signedModules map[string]bool
	// Keyed by file name, nil until asked.
	named map[string][]string
	// The scripts that can render pages, nil until asked.
	writers      []pageWriter
	concatenated []concatenation
	// The pages that build files copy with cp, read together with concatenated.
	duplicated []pageCopy
	// Keyed by file.
	templates map[string]pageTemplate
	// The folders that an UPSTREAM.md covers, nil until asked.
	upstreams map[string]bool
	// The folders of the packages that .gitattributes marks as vendored, nil until read.
	declared []string
	// The files that the Go generators write, nil until read.
	goWritten []string
	// The Python scripts of the project, nil until asked.
	python []string
	// Whether a folder holds pages that a browser saved, keyed by folder.
	savedTrees map[string]bool
	// The folders of unpacked e-books that others wrote, nil until asked.
	books map[string]bool
}

// NewJudge returns nil without a project to judge. list names the project's files relative to root and runs at most
// once, when the first judgement needs it.
func NewJudge(files vfs.FS, root string, list func() []string) *Judge {
	if files == nil || root == "" || list == nil {
		return nil
	}
	judge := &Judge{
		files: files, root: strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/"), list: list,
		reasons: make(map[string]string), stated: make(map[string]string), origins: make(map[string]string), licensed: make(map[string]bool), vendorDumps: make(map[string]bool),
		folders: make(map[string]string), independent: make(map[string]bool), importPaths: make(map[string]bool), unserved: make(map[string]bool), documented: make(map[string][]string),
		entries: make(map[string][]string), copied: make(map[string]map[string]bool),
		snapshotSites: make(map[string]map[string]bool),
		attributions:  make(map[string]*attribution),
		notices:       make(map[string][]noticedFile),
		snapshots:     make(map[string][]*regexp.Regexp),
		regions:       make(map[string][]lineRange), vendoredSources: make(map[string]string),
		signedModules: make(map[string]bool), templates: make(map[string]pageTemplate), savedTrees: make(map[string]bool),
		installations: make(map[string]installation), beyond: make(map[string]bool), manifests: make(map[packageKey]*packageManifest),
	}
	judge.indexes = newProjectIndexes(judge)
	return judge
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
	if copies == nil {
		return ""
	}
	if ruleID == deletionRule {
		return copies.copyReason(file)
	}
	if ruleID == duplicateRule {
		sites := []site{{file: file}}
		for _, other := range related {
			sites = append(sites, site{file: other})
		}
		return copies.duplicateReason(sites)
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

// Contextualize marks the findings in files this project does not author. It works on up to `workers` goroutines.
func (copies *Judge) Contextualize(findings []*rule.Finding, workers int) {
	if copies == nil {
		return
	}
	open := slices.DeleteFunc(slices.Clone(findings), func(finding *rule.Finding) bool { return finding.String("contextualReason") != "" })
	copies.readStatements(open, workers)
	// A finding can be a related place of another, so none changes before all are judged.
	reasons := make([]string, len(open))
	shards := copies.shardsFor(len(open), workers)
	parallel.For(len(shards), workers, func(shard int) {
		for index, finding := range open {
			if shardOf(finding.File(), len(shards)) == shard {
				reasons[index] = shards[shard].findingReason(finding)
			}
		}
	})
	for index, reason := range reasons {
		if reason != "" {
			open[index].Set("contextualReason", reason)
		}
	}
}

// findingReason returns why the finding is context, or "".
func (copies *Judge) findingReason(finding *rule.Finding) string {
	if finding.RuleID() == duplicateRule {
		return copies.duplicateReason(append([]site{{finding.File(), finding.Line()}}, relatedSites(finding)...))
	}
	if !needsEveryFile[finding.RuleID()] && finding.RuleID() != deletionRule && copies.inGeneratedRegion(finding.File(), finding.Line()) {
		return generatedRegionReason
	}
	var related []string
	if needsEveryFile[finding.RuleID()] {
		related = relatedFiles(finding)
	}
	return copies.Verdict(finding.RuleID(), finding.File(), related)
}

// readStatements reads ahead what the judgement of most files needs. The rest depends on other files and runs in order.
func (copies *Judge) readStatements(findings []*rule.Finding, workers int) {
	files := []string{}
	add := func(file string) {
		if _, listed := copies.stated[file]; !listed && copies.locatedOutput(file) == "" {
			copies.stated[file] = ""
			files = append(files, file)
		}
	}
	for _, finding := range findings {
		if finding.RuleID() == deletionRule {
			continue
		}
		add(finding.File())
		if finding.RuleID() == duplicateRule {
			for _, place := range relatedSites(finding) {
				add(place.file)
			}
		}
	}
	reasons := make([]string, len(files))
	regions := make([][]lineRange, len(files))
	parallel.For(len(files), workers, func(index int) {
		text := copies.text(files[index])
		reasons[index], regions[index] = statedOutput(files[index], text), markedRegions(text)
	})
	for index, file := range files {
		copies.stated[file], copies.regions[file] = reasons[index], regions[index]
	}
}

func relatedFiles(finding *rule.Finding) []string {
	files := []string{}
	for _, place := range relatedSites(finding) {
		files = append(files, place.file)
	}
	return files
}

func relatedSites(finding *rule.Finding) []site {
	sites := []site{}
	related, _ := finding.Get("related")
	switch entries := related.(type) {
	case []any:
		for _, entry := range entries {
			switch location := entry.(type) {
			case *rule.Object:
				sites = append(sites, objectSite(location))
			case *rule.Finding:
				sites = append(sites, site{location.File(), location.Line()})
			default:
				sites = append(sites, site{})
			}
		}
	case []*rule.Object:
		for _, location := range entries {
			sites = append(sites, objectSite(location))
		}
	// The findings of the languages that ast-grep reads.
	case []*rule.Finding:
		for _, location := range entries {
			sites = append(sites, site{location.File(), location.Line()})
		}
	}
	return sites
}

func objectSite(location *rule.Object) site {
	return site{location.String("file"), location.Int("line")}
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
	if reason := copies.toolOutput(file); reason != "" {
		return reason
	}
	if reason := copies.copyReason(file); reason != "" || !isPage(file) {
		return reason
	}
	return copies.unservedPage(file, copies.recentText(file))
}

// copyReason returns why file belongs to a library that somebody else maintains, or "".
func (copies *Judge) copyReason(file string) string {
	known, checked := copies.origins[file]
	if !checked {
		known = copies.findOrigin(file)
		copies.origins[file] = known
	}
	return known
}

func (copies *Judge) findOrigin(file string) string {
	text := copies.recentText(file)
	if text == "" {
		return ""
	}
	if reason := copies.productCopy(file, text); reason != "" {
		return reason
	}
	if reason := copies.releasedPage(file, text); reason != "" {
		return reason
	}
	if copies.inCollectedBook(file) {
		return collectedBookReason
	}
	if copies.isUpstream(file, text) {
		return upstreamReason
	}
	if reason := copies.copiedFolder(file, text); reason != "" {
		return reason
	}
	if (isPlainScript(file) || isPage(file)) && copies.inVendorDump(file, text) {
		return vendorReason
	}
	if (isPlainScript(file) || isPage(file)) && copies.inIgnoredVendor(file, text) {
		return ignoredVendorReason
	}
	return copies.marksForeign(file, text)
}

func isPage(file string) bool {
	extension := strings.ToLower(path.Ext(file))
	return extension == ".html" || extension == ".htm"
}

func (copies *Judge) isWritten(file string) bool {
	return copies.indexes.outputs().include(file)
}
