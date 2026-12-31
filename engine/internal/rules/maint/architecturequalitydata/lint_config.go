package architecturequalitydata

import (
	"path"
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// lintSettings answers whether the project's own ESLint config switches a rule off for one file. It says so only when
// the config proves it: whatever could turn the rule back on, such as an unknown preset, leaves the finding visible.
type lintSettings struct {
	fileSystem vfs.FS
	source     *ast.SourceFile
	// file is the path as findings name it, relative to the scan root.
	file    string
	reasons map[string]string
}

func lintSettingsOf(fileSystem vfs.FS, source *ast.SourceFile, file string) *lintSettings {
	return &lintSettings{fileSystem: fileSystem, source: source, file: file, reasons: map[string]string{}}
}

// switchedOffReason is "" unless the rule is off for this file.
func (settings *lintSettings) switchedOffReason(ruleName string) string {
	reason, known := settings.reasons[ruleName]
	if !known {
		if settings.isOff(ruleName) {
			reason = "The project's ESLint config turns `" + ruleName + "` off for this file, so the project accepts this style here."
		}
		settings.reasons[ruleName] = reason
	}
	return reason
}

func (settings *lintSettings) isOff(ruleName string) bool {
	fileName := system.NormalizeSlashes(settings.source.FileName())
	root, inside := strings.CutSuffix(fileName, "/"+system.NormalizeSlashes(settings.file))
	if settings.fileSystem == nil || !inside || configuresInComment(settings.source.Text(), ruleName) {
		return false
	}
	legacy, flat := []*lintConfig{}, []*lintConfig{}
	for _, directory := range foldersUpTo(root, fileName) {
		configs := lintConfigsIn(settings.fileSystem, directory)
		if configs.legacy != nil {
			legacy = append(legacy, configs.legacy)
		}
		if configs.flat != nil {
			flat = append(flat, configs.flat)
		}
	}
	if len(flat) > 0 {
		// Which format counts, and whether the nearest flat config or that of the working directory does, depends on
		// the ESLint version, so all of them have to agree.
		return len(legacy) == 0 && !slices.ContainsFunc(flat, func(config *lintConfig) bool {
			return config.flatAnswer(ruleName, fileName) != lintRuleOff
		})
	}
	for _, config := range legacy {
		if answer := config.legacyAnswer(ruleName, fileName); answer != lintRuleUnstated {
			return answer == lintRuleOff
		}
		if isRoot, stated := config.block().get("root"); stated && isRoot != false {
			return false
		}
	}
	return false
}

// foldersUpTo lists the folder of the file and those above it, up to and including the scan root.
func foldersUpTo(root, fileName string) []string {
	folders := []string{}
	for folder := path.Dir(fileName); ; folder = path.Dir(folder) {
		folders = append(folders, folder)
		// The root is "" when the scan runs in the top folder of the disk, which is its own parent.
		if len(folder) <= len(root) || folder == path.Dir(folder) {
			return folders
		}
	}
}

// inlineLintConfig is `/* eslint no-var: "error" */`, which wins over every config file.
var inlineLintConfig = regexp.MustCompile(`/\*\s*eslint\s[^*]*`)

func configuresInComment(text, ruleName string) bool {
	return slices.ContainsFunc(inlineLintConfig.FindAllString(text, -1), func(comment string) bool {
		return strings.Contains(comment, ruleName)
	})
}

type lintConfig struct {
	directory string
	content   any
}

type directoryLintConfigs struct {
	legacy *lintConfig
	flat   *lintConfig
}

var (
	// ESLint uses only the first of these it finds in a folder.
	legacyConfigNames = []string{".eslintrc.js", ".eslintrc.cjs", ".eslintrc.yaml", ".eslintrc.yml", ".eslintrc.json", ".eslintrc", "package.json"}
	flatConfigNames   = []string{"eslint.config.js", "eslint.config.mjs", "eslint.config.cjs", "eslint.config.ts", "eslint.config.mts", "eslint.config.cts"}
	lintConfigsKey    = rule.NewKey[*sync.Map]("maint.lint-configs") // directory -> func() directoryLintConfigs
)

// lintConfigsIn reads the configs of a folder once per scan, where programs may share what they read.
func lintConfigsIn(fileSystem vfs.FS, directory string) directoryLintConfigs {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return readLintConfigs(fileSystem, directory)
	}
	configs := lintConfigsKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	read, _ := configs.LoadOrStore(directory, sync.OnceValue(func() directoryLintConfigs { return readLintConfigs(fileSystem, directory) }))
	return read.(func() directoryLintConfigs)()
}

func readLintConfigs(fileSystem vfs.FS, directory string) directoryLintConfigs {
	return directoryLintConfigs{
		legacy: firstLintConfig(fileSystem, directory, legacyConfigNames),
		flat:   firstLintConfig(fileSystem, directory, flatConfigNames),
	}
}

func firstLintConfig(fileSystem vfs.FS, directory string, names []string) *lintConfig {
	for _, name := range names {
		filename := strings.TrimSuffix(directory, "/") + "/" + name
		if !fileSystem.FileExists(filename) {
			continue
		}
		var content any = unreadableValue{}
		if text, readable := fileSystem.ReadFile(filename); readable {
			content = parseLintConfig(filename, text)
		}
		if content != nil {
			return &lintConfig{directory: directory, content: content}
		}
	}
	return nil
}

// parseLintConfig returns nil for a package.json without ESLint settings. The rare YAML configs are not read.
func parseLintConfig(filename, text string) any {
	switch name := path.Base(filename); {
	case name == "package.json":
		return manifestLintConfig(filename, text)
	case name == ".eslintrc", strings.HasSuffix(name, ".json"):
		return parseLintScript(filename, text, core.ScriptKindJSON)
	case strings.HasSuffix(name, ".yaml"), strings.HasSuffix(name, ".yml"):
		return unreadableValue{}
	default:
		return parseLintScript(filename, text, core.GetScriptKindFromFileName(filename))
	}
}

func manifestLintConfig(filename, text string) any {
	const field = "eslintConfig"
	if !strings.Contains(text, field) {
		return nil
	}
	manifest, ok := parseLintScript(filename, text, core.ScriptKindJSON).(lintObject)
	if !ok {
		return unreadableValue{}
	}
	config, _ := manifest.get(field)
	return config
}

type lintAnswer int

const (
	// lintRuleUnstated leaves the decision to the next block or config.
	lintRuleUnstated lintAnswer = iota
	lintRuleOff
	// lintRuleKept is a rule that is on, or that the config does not let us decide.
	lintRuleKept
)

func (config *lintConfig) block() lintObject {
	if block, ok := config.content.(lintObject); ok {
		return block
	}
	return lintObject{{opaque: true}}
}

// legacyAnswer reads an `.eslintrc`: its overrides win over its own rules, and the last matching override wins.
func (config *lintConfig) legacyAnswer(ruleName, fileName string) lintAnswer {
	block := config.block()
	if overrides, stated := block.get("overrides"); stated {
		blocks, ok := overrides.([]any)
		if !ok {
			return lintRuleKept
		}
		if answer := lastAnswer(blocks, ruleName, config.scopeOf(fileName, legacyLintScope)); answer != lintRuleUnstated {
			return answer
		}
	}
	return ruleAnswer(block, ruleName)
}

// flatAnswer reads an `eslint.config` file: a list of blocks where the last one that matches the file wins.
func (config *lintConfig) flatAnswer(ruleName, fileName string) lintAnswer {
	blocks, ok := config.content.([]any)
	if !ok {
		blocks = []any{config.content}
	}
	return lastAnswer(blocks, ruleName, config.scopeOf(fileName, flatLintScope))
}

func lastAnswer(blocks []any, ruleName string, scope lintScope) lintAnswer {
	for _, entry := range slices.Backward(blocks) {
		var answer lintAnswer
		switch block := entry.(type) {
		case lintObject:
			answer = scopedAnswer(block, ruleName, scope)
		case []any:
			answer = lastAnswer(block, ruleName, scope)
		default:
			answer = lintRuleKept
		}
		if answer != lintRuleUnstated {
			return answer
		}
	}
	return lintRuleUnstated
}

func scopedAnswer(block lintObject, ruleName string, scope lintScope) lintAnswer {
	applies := scope.covers(block)
	if applies == lintMatchNo {
		return lintRuleUnstated
	}
	// Both keys move the block's patterns or rules to a place not followed here.
	for _, key := range []string{"overrides", "basePath"} {
		if _, stated := block.get(key); stated {
			return lintRuleKept
		}
	}
	answer := ruleAnswer(block, ruleName)
	if answer == lintRuleOff && applies == lintMatchUnknown {
		return lintRuleKept
	}
	return answer
}

// ruleAnswer: a block's own rules win over what it extends, and a preset is not read.
func ruleAnswer(block lintObject, ruleName string) lintAnswer {
	if rules, stated := block.get("rules"); stated {
		table, ok := rules.(lintObject)
		if !ok {
			return lintRuleKept
		}
		if setting, stated := table.get(ruleName); stated {
			return severityAnswer(setting)
		}
	}
	if _, stated := block.get("extends"); stated {
		return lintRuleKept
	}
	return lintRuleUnstated
}

func severityAnswer(setting any) lintAnswer {
	if withOptions, ok := setting.([]any); ok && len(withOptions) > 0 {
		setting = withOptions[0]
	}
	if setting == "off" || setting == float64(0) {
		return lintRuleOff
	}
	return lintRuleKept
}

type lintMatch int

const (
	lintMatchNo lintMatch = iota
	lintMatchYes
	lintMatchUnknown
)

type lintScopeKind struct {
	excludedKey string
	// matchesBaseName: a pattern without a slash matches the file name in any folder.
	matchesBaseName bool
	needsFiles      bool
}

var (
	legacyLintScope = lintScopeKind{excludedKey: "excludedFiles", matchesBaseName: true, needsFiles: true}
	flatLintScope   = lintScopeKind{excludedKey: "ignores"}
)

type lintScope struct {
	lintScopeKind
	// file is relative to the folder of the config.
	file string
}

func (config *lintConfig) scopeOf(fileName string, kind lintScopeKind) lintScope {
	return lintScope{lintScopeKind: kind, file: strings.TrimPrefix(fileName[len(config.directory):], "/")}
}

func (scope lintScope) covers(block lintObject) lintMatch {
	included := lintMatchYes
	if files, stated := block.get("files"); stated {
		included = scope.matchAny(files)
	} else if scope.needsFiles {
		included = lintMatchUnknown
	}
	excluded := lintMatchNo
	if patterns, stated := block.get(scope.excludedKey); stated {
		excluded = scope.matchAny(patterns)
	}
	switch {
	case included == lintMatchNo || excluded == lintMatchYes:
		return lintMatchNo
	case included == lintMatchUnknown || excluded == lintMatchUnknown:
		return lintMatchUnknown
	}
	return lintMatchYes
}

func (scope lintScope) matchAny(patterns any) lintMatch {
	list, ok := patterns.([]any)
	if !ok {
		list = []any{patterns}
	}
	result := lintMatchNo
	for _, entry := range list {
		pattern, isText := entry.(string)
		// A negated pattern can take back what another one matched, so the whole list stays undecided.
		if !isText || strings.HasPrefix(pattern, "!") {
			return lintMatchUnknown
		}
		switch scope.match(pattern) {
		case lintMatchYes:
			result = lintMatchYes
		case lintMatchUnknown:
			if result == lintMatchNo {
				result = lintMatchUnknown
			}
		}
	}
	return result
}

func (scope lintScope) match(pattern string) lintMatch {
	file := scope.file
	if scope.matchesBaseName {
		relative, fromFolder := strings.CutPrefix(pattern, "./")
		pattern = relative
		if !fromFolder && !strings.Contains(pattern, "/") {
			file = path.Base(file)
		}
	}
	if !isPlainLintGlob(pattern) {
		return lintMatchUnknown
	}
	if system.GlobExpression(pattern).Test(file) {
		return lintMatchYes
	}
	return lintMatchNo
}

// isPlainLintGlob accepts the patterns that mean the same to ESLint's matcher and to system.GlobExpression.
func isPlainLintGlob(pattern string) bool {
	if pattern == "" || strings.ContainsAny(pattern, `\!()[]#`) || strings.Contains(pattern, "..") || !hasPlainBraces(pattern) {
		return false
	}
	for segment := range strings.SplitSeq(pattern, "/") {
		if segment == "" || segment == "." || (strings.Contains(segment, "**") && segment != "**") {
			return false
		}
	}
	return true
}

// hasPlainBraces accepts `{ts,tsx}`: one level, at least two alternatives, within one path segment.
func hasPlainBraces(pattern string) bool {
	for {
		before, rest, opened := strings.Cut(pattern, "{")
		if strings.Contains(before, "}") {
			return false
		}
		if !opened {
			return true
		}
		group, after, closed := strings.Cut(rest, "}")
		if !closed || !strings.Contains(group, ",") || strings.ContainsAny(group, "{/") {
			return false
		}
		pattern = after
	}
}
