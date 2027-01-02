package editorserver

// Which files of a workspace folder feed the checkers, and so which changes trigger a rescan.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

type changeKind int

const (
	changeIgnored changeKind = iota
	changeSource
	changeConfig
	changeDismissals
	changeDirectory
)

var (
	scriptSuffixes         = strings.Fields("js jsx ts tsx mjs mts cjs cts c h cc cpp cxx hpp hh hxx")
	sharedExtensions       = strings.Fields(".py .go .java .cs .rs")
	performanceExtensions  = append(slices.Clone(sharedExtensions), ".php", ".rb")
	reliabilityExtensions  = append(slices.Clone(sharedExtensions), ".kt", ".kts")
	markupSuffixes         = strings.Fields("html htm vue svelte astro")
	sourceSuffixes         = orderedUnion(scriptSuffixes, trimDots(performanceExtensions), trimDots(reliabilityExtensions))
	ignoredFolders         = strings.Fields(".git node_modules dist build coverage .next .nuxt .venv venv __pycache__ target vendor")
	buildOutputNames       = strings.Fields("build coverage dist target vendor")
	loadwiseConfigNames    = []string{lwconfig.ConfigFileName, lwconfig.JSONCConfigFileName}
	implementationSource   = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	declarationSource      = regexp.MustCompile(`(?i)\.d\.[cm]?[jt]sx?$`)
	yamlFile               = regexp.MustCompile(`(?i)\.ya?ml$`)
	dockerfileName         = regexp.MustCompile(`(?i)^(?:.+\.)?Dockerfile(?:\..+)?$`)
	nonDockerfileExtension = regexp.MustCompile(`(?i)\.(?:md|mdx|txt|rst|adoc|html?|css|json|ya?ml|toml|ini|xml|dockerignore|(?:test|spec)\.(?:[cm]?[jt]sx?|py|rb|go|rs|java|kt|php|sh|ps1))$`)
	envFileName            = regexp.MustCompile(`(?i)^\.env(?:\..+)?$`)
	composeName            = regexp.MustCompile(`(?i)^(?:docker-)?compose(?:[.-].+)?\.ya?ml$|\.compose\.ya?ml$`)
	workflowPath           = regexp.MustCompile(`(?i)(?:^|/)\.github/workflows/[^/]+\.ya?ml$`)
	actionMetadataName     = regexp.MustCompile(`(?i)(?:^|/)action\.ya?ml$`)
	webServerName          = regexp.MustCompile(`(?i)(?:^|/)(?:(?:nginx|httpd|apache2?)(?:\.[\w-]+)*\.conf(?:\.template)?|\.htaccess)$`)
	webServerFolderFile    = regexp.MustCompile(`(?i)(?:^|/)(?:nginx|conf\.d|sites-(?:available|enabled)|apache2?|httpd)/(?:[^/]+/)*[^/]+\.conf(?:\.template)?$`)
	jenkinsfileName        = regexp.MustCompile(`(?i)^(?:Jenkinsfile(?:\..+)?|.+\.jenkinsfile)$`)
	hostingNames           = []string{"vercel.json", "netlify.toml", "_headers", "_redirects"}
	// Inputs besides source files that change findings. A change also restarts the scan session.
	configPatterns = []*regexp.Regexp{
		regexp.MustCompile(`^schema\.prisma$`), regexp.MustCompile(`^package\.json$`), regexp.MustCompile(`^tsconfig.*\.json$`),
		regexp.MustCompile(`^jsconfig.*\.json$`), regexp.MustCompile(`(?i)\.loadwise-rules\.json$`),
		regexp.MustCompile(`^\.(?:gitignore|ignore)$`), regexp.MustCompile(`\.sql$`),
	}
)

func trimDots(extensions []string) []string {
	trimmed := make([]string, len(extensions))
	for index, extension := range extensions {
		trimmed[index] = strings.TrimPrefix(extension, ".")
	}
	return trimmed
}

func orderedUnion(lists ...[]string) []string {
	var union []string
	for _, list := range lists {
		for _, value := range list {
			union = appendNew(union, value)
		}
	}
	return union
}

// caseInsensitiveGlob: a case-sensitive client must watch the same spellings as the workspace probe.
func caseInsensitiveGlob(glob string) string {
	var output strings.Builder
	for _, character := range glob {
		if character < 128 && unicode.IsLetter(character) {
			output.WriteString("[" + string(unicode.ToLower(character)) + string(unicode.ToUpper(character)) + "]")
			continue
		}
		output.WriteRune(character)
	}
	return output.String()
}

func watchedGlobs() []string {
	var globs []string
	for _, glob := range []string{
		"**/*.{" + strings.Join(append(slices.Clone(sourceSuffixes), markupSuffixes...), ",") + "}",
		"**/*.{html,htm}.{jinja,jinja2,j2}",
		"**/*.loadwise-rules.json",
		"**/.env*",
		"**/*Dockerfile*",
		// A Kubernetes workload is recognized by content, regardless of its YAML filename.
		"**/*.{yml,yaml}",
		"**/*.tf",
		"**/{Jenkinsfile,Jenkinsfile.*,*.jenkinsfile,.htaccess}",
		"**/{nginx,httpd,apache,apache2}.{conf,conf.template,*.conf,*.conf.template}",
		"**/{nginx,httpd,apache,apache2,conf.d,sites-available,sites-enabled}/**/*.{conf,conf.template}",
	} {
		globs = append(globs, caseInsensitiveGlob(glob))
	}
	return append(globs, "**/schema.prisma", "**/*.sql", "**/migrations/**", "**/package.json", "**/tsconfig*.json",
		"**/jsconfig*.json", "**/{"+strings.Join(loadwiseConfigNames, ",")+"}", "**/{.gitignore,.ignore}",
		"**/{vercel.json,netlify.toml,_headers,_redirects}", "**/"+toPosix(dismissalsPath))
}

var braceGroup = regexp.MustCompile(`\{([^{}]+)\}`)

// eglotPatterns: Eglot rejects the whole registration if a brace alternative holds a character class or wildcard.
func eglotPatterns(glob string) []string {
	for _, match := range braceGroup.FindAllStringSubmatch(glob, -1) {
		group, options := match[0], match[1]
		if !strings.ContainsAny(options, "[*") {
			continue
		}
		var expanded []string
		for _, option := range strings.Split(options, ",") {
			expanded = append(expanded, eglotPatterns(strings.Replace(glob, group, option, 1))...)
		}
		return expanded
	}
	return []string{glob}
}

func watchPatternsFor(clientName string) []string {
	if clientName != "Eglot" {
		return watchedGlobs()
	}
	// Eglot 30.2 requires a single star to consume at least one character.
	var patterns []string
	for _, glob := range watchedGlobs() {
		patterns = append(patterns, eglotPatterns(glob)...)
	}
	patterns = append(patterns, "**/{tsconfig.json,jsconfig.json}")
	for _, glob := range []string{"**/.env", "**/.loadwise-rules.json", "**/Dockerfile", "**/Dockerfile*", "**/*Dockerfile"} {
		patterns = append(patterns, caseInsensitiveGlob(glob))
	}
	return patterns
}

// foldsCase: an entry with letters in its name shows whether lookups in the directory fold case.
func foldsCase(directory string) bool {
	entries, err := observed.ReadDir(directory)
	if err != nil {
		return false
	}
	listed := map[string]bool{}
	for _, entry := range entries {
		listed[entry.Name()] = true
	}
	for _, entry := range entries {
		base := entry.Name()
		swapped := strings.ToLower(base)
		if base == swapped {
			swapped = strings.ToUpper(base)
		}
		// Both spellings listed means two separate entries (an alias symlink), not one folded name.
		if swapped != base && !listed[swapped] {
			return samePathSpelling(filepath.Join(directory, base), filepath.Join(directory, swapped))
		}
	}
	return false
}

func matchesPathName(parent, name string, matches func(string) bool) bool {
	if matches(name) {
		return true
	}
	lower := strings.ToLower(name)
	return name != lower && matches(lower) && samePathSpelling(filepath.Join(parent, name), filepath.Join(parent, lower))
}

// isIgnoredFolder: src/build or src/vendor holds the project's own source, as the engine reads them.
func isIgnoredFolder(root, parent, name string) bool {
	return matchesPathName(parent, name, func(candidate string) bool {
		if !slices.Contains(ignoredFolders, candidate) {
			return false
		}
		if !slices.Contains(buildOutputNames, candidate) {
			return true
		}
		return system.IsBuildOutputFolder(observed.FS(), toPosix(root), relativePosix(root, filepath.Join(parent, candidate)))
	})
}

func configName(name string) bool {
	return slices.Contains(loadwiseConfigNames, name) ||
		slices.ContainsFunc(configPatterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) })
}

func isNamedConfigFile(absolute string) bool {
	base := filepath.Base(absolute)
	normalized := strings.ReplaceAll(absolute, "\\", "/")
	cwd, err := os.Getwd()
	// Relative, so folders above the project (a clone inside ~/nginx/) do not count.
	reported := normalized
	if err == nil {
		reported = relativePosix(cwd, absolute)
	}
	return envFileName.MatchString(base) ||
		dockerfileName.MatchString(base) && !nonDockerfileExtension.MatchString(base) ||
		composeName.MatchString(base) || workflowPath.MatchString(normalized) || actionMetadataName.MatchString(normalized) ||
		filesci.IsCiPlatformFile(normalized) || strings.HasSuffix(strings.ToLower(base), ".tf") || jenkinsfileName.MatchString(base) ||
		webServerName.MatchString(reported) || webServerFolderFile.MatchString(reported) || slices.Contains(hostingNames, base)
}

func exists(filename string) bool {
	_, err := observed.Stat(filename)
	return err == nil
}

// classifyChange: project is the folder's loadwise.project setting, which can name a config of any file name.
func classifyChange(root, filename, project string, deleted bool) changeKind {
	relative, err := filepath.Rel(root, filename)
	if err != nil {
		relative = filename
	}
	// A workspace root named like a source file still needs directory event handling.
	if relative == "." {
		return changeIgnored
	}
	lower := strings.ToLower(relative)
	spellsDismissals := lower == dismissalsPath || strings.HasSuffix(lower, string(filepath.Separator)+dismissalsPath)
	store := ""
	if spellsDismissals {
		store = filepath.Join(filepath.Dir(filepath.Dir(filename)), dismissalsPath)
		if samePathSpelling(store, filename) {
			return changeDismissals
		}
	}
	if trimmed := jskit.Trim(project); trimmed != "" {
		configured, _ := insideRoot(root, trimmed, true)
		if samePathSpelling(configured, filename) {
			return changeConfig
		}
		if deleted && strings.EqualFold(configured, filename) && !exists(configured) {
			return changeConfig
		}
	}
	// After deletion neither spelling exists to compare. Reloading the absent store clears stale decisions.
	if spellsDismissals && !exists(filename) && !exists(store) {
		return changeDismissals
	}
	segments := strings.Split(relative, string(filepath.Separator))
	parent, migration := root, false
	for _, segment := range segments[:len(segments)-1] {
		if isIgnoredFolder(root, parent, segment) {
			return changeIgnored
		}
		migration = migration || matchesPathName(parent, segment, func(name string) bool { return name == "migrations" })
		parent = filepath.Join(parent, segment)
	}
	name := filepath.Base(filename)
	if matchesPathName(parent, name, configName) || migration {
		return changeConfig
	}
	// A removed file can no longer establish its identity. On a case-folding filesystem a missing lower-case config is
	// the same path.
	folded := strings.ToLower(name)
	if deleted && configName(folded) && foldsCase(parent) && !exists(filepath.Join(parent, folded)) {
		return changeConfig
	}
	if slices.Contains(sourceSuffixes, extensionOf(filename)) || workspace.IsMarkupFile(name) || yamlFile.MatchString(name) ||
		isNamedConfigFile(filename) {
		return changeSource
	}
	return changeIgnored
}

// Only unclassified creates need this check. Skip ignored trees before asking the filesystem.
func createdInputDirectory(root, filename string) bool {
	relative, err := filepath.Rel(root, filename)
	if err != nil || !filepath.IsLocal(relative) {
		return false
	}
	parent := root
	for _, segment := range strings.Split(relative, string(filepath.Separator)) {
		if isIgnoredFolder(root, parent, segment) {
			return false
		}
		parent = filepath.Join(parent, segment)
	}
	info, err := observed.Lstat(filename)
	// Even an empty restored root replaces a missing workspace and must refresh the session.
	return err == nil && info.IsDir() && (relative == "." || !emptyCreatedDirectory(filename))
}

// folderInputs says which source groups have inputs under a workspace root.
type folderInputs struct {
	directoryKeys                                                    map[string]bool
	hasFiles, hasSource, hasScript                                   bool
	hasPerformancePolyglot, hasSecurityPolyglot                      bool
	hasReliabilityPolyglot, hasPerformanceMarkup, includeKotlinInput bool
}

// Only a confirmed empty directory can safely keep the cached probe. Read at most one name.
func emptyCreatedDirectory(filename string) bool {
	directory, err := observed.OpenNoFollow(filename)
	if err != nil {
		return false
	}
	defer directory.Close()
	names, err := directory.Readdirnames(1)
	return len(names) == 0 && err == io.EOF
}

// probeCreatedPath distinguishes files from directories named like source files.
func probeCreatedPath(root, filename string) ([]string, changeKind) {
	if !inside(root, filename) {
		return nil, changeIgnored
	}
	relative, err := filepath.Rel(root, filename)
	if err != nil {
		return nil, changeIgnored
	}
	segments := strings.Split(relative, string(filepath.Separator))
	directory := root
	var directories []string
	for _, name := range segments[:len(segments)-1] {
		if isIgnoredFolder(root, directory, name) {
			return nil, changeIgnored
		}
		directory = filepath.Join(directory, name)
		if info, err := observed.Lstat(directory); err != nil || !info.IsDir() {
			return nil, changeIgnored
		}
		directories = append(directories, directory)
	}
	info, err := observed.Lstat(filename)
	if err != nil {
		return nil, changeIgnored
	}
	if info.Mode().IsRegular() {
		return directories, changeSource
	}
	if info.IsDir() && !isIgnoredFolder(root, directory, filepath.Base(filename)) && !emptyCreatedDirectory(filename) {
		return nil, changeDirectory
	}
	return nil, changeIgnored
}

func (inputs *folderInputs) record(directory, name string, includeKotlin bool) {
	suffix := extensionOf(name)
	extension := "." + suffix
	inputs.hasFiles = true
	inputs.hasSource = inputs.hasSource || slices.Contains(sourceSuffixes, suffix)
	inputs.hasScript = inputs.hasScript || implementationSource.MatchString(name) && !declarationSource.MatchString(name)
	inputs.hasSecurityPolyglot = inputs.hasSecurityPolyglot || slices.Contains(sharedExtensions, extension)
	inputs.hasPerformancePolyglot = inputs.hasPerformancePolyglot || slices.Contains(performanceExtensions, extension)
	inputs.hasReliabilityPolyglot = inputs.hasReliabilityPolyglot || inputs.hasSecurityPolyglot ||
		includeKotlin && slices.Contains(reliabilityExtensions, extension)
	if !inputs.hasPerformanceMarkup && workspace.IsMarkupFile(name) {
		inputs.hasPerformanceMarkup = workspace.IsPerfMarkupFile(filepath.Join(directory, name))
	}
}

// probeWorkspaceFiles walks breadth first, so it can stop when each source group has a match.
func probeWorkspaceFiles(ctx context.Context, root string, includeKotlin bool) (*folderInputs, error) {
	inputs := &folderInputs{directoryKeys: map[string]bool{}}
	pending := []string{root}
	for index := 0; index < len(pending); index++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		inputs.directoryKeys[fileKey(pending[index])] = true
		entries, err := observed.ReadDir(pending[index])
		if err != nil {
			if pending[index] == root {
				return nil, err
			}
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && !isIgnoredFolder(root, pending[index], entry.Name()) {
				pending = append(pending, filepath.Join(pending[index], entry.Name()))
			}
			if !entry.Type().IsRegular() {
				continue
			}
			inputs.record(pending[index], entry.Name(), includeKotlin)
			// Every security language supports all three scans, and performance markup is a subset of accessibility's.
			if inputs.hasSecurityPolyglot && inputs.hasPerformanceMarkup && inputs.hasScript {
				return inputs, nil
			}
		}
	}
	return inputs, ctx.Err()
}
