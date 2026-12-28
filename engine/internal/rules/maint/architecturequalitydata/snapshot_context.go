package architecturequalitydata

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// GeneratedSourceReason keeps a finding out of the default report: the generator is what can be changed.
const GeneratedSourceReason = "This source is marked as generated; review the generator."

const (
	generatedPathReason = "The name or folder of this file marks it as generated; review the generator."
	bundledSourceReason = "This source reads as minified or bundled output; review the original source."
)

// SourceGroups is the object createSourceGroups returns: the generated and bundled files seen so far and the
// recorder that fills them.
type SourceGroups struct {
	Notices   *jskit.Set[string]
	Generated *jskit.Set[string]
	Bundles   *jskit.Set[string]
	Record    func(file string, analysis *model.AnalyzedSource)
}

func CreateSourceGroups() SourceGroups {
	notices := jskit.NewSet[string]()
	generated := jskit.NewSet[string]()
	bundles := jskit.NewSet[string]()
	record := func(file string, analysis *model.AnalyzedSource) {
		if analysis.GenerationNotice {
			notices.Add(file)
		}
		if analysis.Generated {
			generated.Add(file)
		}
		if analysis.Bundled {
			bundles.Add(file)
		}
	}
	return SourceGroups{Generated: generated, Notices: notices, Bundles: bundles, Record: record}
}

var archivedSnapshotPath = jsre.MustCompile(
	`(?:^|\/)(?:handoffs?|archives?|snapshots?)\/(?:[^/]+\/)*?(?:before|after|baseline)\/(.+\/.+)`, "i")

// A before/after tree in an archive is useful evidence only when a live counterpart exists.
func ArchivedCopies(files []string) *jskit.Set[string] {
	snapshots := jskit.NewMap[string, string]()
	suffixes := jskit.NewSet[string]()
	for _, file := range files {
		match := archivedSnapshotPath.Exec(file)
		if match != nil {
			suffix, _ := match.Group(1)
			snapshots.Set(file, suffix)
			suffixes.Add(suffix)
		}
	}
	confirmed := jskit.NewSet[string]()
	if snapshots.Len() == 0 {
		return confirmed
	}
	live := jskit.NewSet[string]()
	for _, file := range files {
		if snapshots.Has(file) {
			continue
		}
		suffix := file
		for jskit.IndexOf(suffix, "/") >= 0 {
			if suffixes.Has(suffix) {
				live.Add(suffix)
			}
			suffix = jskit.SliceFrom(suffix, jskit.IndexOf(suffix, "/")+1)
		}
	}
	snapshots.Each(func(file string, suffix string) {
		if live.Has(suffix) {
			confirmed.Add(file)
		}
	})
	return confirmed
}

// Findings in these rules describe request-path code, so tests, seeds and operator scripts are
// context only.
var setupSourceRules = jskit.NewSet("high-branch-complexity", "deep-control-flow", "query-mutates-state")

var seedSourcePattern = jsre.MustCompile(`(?:(?:^|\/)(?:seeds?|seeders?|scripts?)\/)|(?:(?:^|[/.-])seed\.[cm]?[jt]sx?$)`, "i")

// setupSourceContext returns the reason text, or ok=false for undefined. root is "" when the TS passes undefined.
func setupSourceContext(fileSystem vfs.FS, file string, root string) (string, bool) {
	testPath := file
	if root != "" {
		testPath = resolvePath(root, file)
	}
	if sharedmisc.TestPathKindInProject(fileSystem, testPath, func(string) string { return file }) != sharedmisc.TestPathNone {
		return "This source is a test rather than a request path.", true
	}
	if seedSourcePattern.Test(file) {
		return "This source is seed or script tooling rather than a request path.", true
	}
	return "", false
}

// resolvePath is path.resolve(root, file) on forward slashes: the engine's file system takes posix paths, and every
// reader of the result normalizes slashes first.
func resolvePath(root string, file string) string {
	normalizedFile := system.NormalizeSlashes(file)
	if nodepath.Posix.IsAbsolute(normalizedFile) || nodepath.Win32.IsAbsolute(normalizedFile) {
		return nodepath.Posix.Normalize(normalizedFile)
	}
	return nodepath.Posix.Normalize(system.NormalizeSlashes(root) + "/" + normalizedFile)
}

var vendorAttributionFiles = []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "NOTICE", "NOTICE.txt", "NOTICE.md"}

const (
	maxVendorAttributionBytes = 8 * 1024
	utf8ByteOrderMarkSize     = 3
)

var namedCopyright = jsre.MustCompile(`^[ \t]*(?:copyright(?:[ \t]+\(c\))?|©)[ \t]+\d{4}\b[ \t]+\p{L}`, "imu")

// readBoundedFixText is readBoundedFixText of lib/shared/fix/read-fix-text.ts: the UTF-8 text of a regular file of at
// most maximumBytes, or ok false. The TS opens the file itself; the Go side reads through the engine's file system, so
// every read is reported to the outcome cache. The file system decodes a byte order mark (UTF-16 text is converted,
// the UTF-8 mark dropped) where Node reads raw bytes, so both are recovered from the size on disk: a UTF-16 file is
// not UTF-8 and reads as unreadable, a UTF-8 mark is put back.
// TODO(F-scan-program): Node keeps readBoundedFixText; confirm the engine's file system reports bytes the same way.
func readBoundedFixText(fileSystem vfs.FS, filename string, maximumBytes int) (string, bool) {
	info := fileSystem.Stat(filename)
	if info == nil || !info.Mode().IsRegular() || info.Size() > int64(maximumBytes) {
		return "", false
	}
	text, readable := fileSystem.ReadFile(filename)
	if !readable || !utf8.ValidString(text) {
		return "", false
	}
	switch info.Size() {
	case int64(len(text)):
	case int64(len(text) + utf8ByteOrderMarkSize):
		text = "\uFEFF" + text
	default:
		return "", false
	}
	return text, true
}

func isVendoredFlowSource(fileSystem vfs.FS, file string, root string) bool {
	normalized := system.NormalizeSlashes(file)
	if sharedmisc.IsVendoredMinified(nodepath.Posix.Basename(normalized)) {
		return true
	}
	if root == "" {
		return false
	}
	directory := nodepath.Posix.Dirname(normalized)
	// Look inside an individual vendor module. A license at the vendor collection or package root
	// can cover unrelated files.
	if !maintanalysis.IsVendoredSourcePath(directory) {
		return false
	}
	absolute := nodepath.Posix.Join(system.NormalizeSlashes(root), directory)
	manifest := nodepath.Posix.Join(absolute, "package.json")
	if fileSystem.FileExists(manifest) || fileSystem.DirectoryExists(manifest) {
		return false
	}
	for _, name := range vendorAttributionFiles {
		text, readable := readBoundedFixText(fileSystem, nodepath.Posix.Join(absolute, name), maxVendorAttributionBytes)
		if readable && namedCopyright.Test(text) {
			return true
		}
	}
	return false
}

// relatedFiles lists the `file` of each entry of finding.related; an absent or non-array value is [].
func relatedFiles(finding *rule.Finding) []string {
	related, found := finding.Get("related")
	if !found {
		return nil
	}
	var files []string
	switch entries := related.(type) {
	case []any:
		for _, entry := range entries {
			files = append(files, siteFile(entry))
		}
	case []*rule.Finding:
		for _, entry := range entries {
			files = append(files, entry.File())
		}
	case []*rule.Object:
		for _, entry := range entries {
			files = append(files, entry.String("file"))
		}
	}
	return files
}

func siteFile(site any) string {
	switch entry := site.(type) {
	case *rule.Finding:
		return entry.File()
	case *rule.Object:
		return entry.String("file")
	}
	return ""
}

// ProjectSources is what SourceContext knows about the project besides the finding. Root is "" when the TS passes
// undefined; Bundles is nil when undefined.
type ProjectSources struct {
	Notices     *jskit.Set[string]
	Files       vfs.FS
	Root        string
	Archived    *jskit.Set[string]
	Generated   *jskit.Set[string]
	Bundles     *jskit.Set[string]
	PluginTypes map[string]bool
}

// generatedReason names the evidence. Without a notice in the file, its path or its shape put it in the generated group.
func (known ProjectSources) generatedReason(file string) string {
	switch {
	case known.Notices == nil || known.Notices.Has(file):
		return GeneratedSourceReason
	case strings.HasSuffix(strings.ToLower(file), ".min.js"):
		return bundledSourceReason
	case sharedmisc.IsGeneratedPath(file):
		return generatedPathReason
	}
	return bundledSourceReason
}

// The Joplin generator replaces api/ on plugin updates. A directory named api
// alone is not evidence that the framework owns the types.
func pluginAPITypes(known ProjectSources, file string) bool {
	if known.Files == nil || !strings.HasSuffix(file, "api/types.ts") {
		return false
	}
	if generated, checked := known.PluginTypes[file]; checked {
		return generated
	}
	generated := isPluginScaffold(known, file)
	if known.PluginTypes != nil {
		known.PluginTypes[file] = generated
	}
	return generated
}

func isPluginScaffold(known ProjectSources, file string) bool {
	root, matched := strings.CutSuffix(resolvePath(known.Root, file), "/api/types.ts")
	if !matched || !known.Files.FileExists(root+"/api/Joplin.d.ts") || !known.Files.FileExists(root+"/src/manifest.json") {
		return false
	}
	const maxManifestBytes = 64 * 1024
	text, ok := readBoundedFixText(known.Files, root+"/package.json", maxManifestBytes)
	if !ok {
		return false
	}
	var manifest struct {
		Scripts struct{ Update string }
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return false
	}
	commands := strings.Split(manifest.Scripts.Update, "&&")
	return strings.TrimSpace(commands[len(commands)-1]) == "yo joplin --update"
}

// SourceContext returns the reason text, or ok=false for undefined.
func SourceContext(known ProjectSources, finding *rule.Finding) (string, bool) {
	fileSystem, root := known.Files, known.Root
	snapshots, generated, bundles := known.Archived, known.Generated, known.Bundles
	ruleId := finding.RuleID()
	file := finding.File()
	if (ruleId == "unused-export" || ruleId == "unreferenced-file") && known.Notices != nil && known.Notices.Has(file) {
		return GeneratedSourceReason, true
	}
	if ruleId == "unused-export" && analysis.PinnedForkExport(fileSystem, root, file) {
		return "This export belongs to a licensed library fork pinned to an upstream revision. Check its public API before removing it.", true
	}
	if ruleId == "explicit-any" && pluginAPITypes(known, file) {
		return "The Joplin plugin generator replaces these API types on update. Review the framework source.", true
	}
	if setupSourceRules.Has(ruleId) {
		if reason, found := setupSourceContext(fileSystem, file, root); found {
			return reason, true
		}
	}
	if ruleId != "high-branch-complexity" && ruleId != "deep-control-flow" && ruleId != "duplicate-implementation" {
		return "", false
	}
	if ruleId == "duplicate-implementation" {
		sites := append([]string{file}, relatedFiles(finding)...)
		outsideBundles := 0
		outsideSnapshots := 0
		for _, site := range sites {
			if bundles == nil || !bundles.Has(site) {
				outsideBundles++
			}
			if !snapshots.Has(site) {
				outsideSnapshots++
			}
		}
		if bundles != nil && bundles.Len() > 0 && len(sites) > 1 && outsideBundles < 2 {
			return "Attributed library bundles account for the duplicate group.", true
		}
		if outsideSnapshots == len(sites) || outsideSnapshots >= 2 {
			return "", false
		}
		return "Historical snapshot locations account for the duplicate group.", true
	}
	if bundles != nil && bundles.Has(file) {
		return "This source appears to be a bundled library with upstream attribution.", true
	}
	if generated.Has(file) {
		return known.generatedReason(file), true
	}
	if snapshots.Has(file) {
		return "Archived before/after source has a corresponding live project file.", true
	}
	if isVendoredFlowSource(fileSystem, file, root) {
		return "This source is vendored or minified.", true
	}
	return "", false
}
