package fix

// Prettier presentation of fixes. Prettier runs the project's code, so what is loaded and which configs it may run is
// decided here, before the helper is asked.

import (
	_ "embed"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

// formatTimeout is generous: a run formats every changed range of every touched file in one process.
const formatTimeout = 120 * time.Second

//go:embed prettier_helper.cjs
var prettierHelper string

// projectBoundary is the folder the project's tools may live in: the enclosing Git repository, so a workspace member
// finds the Prettier installed at the repository root, or the scanned folder when it is not in a repository.
func projectBoundary(root string) string {
	for directory := root; ; directory = filepath.Dir(directory) {
		if sharedcore.IsTempRoot(observed.FS(), filepath.ToSlash(directory)) {
			return root
		}
		if exists(filepath.Join(directory, ".git")) {
			return directory
		}
		if filepath.Dir(directory) == directory {
			return root
		}
	}
}

func exists(path string) bool {
	_, err := observed.Stat(path)
	return err == nil
}

// withinProject: a package or config may be a link, including one under a linked parent folder.
func withinProject(boundary, file string) (bool, error) {
	physicalBoundary, err := observed.Realpath(boundary)
	if err != nil {
		return false, err
	}
	physicalFile, err := observed.Realpath(file)
	if err != nil {
		return false, err
	}
	return (system.IsPathInsideOrEqual(boundary, file) || system.IsPathInsideOrEqual(physicalBoundary, file)) &&
		system.IsPathInsideOrEqual(physicalBoundary, physicalFile), nil
}

// prettierPackage is the nearest node_modules/prettier at or above folder, up to the project boundary, or "". A global
// install or a copy in a parent of the project is not the project's formatter, and loading it would run code from
// outside the project.
func prettierPackage(folder, project string) (candidate, boundary string) {
	boundary = project
	if !system.IsPathInsideOrEqual(project, folder) {
		// Staged edits use real paths, even when the project was reached through an alias like /var on macOS.
		physical, err := observed.Realpath(project)
		if err != nil || !system.IsPathInsideOrEqual(physical, folder) {
			return "", ""
		}
		boundary = physical
	}
	for directory := folder; ; directory = filepath.Dir(directory) {
		candidate := filepath.Join(directory, "node_modules", "prettier")
		if manifest := filepath.Join(candidate, "package.json"); exists(manifest) {
			if inside, err := withinProject(boundary, manifest); err != nil || !inside {
				return "", ""
			}
			return candidate, boundary
		}
		if system.FileKey(directory) == system.FileKey(boundary) || filepath.Dir(directory) == directory {
			return "", ""
		}
	}
}

// helperRequest is one line for prettier_helper.cjs.
type helperRequest struct {
	Operation     string `json:"operation"`
	Entry         string `json:"entry"`
	File          string `json:"file,omitempty"`
	IgnorePath    string `json:"ignorePath,omitempty"`
	ResolveConfig bool   `json:"resolveConfig"`
	EditorConfig  bool   `json:"editorconfig"`
	Text          string `json:"text"`
	StartRow      int    `json:"startRow"`
	EndRow        int    `json:"endRow"`
}

// prettierCopy is one loaded Prettier.
type prettierCopy struct {
	helper        *nodeHelper
	entry         string
	locatesConfig bool
	// loadsConfigs: Prettier 2 locates a config with cosmiconfig, which loads (and so runs) each config it finds and
	// passes over an empty one, so its lookup is never called and any config above the boundary skips the file.
	loadsConfigs bool
}

const firstLookupSafeMajor = 3

var majorVersion = regexp.MustCompile(`^\s*[+-]?\d+`)

func loadPrettier(helper *nodeHelper, folder, project string) (*prettierCopy, error) {
	candidate, boundary := prettierPackage(folder, project)
	if candidate == "" {
		return nil, nil
	}
	entry, err := ask[string](helper, helperRequest{Operation: "resolve", Entry: candidate})
	if err != nil {
		return nil, err
	}
	if inside, err := withinProject(boundary, entry); err != nil || !inside {
		return nil, err
	}
	found, err := ask[struct {
		Version       *string `json:"version"`
		LocatesConfig bool    `json:"locatesConfig"`
	}](helper, helperRequest{Operation: "load", Entry: entry})
	if err != nil {
		return nil, err
	}
	loadsConfigs := found.Version == nil
	if !loadsConfigs {
		major, err := strconv.Atoi(strings.TrimSpace(majorVersion.FindString(*found.Version)))
		loadsConfigs = err == nil && major < firstLookupSafeMajor
	}
	return &prettierCopy{helper, entry, found.LocatesConfig, loadsConfigs}, nil
}

// prettierConfigNames are Prettier 3's, which include every name Prettier 2 reads.
var prettierConfigNames = []string{".prettierrc", ".prettierrc.json", ".prettierrc.yml", ".prettierrc.yaml", ".prettierrc.json5",
	".prettierrc.js", "prettier.config.js", ".prettierrc.ts", "prettier.config.ts", ".prettierrc.mjs", "prettier.config.mjs",
	".prettierrc.mts", "prettier.config.mts", ".prettierrc.cjs", "prettier.config.cjs", ".prettierrc.cts", "prettier.config.cts",
	".prettierrc.toml"}

var yamlPrettierKey = regexp.MustCompile(`(?m)^["']?prettier["']?\s*:`)

// hasPrettierKey: a manifest counts only with a prettier key. It is read as data.
func hasPrettierKey(manifest string) bool {
	contents, err := observed.ReadFile(manifest)
	if err != nil {
		return false
	}
	if filepath.Ext(manifest) == ".yaml" {
		return yamlPrettierKey.Match(contents)
	}
	var parsed map[string]json.RawMessage
	if json.Unmarshal(contents, &parsed) != nil {
		return false
	}
	_, found := parsed["prettier"]
	return found
}

// prettierConfigFiles is every Prettier config from the folder up to the file system root, nearest first.
func prettierConfigFiles(folder string) []string {
	var found []string
	for directory := folder; ; directory = filepath.Dir(directory) {
		for _, name := range []string{"package.json", "package.yaml"} {
			if manifest := filepath.Join(directory, name); hasPrettierKey(manifest) {
				found = append(found, manifest)
			}
		}
		for _, name := range prettierConfigNames {
			if config := filepath.Join(directory, name); exists(config) {
				found = append(found, config)
			}
		}
		if filepath.Dir(directory) == directory {
			return found
		}
	}
}

// configUse says how a file's Prettier config may be used. Prettier executes a JavaScript config, both when it formats
// and when it only inspects a file, so one above the project boundary would run code from outside the project; its
// lines are then left unformatted, since Prettier's defaults would give them a style that config may not use. A config
// this Prettier cannot locate is left out, formatting with the defaults.
type configUse int

const (
	skipFile configUse = iota
	useDefaults
	useProject
)

func (prettier *prettierCopy) configUse(file, boundary string) (configUse, error) {
	if !prettier.locatesConfig {
		return useDefaults, nil
	}
	configs := prettierConfigFiles(filepath.Dir(file))
	outside := ""
	for _, config := range configs {
		inside, err := withinProject(boundary, config)
		if err != nil {
			return skipFile, err
		}
		if !inside {
			outside = config
			break
		}
	}
	switch {
	case outside != "" && (configs[0] == outside || prettier.loadsConfigs):
		return skipFile, nil
	case prettier.loadsConfigs:
		return useProject, nil
	}
	// Prettier 3 only checks that its config files exist, and may know names this list does not.
	located, err := ask[*string](prettier.helper, helperRequest{Operation: "configFile", Entry: prettier.entry, File: file})
	if err != nil {
		return skipFile, err
	}
	if located != nil {
		if inside, err := withinProject(boundary, *located); err != nil || !inside {
			return skipFile, err
		}
	}
	return useProject, nil
}

// editorConfigWithinProject: EditorConfig can merge several ancestors, and Prettier offers no folder to stop at, so
// this part of the lookup is off if an outside file could be included.
func editorConfigWithinProject(file, boundary string) (bool, error) {
	for folder := filepath.Dir(file); ; folder = filepath.Dir(folder) {
		if candidate := filepath.Join(folder, ".editorconfig"); exists(candidate) {
			if inside, err := withinProject(boundary, candidate); err != nil || !inside {
				return false, err
			}
		}
		if folder == filepath.Dir(folder) {
			return true, nil
		}
	}
}

// accepts: Prettier 2 takes only one ignore file, so the package's exclusions and those of the enclosing workspace are
// asked about in turn, each relative to its own folder.
func (prettier *prettierCopy) accepts(file, root, boundary string, resolveConfig bool) (bool, error) {
	for directory := root; ; directory = filepath.Dir(directory) {
		ignorePath := filepath.Join(directory, ".prettierignore")
		found := exists(ignorePath)
		if found {
			if inside, err := withinProject(boundary, ignorePath); err != nil || !inside {
				return false, err
			}
		}
		if found || directory == boundary {
			accepted, err := ask[bool](prettier.helper, helperRequest{Operation: "accepts", Entry: prettier.entry, File: file, IgnorePath: ignorePath, ResolveConfig: resolveConfig})
			if err != nil || !accepted {
				return false, err
			}
		}
		if directory == boundary {
			return true, nil
		}
	}
}

// keptFormatting: Prettier widens a range to whole statements or members, such as a method whose parameters changed.
// Only the line hunks that touch the changed rows [start, end) are kept, so the rest stays byte-identical. The result
// is text itself when that cannot be done safely.
func keptFormatting(file, text, formatted string, start, end int) (string, error) {
	if formatted == text {
		return text, nil
	}
	rows := edit.SplitRows(text)
	hunks, compared := edit.LineHunks(rows, edit.SplitRows(formatted))
	if !compared {
		return text, nil
	}
	for _, hunk := range slices.Backward(hunks) {
		touches := hunk.Start < end && start < hunk.End
		if hunk.Start == hunk.End {
			touches = start <= hunk.Start && hunk.Start <= end
		}
		if touches {
			rows = slices.Replace(rows, hunk.Start, hunk.End, hunk.Rows...)
		}
	}
	kept := strings.Join(rows, "\n")
	if kept == text {
		return kept, nil
	}
	// Hunks taken apart could split one change Prettier made across them, such as a moved parenthesis.
	after, err := syntaxops.Diagnose(file, kept)
	if err != nil {
		return "", err
	}
	before, err := syntaxops.Diagnose(file, text)
	if err != nil || len(after.Syntax) > len(before.Syntax) {
		return text, err
	}
	return kept, nil
}

// formatFile is a file whose rows in ranges are formatted.
type formatFile struct {
	file, text string
	ranges     []edit.OwnedRange
}

// formatResult is what a formatter made of a file: the text after each range from the bottom, or after the whole file
// with the change in height of each range from the top. No steps means no formatter took the file.
type formatResult struct {
	steps  []string
	deltas []int
}

// format formats each range of the file from the bottom. A file that must not or cannot be formatted has no steps.
func (prettier *prettierCopy) format(input formatFile, root string) (steps []string, err error) {
	boundary := projectBoundary(root)
	use, err := prettier.configUse(input.file, boundary)
	if err != nil || use == skipFile {
		return nil, err
	}
	accepted, err := prettier.accepts(input.file, root, boundary, use == useProject)
	if err != nil || !accepted {
		return nil, err
	}
	if use == useProject {
		editorConfig, err := editorConfigWithinProject(input.file, boundary)
		if err != nil {
			return nil, err
		}
		if _, err := ask[any](prettier.helper, helperRequest{Operation: "config", Entry: prettier.entry, File: input.file, EditorConfig: editorConfig}); err != nil {
			return nil, err
		}
	}
	current := input.text
	for _, written := range edit.BottomFirst(input.ranges) {
		formatted, err := ask[struct {
			Text       string `json:"text"`
			RangeStart int    `json:"rangeStart"`
			RangeEnd   int    `json:"rangeEnd"`
		}](prettier.helper, helperRequest{Operation: "format", Entry: prettier.entry, File: input.file, Text: current, StartRow: written.Start, EndRow: written.End})
		if err != nil {
			return steps, err
		}
		text := formatted.Text
		if text != current {
			// Prettier can also reformat a whole block around the range. Only the siblings that overlap it are kept.
			siblings, found, err := syntaxops.FormattedSiblings(input.file, current, text, formatted.RangeStart, formatted.RangeEnd)
			if err != nil {
				return steps, err
			}
			if found {
				text = siblings
			}
		}
		if current, err = keptFormatting(input.file, current, text, written.Start, written.End); err != nil {
			return steps, err
		}
		steps = append(steps, current)
	}
	return steps, nil
}

// formatWithPrettier formats the files with the Prettier nearest to each. loaded is false when the project has none.
func formatWithPrettier(files []formatFile, root, node string) (results map[string]formatResult, loaded bool, err error) {
	helper := &nodeHelper{node: node, script: prettierHelper, name: "Prettier", timeout: formatTimeout}
	defer helper.close()
	project, results := projectBoundary(root), map[string]formatResult{}
	copies := map[string]*prettierCopy{}
	for _, input := range files {
		folder := filepath.Dir(input.file)
		prettier, known := copies[folder]
		if !known {
			if prettier, err = loadPrettier(helper, folder, project); errors.Is(err, errHelperStopped) {
				return nil, true, helper.failure
			}
			copies[folder] = prettier
		}
		if prettier == nil {
			continue
		}
		loaded = true
		// Text Prettier cannot handle keeps the ranges formatted so far and is otherwise left as written.
		steps, err := prettier.format(input, root)
		if errors.Is(err, errHelperStopped) {
			return nil, true, helper.failure
		}
		results[input.file] = formatResult{steps: steps}
	}
	return results, loaded, nil
}

// introducedSyntax is the first syntax error after has that before does not, or "".
func introducedSyntax(file, before, after string) (string, error) {
	old, err := syntaxops.Diagnose(file, before)
	if err != nil {
		return "", err
	}
	current, err := syntaxops.Diagnose(file, after)
	return firstNewMessage(old.Syntax, current.Syntax), err
}

func resolved(directory string) string { return fixwrite.Resolve(directory, ".") }
