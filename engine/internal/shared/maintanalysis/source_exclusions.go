package maintanalysis

import (
	"encoding/json"
	"io/fs"
	"math"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Third-party code and sample material that the project does not own, so its style is not the
// project's to fix.
var vendoredOrSamplePath = jsre.MustCompile(`(?:(?:^|\/)(?:assets|__fixtures__|__testfixtures__|fixtures?|docs?|documentation|examples?|\.github)\/)|(?:\.(?:input|output)\.[cm]?[jt]sx?$)`, "i")
var vendoredPath = jsre.MustCompile(`(?:^|\/)(?:vendors?|third[-_]party)\/`, "i")

const (
	largeFileCharacters         = 200_000
	largeLicensedFileCharacters = 50_000
	licenseHeaderCharacters     = 2048
)

var libraryLicenseMarker = jsre.MustCompile(`@license|@preserve`, "")
var eslintDirective = jsre.MustCompile(`^\s*(eslint|oxlint)-(disable-next-line|disable-line|disable|enable)\b(.*)$`, "s")

var scriptExtension = jsre.MustCompile(`\.[cm]?js$`, "i")
var bundleFolder = jsre.MustCompile(`(?:^|\/)(?:assets|debug|dist|vendor)\/`, "i")
var linkUrl = jsre.MustCompile(`@link\s+https?:\/\/`, "")
var copyrightWord = jsre.MustCompile(`\bcopyright\b`, "i")
var versionNumber = jsre.MustCompile(`\bv?\d+\.\d+\.\d+\b`, "")
var assetsFolder = jsre.MustCompile(`(?:^|\/)assets\/`, "i")
var authorUrl = jsre.MustCompilePredicate(`@author\b[^\n]*https?:\/\/`, `@author\b(?:(?!@author\b)[^\n])*https?:\/\/`, "")
var revisionOrVersion = jsre.MustCompile(`\b(?:REVISION|VERSION)\s*:\s*['"]\d`, "")

// NO_CONSOLE_RULES and NO_UNUSED_RULES are read-only lists (Go has no const slices).
var NO_CONSOLE_RULES = []string{"no-console"}

var NO_UNUSED_RULES = []string{
	"no-unused-vars",
	"@typescript-eslint/no-unused-vars",
	"unused-imports/no-unused-imports",
	"unused-imports/no-unused-vars",
}

func IsVendoredOrSamplePath(file string) bool {
	return IsVendoredSourcePath(file) || vendoredOrSamplePath.Test(system.NormalizeSlashes(file))
}

func IsVendoredSourcePath(file string) bool {
	return vendoredPath.Test(system.NormalizeSlashes(file))
}

// IsBundledLibrary: a bundled third-party library is not minified, so its size and license banner give it away.
func IsBundledLibrary(sourceFile *ast.SourceFile) bool {
	text := sourceFile.Text()
	length := jskit.Length(text)
	if length > largeFileCharacters {
		return true
	}
	return length > largeLicensedFileCharacters &&
		libraryLicenseMarker.Test(jskit.Slice(text, 0, licenseHeaderCharacters))
}

func IsAttributedBundle(source *ast.SourceFile, file string) bool {
	if !scriptExtension.Test(file) || jskit.Length(source.Text()) <= largeLicensedFileCharacters {
		return false
	}
	normalized := system.NormalizeSlashes(file)
	if !bundleFolder.Test(normalized) {
		return false
	}
	header := jskit.Slice(source.Text(), 0, licenseHeaderCharacters)
	var banner *ast.CommentRange
	for commentRange := range scanner.GetLeadingCommentRanges(nil, header, 0) {
		if commentRange.Kind == ast.KindMultiLineCommentTrivia {
			found := commentRange
			banner = &found
			break
		}
	}
	if banner == nil {
		return false
	}
	notice := header[banner.Pos():banner.End()]
	if libraryLicenseMarker.Test(notice) && linkUrl.Test(notice) {
		return copyrightWord.Test(notice) &&
			versionNumber.Test(notice) &&
			strings.Contains(header, "module.exports") &&
			strings.Contains(header, "define.amd")
	}
	return assetsFolder.Test(normalized) &&
		authorUrl.Test(notice) &&
		revisionOrVersion.Test(header)
}

// mayStartComments reports whether the compiler's comment scan from position could find a comment: it only passes
// white space and ends at any other ASCII byte than a slash. Most node positions are followed by code, and scanning
// each of them costs more than the whole walk. Position 0 may hold a shebang line ahead of the comments.
func mayStartComments(text string, position int) bool {
	if position == 0 {
		return true
	}
	for ; position < len(text); position++ {
		switch character := text[position]; character {
		case ' ', '\t', '\n', '\r', '\v', '\f':
		case '/':
			return true
		default:
			return character >= utf8.RuneSelf
		}
	}
	return false
}

func CommentRangesOf(sourceFile *ast.SourceFile) []ast.CommentRange {
	seenPositions := map[int]bool{}
	ranges := map[int]ast.CommentRange{}
	text := sourceFile.Text()
	collectAt := func(position int) {
		if !mayStartComments(text, position) || seenPositions[position] {
			return
		}
		seenPositions[position] = true
		// A directive after code on the same line (`setup(); // @ts-ignore`) is a trailing comment of the previous token.
		for commentRange := range scanner.GetLeadingCommentRanges(nil, text, position) {
			ranges[commentRange.Pos()] = commentRange
		}
		for commentRange := range scanner.GetTrailingCommentRanges(nil, text, position) {
			ranges[commentRange.Pos()] = commentRange
		}
	}
	WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		collectAt(node.Pos())
		// A comment before a token that is no node (`}`, `|`, `)`) only shows from the end of the node ahead of it.
		collectAt(node.End())
	})
	positions := make([]int, 0, len(ranges))
	for position := range ranges {
		positions = append(positions, position)
	}
	sort.Ints(positions)
	sorted := make([]ast.CommentRange, 0, len(positions))
	for _, position := range positions {
		sorted = append(sorted, ranges[position])
	}
	return sorted
}

func directiveCovers(ruleList string, rules []string) bool {
	listed := []string{}
	for entry := range strings.SplitSeq(strings.SplitN(ruleList, "--", 2)[0], ",") {
		if trimmed := jskit.Trim(entry); trimmed != "" {
			listed = append(listed, trimmed)
		}
	}
	if len(listed) == 0 {
		return true
	}
	for _, entry := range listed {
		for _, candidate := range rules {
			if candidate == entry {
				return true
			}
		}
	}
	return false
}

type disabledRange struct{ start, end int }

// EslintDisabledLines: lines (1-based) on which ESLint directives switch off any of rules. A bare
// eslint-disable covers every rule, and a block disable lasts until a matching eslint-enable.
// The TS default of includeOxlint is false.
func EslintDisabledLines(sourceFile *ast.SourceFile, rules []string, includeOxlint bool) func(line int) bool {
	text := sourceFile.Text()
	if !strings.Contains(text, "eslint-") && !(includeOxlint && strings.Contains(text, "oxlint-")) {
		return func(int) bool { return false }
	}
	singleLines := map[int]bool{}
	var ranges []disabledRange
	openStart := 0
	hasOpenStart := false
	closeOpenRange := func(end int) {
		if hasOpenStart {
			ranges = append(ranges, disabledRange{openStart, end})
		}
		hasOpenStart = false
	}
	for _, comment := range CommentRangesOf(sourceFile) {
		end := comment.End()
		if comment.Kind == ast.KindMultiLineCommentTrivia {
			end -= 2
		}
		match := eslintDirective.Exec(sliceBytes(text, comment.Pos()+2, end))
		if match == nil {
			continue
		}
		tool, _ := match.Group(1)
		if !includeOxlint && tool == "oxlint" {
			continue
		}
		kind, _ := match.Group(2)
		ruleList, _ := match.Group(3)
		if tool == "eslint" && comment.Kind == ast.KindSingleLineCommentTrivia && (kind == "disable" || kind == "enable") {
			continue
		}
		if !directiveCovers(ruleList, rules) {
			continue
		}
		position := comment.Pos()
		if kind == "disable-next-line" {
			position = comment.End()
		}
		line := tsx.ECMALine(sourceFile, position) + 1
		switch kind {
		case "disable-next-line":
			singleLines[line+1] = true
		case "disable-line":
			singleLines[line] = true
		case "disable":
			if !hasOpenStart {
				openStart, hasOpenStart = line, true
			}
		default:
			closeOpenRange(line)
		}
	}
	closeOpenRange(math.MaxInt)
	return func(line int) bool {
		if singleLines[line] {
			return true
		}
		for _, candidate := range ranges {
			if candidate.start <= line && line <= candidate.end {
				return true
			}
		}
		return false
	}
}

// sliceBytes is text.slice(start, end) over byte offsets (comment ranges are UTF-8 byte offsets); an end before
// start gives the empty string, as in JavaScript.
func sliceBytes(text string, start int, end int) string {
	if end <= start {
		return ""
	}
	return text[start:end]
}

// A library copied into an application keeps its composer.json and licence. The manifest alone does not say whose it is:
// applications keep the name of the skeleton they started from, and local packages carry vendors of their own. So the
// copy must name other authors than the application's manifest does, and the application must not load or replace it
// as a package of its own.
type composerManifest struct {
	Name         string
	Authors      []struct{ Name string }
	Replace      map[string]any
	Repositories any
}

const maxLibraryDepth = 8

var licenceFiles = []string{"LICENSE", "LICENSE.md", "LICENSE.txt", "LICENCE", "COPYING"}

// ForeignPackageRoot is the folder, relative to root, of the separately licensed composer package of other authors that
// holds file, or "". read returns the text of a small file at an absolute path, "" when it is missing.
func ForeignPackageRoot(read func(name string) string, root, file string) string {
	if !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return ""
	}
	root = strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/")
	for folder, depth := path.Dir(file), 0; folder != "." && depth < maxLibraryDepth; folder, depth = path.Dir(folder), depth+1 {
		manifest := read(path.Join(root, folder, "composer.json"))
		if manifest == "" {
			continue
		}
		if isForeignPackage(read, root, folder, manifest) {
			return folder
		}
		return ""
	}
	return ""
}

func isForeignPackage(read func(name string) string, root, folder, manifest string) bool {
	library, readLibrary := parseComposer(manifest)
	project, readProject := parseComposer(read(path.Join(root, "composer.json")))
	if !readLibrary || !readProject || !slices.ContainsFunc(licenceFiles, func(name string) bool { return read(path.Join(root, folder, name)) != "" }) {
		return false
	}
	vendor, _, scoped := strings.Cut(library.Name, "/")
	projectVendor, _, projectScoped := strings.Cut(project.Name, "/")
	if _, replaced := project.Replace[library.Name]; !scoped || !projectScoped || replaced || strings.EqualFold(vendor, projectVendor) {
		return false
	}
	return otherAuthors(library, project) && !slices.ContainsFunc(pathRepositories(project.Repositories), func(local string) bool {
		return folder == local || strings.HasPrefix(folder, local+"/")
	})
}

func parseComposer(text string) (composerManifest, bool) {
	var manifest composerManifest
	return manifest, text != "" && json.Unmarshal([]byte(text), &manifest) == nil
}

// otherAuthors needs authors on both sides: without them the manifests do not say who wrote either.
func otherAuthors(library, project composerManifest) bool {
	projectAuthors := map[string]bool{}
	for _, author := range project.Authors {
		if name := strings.ToLower(strings.Join(strings.Fields(author.Name), " ")); name != "" {
			projectAuthors[name] = true
		}
	}
	named := false
	for _, author := range library.Authors {
		name := strings.ToLower(strings.Join(strings.Fields(author.Name), " "))
		if projectAuthors[name] {
			return false
		}
		named = named || name != ""
	}
	return named && len(projectAuthors) > 0
}

// pathRepositories lists the local folders the project installs as packages; a wildcard covers the folder before it.
func pathRepositories(repositories any) []string {
	var entries []any
	switch value := repositories.(type) {
	case []any:
		entries = value
	case map[string]any:
		for _, entry := range value {
			entries = append(entries, entry)
		}
	}
	folders := []string{}
	for _, entry := range entries {
		repository, ok := entry.(map[string]any)
		url, hasURL := repository["url"].(string)
		if !ok || !hasURL || repository["type"] != "path" {
			continue
		}
		local, _, _ := strings.Cut(url, "*")
		folders = append(folders, path.Clean(strings.TrimSuffix(strings.TrimPrefix(local, "./"), "/")))
	}
	return folders
}
