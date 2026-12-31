// Package maintinputs resolves the files and path aliases the maintainability checks read, including ancestor aliases.
package maintinputs

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnosticwriter"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/wrapvfs"
)

var moduleExtension = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)

var declarationName = regexp.MustCompile(`(?i)\.d(\.[cm]?)ts$`)

type resolutionHost struct {
	fs     vfs.FS
	folder string
}

func (host resolutionHost) FS() vfs.FS                  { return host.fs }
func (host resolutionHost) GetCurrentDirectory() string { return host.folder }

type resolutionSettings struct {
	options  *core.CompilerOptions
	resolver *module.Resolver
	formats  map[string]ast.SourceFileMetaData
}

type projectResolver struct {
	resolutionHost
	realFolder string
	program    *rule.Program
	indexed    map[tspath.Path]string
	containers map[tspath.Path]bool
	folders    map[string]*resolutionSettings
	referenced map[tspath.Path]*resolutionSettings
	references []*resolutionSettings
	aliases    map[string]*frameworkAliases
	aliased    map[aliasedKey]*resolutionSettings
	// onBrokenConfig hears of every config with a syntax error, or that cannot be read; nil ignores them.
	onBrokenConfig func(tsconfig.BrokenConfig)
}

func (project *projectResolver) key(name string) tspath.Path {
	return tspath.ToPath(name, project.folder, project.fs.UseCaseSensitiveFileNames())
}

func (project *projectResolver) relative(root, name string) (string, bool) {
	relative := tspath.GetRelativePathFromDirectory(root, name, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: project.fs.UseCaseSensitiveFileNames()})
	return relative, relative != "" && relative != ".." && !strings.HasPrefix(relative, "../") && !tspath.IsRootedDiskPath(relative)
}

// CreateResolver indexes only implementation files. Declarations can import those files but are never targets.
func CreateResolver(fileSystem vfs.FS, root string, files, declarations []string, onBrokenConfig func(tsconfig.BrokenConfig)) model.ModuleResolver {
	project := newProjectResolver(fileSystem, root, files, declarations)
	project.onBrokenConfig = onBrokenConfig
	return project.moduleResolver()
}

func (project *projectResolver) moduleResolver() model.ModuleResolver {
	return model.ModuleResolver{Resolve: project.resolve, OptionsFor: func(filename string) *core.CompilerOptions {
		if _, ok := project.indexed[project.key(filename)]; !ok && !project.isComponent(filename) {
			return nil
		}
		return project.fileSettings(tspath.GetNormalizedAbsolutePath(filename, project.folder)).options
	}, AliasOptionsFor: func(filename string) *core.CompilerOptions {
		absolute := tspath.GetNormalizedAbsolutePath(filename, project.folder)
		if _, ok := project.indexed[project.key(absolute)]; !ok && !project.isComponent(absolute) {
			return nil
		}
		settings := project.fileSettings(absolute)
		if aliased, _ := project.aliasedSettings(settings, absolute); aliased != nil {
			return aliased.options
		}
		return settings.options
	}}
}

// CreateFileResolver binds one source at a time, in inventory order. Discovering
// a project reference can change the settings selected for later files.
func CreateFileResolver(fileSystem vfs.FS, root string, files []string, onBrokenConfig func(tsconfig.BrokenConfig)) (model.ModuleResolver, func(string) model.ModuleResolver) {
	project := newProjectResolver(fileSystem, root, files, nil)
	project.onBrokenConfig = onBrokenConfig
	return project.moduleResolver(), func(source string) model.ModuleResolver {
		filename := tspath.GetNormalizedAbsolutePath(source, project.folder)
		var settings resolutionSettings
		var aliased *resolutionSettings
		var aliases *frameworkAliases
		if _, indexed := project.indexed[project.key(filename)]; indexed {
			settings = *project.fileSettings(filename)
			// The TypeScript resolver is concurrent. Our file format cache is local.
			settings.formats = make(map[string]ast.SourceFileMetaData)
			// Found here, on the owner: the maps it fills are not safe for a worker.
			var shared *resolutionSettings
			if shared, aliases = project.aliasedSettings(project.fileSettings(filename), filename); shared != nil {
				local := *shared
				local.formats = make(map[string]ast.SourceFileMetaData)
				aliased = &local
			}
		}
		return model.ModuleResolver{
			OptionsFor: func(string) *core.CompilerOptions { return settings.options },
			AliasOptionsFor: func(string) *core.CompilerOptions {
				if aliased != nil {
					return aliased.options
				}
				return settings.options
			},
			Resolve: func(specifier, containing string, usage *ast.Node, onUnscanned func(model.UnscannedLocation)) (string, bool) {
				if containing != source {
					panic("maintainability resolver used outside its source file")
				}
				if settings.resolver == nil {
					return "", false
				}
				resolved, ok := project.resolveWith(&settings, specifier, filename, usage, onUnscanned)
				if !ok && aliased != nil && namesAlias(aliases, specifier) {
					return project.resolveWith(aliased, specifier, filename, usage, onUnscanned)
				}
				return resolved, ok
			},
		}
	}
}

func newProjectResolver(fileSystem vfs.FS, root string, files, declarations []string) *projectResolver {
	hostFS := fileSystem
	if _, cached := fileSystem.(interface{ LoadwiseScan() *rule.Scan }); !cached {
		hostFS = cachedvfs.From(fileSystem)
	}
	project := &projectResolver{
		resolutionHost: resolutionHost{hostFS, tspath.NormalizePath(root)},
		program:        rule.ProgramOfFS(fileSystem),
		indexed:        make(map[tspath.Path]string),
		containers:     make(map[tspath.Path]bool),
		folders:        make(map[string]*resolutionSettings),
		referenced:     make(map[tspath.Path]*resolutionSettings),
		aliases:        make(map[string]*frameworkAliases),
		aliased:        make(map[aliasedKey]*resolutionSettings),
	}
	project.realFolder = project.fs.Realpath(project.folder)
	for _, file := range files {
		if !moduleExtension.MatchString(file) || strings.HasSuffix(strings.ToLower(strings.TrimSuffix(file, path.Ext(file))), ".d") {
			continue
		}
		absolute := tspath.GetNormalizedAbsolutePath(file, project.folder)
		if relative, inside := project.relative(project.folder, absolute); inside {
			project.indexed[project.key(absolute)] = relative
		}
	}
	for _, file := range declarations {
		project.containers[project.key(file)] = true
	}
	return project
}

func (project *projectResolver) config(folder string) string {
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		candidate := tspath.CombinePaths(folder, name)
		if project.fs.FileExists(candidate) {
			return candidate
		}
	}
	return ""
}

func (project *projectResolver) inheritAliases(options *core.CompilerOptions) {
	for current := project.folder; ; {
		marker := tspath.CombinePaths(current, ".git")
		parent := tspath.GetDirectoryPath(current)
		if current == parent || project.fs.DirectoryExists(marker) || project.fs.FileExists(marker) {
			return
		}
		current = parent
		config := project.config(current)
		if config == "" {
			continue
		}
		parsed := project.parseConfig(config)
		if parsed == nil || parsed.CompilerOptions().Paths == nil {
			continue
		}
		for _, name := range parsed.FileNames() {
			if _, inside := project.relative(project.folder, name); inside {
				ancestor := parsed.CompilerOptions()
				options.Paths, options.PathsBasePath, options.BaseUrl = ancestor.Paths, ancestor.PathsBasePath, ancestor.BaseUrl
				return
			}
		}
	}
}

// parseConfig is nil for a config that cannot be read.
func (project *projectResolver) parseConfig(config string) *tsoptions.ParsedCommandLine {
	parsed, configDiagnostics := tsoptions.GetParsedCommandLineOfConfigFile(config, nil, nil, project, nil)
	if parsed != nil {
		configDiagnostics = append(configDiagnostics, parsed.Errors...)
	}
	project.reportBroken(config, parsed, configDiagnostics)
	return parsed
}

// reportBroken reports the configs parsing config found broken and returns their diagnostics, which stop nothing.
func (project *projectResolver) reportBroken(config string, parsed *tsoptions.ParsedCommandLine, configDiagnostics []*ast.Diagnostic) (ownBroken bool, lost map[*ast.Diagnostic]bool) {
	report := func(file, message string) {
		if project.onBrokenConfig != nil {
			project.onBrokenConfig(tsconfig.BrokenConfig{File: filepath.FromSlash(file), Message: message})
		}
	}
	reportSyntax := func(source *ast.SourceFile, diagnostic *ast.Diagnostic) {
		message := tsconfig.SyntaxError(source.FileName(), source.Text())
		report(source.FileName(), cmp.Or(message, diagnosticMessage(diagnostic)))
	}
	lost = map[*ast.Diagnostic]bool{}
	if parsed != nil && parsed.ConfigFile != nil {
		if own := parsed.ConfigFile.SourceFile.Diagnostics(); len(own) > 0 {
			ownBroken = true
			reportSyntax(parsed.ConfigFile.SourceFile, own[0])
		}
	}
	// The compiler does not say which config names a base, so the planner's parser finds those that yield nothing.
	var lostBases []tsconfig.BrokenConfig
	// A scan that cannot list what it lost keeps failing on it.
	if project.onBrokenConfig != nil && slices.ContainsFunc(configDiagnostics, mayLoseBase) {
		lostBases = tsconfig.LostBasesBy(config, project.fs, project.folder)
		for _, base := range lostBases {
			project.onBrokenConfig(base)
		}
	}
	for _, diagnostic := range configDiagnostics {
		switch source := diagnostic.File(); {
		case len(lostBases) > 0 && mayLoseBase(diagnostic):
			if _, tolerated := sharedcore.MissingPackageBase(diagnostic, tspath.GetDirectoryPath(config)); tolerated {
				continue
			}
		// A file that does not exist is a missing base, not a broken one.
		case diagnostic.Code() == diagnostics.Cannot_read_file_0.Code() && project.fs.FileExists(diagnostic.MessageArgs()[0]):
			ownBroken = ownBroken || parsed == nil
			if project.onBrokenConfig != nil {
				project.onBrokenConfig(tsconfig.UnreadableConfig(diagnostic.MessageArgs()[0]))
			}
		case source != nil && slices.Contains(source.Diagnostics(), diagnostic):
			reportSyntax(source, diagnostic)
		default:
			continue
		}
		lost[diagnostic] = true
	}
	return ownBroken, lost
}

// mayLoseBase reports a diagnostic a missing or circular base raises.
func mayLoseBase(diagnostic *ast.Diagnostic) bool {
	switch diagnostic.Code() {
	case diagnostics.File_0_not_found.Code(), diagnostics.Cannot_read_file_0.Code(),
		diagnostics.Circularity_detected_while_resolving_configuration_Colon_0.Code():
		return true
	}
	return false
}

// noteIgnoredOptions says what a standalone maintainability scan ignores; a check's planner has the same notes.
func (project *projectResolver) noteIgnoredOptions(config string, configDiagnostics []*ast.Diagnostic) {
	if project.program == nil || !slices.ContainsFunc(configDiagnostics, tsconfig.Tolerated) {
		return
	}
	for _, diagnostic := range tsconfig.IgnoredBy(config, project.fs, project.folder) {
		project.program.NoteOnce(tsconfig.IgnoredNote(diagnostic))
	}
}

func diagnosticMessage(diagnostic *ast.Diagnostic) string {
	return diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), " ", locale.Default)
}

// ResolverOptions adapts TypeScript 6 baseUrl and paths without changing the
// options exposed to the rules.
func ResolverOptions(options *core.CompilerOptions) *core.CompilerOptions {
	effective := options
	if options.BaseUrl != "" {
		effective = options.Clone()
		effective.PathsBasePath = options.BaseUrl
		effective.Paths = collections.NewOrderedMapWithSizeHint[string, []string](options.Paths.Size() + 1)
		effective.Paths.Set("*", []string{"*"})
		for pattern, targets := range options.Paths.Entries() {
			effective.Paths.Set(pattern, targets)
		}
	}

	// The JS resolver leaves the target alone for an empty match. A separate
	// exact key preserves the behavior of all nonempty captures.
	if options.Paths == nil {
		return effective
	}
	var patterns *module.ParsedPatterns
	for pattern, targets := range options.Paths.Entries() {
		if pattern == "*" || !slices.ContainsFunc(targets, func(target string) bool { return strings.Contains(target, "*") }) {
			continue
		}
		specifier := strings.Replace(pattern, "*", "", 1)
		if specifier != pattern {
			if patterns == nil {
				patterns = module.TryParsePatterns(options.Paths)
			}
			if module.MatchPatternOrExact(patterns, specifier).Text != pattern {
				continue
			}
		}
		if effective == options {
			effective = options.Clone()
			effective.Paths = options.Paths.Clone()
		}
		literal := make([]string, len(targets))
		for index, target := range targets {
			// The native resolver replaces the first star with the empty
			// string even on exact keys. Keep one literal star after that.
			literal[index] = strings.Replace(target, "*", "**", 1)
		}
		effective.Paths.Set(specifier, literal)
	}
	return effective
}

func (project *projectResolver) newSettings(folder string, options *core.CompilerOptions) *resolutionSettings {
	if tspath.GetBaseFileName(options.ConfigFilePath) == "jsconfig.json" && options.AllowSyntheticDefaultImports == core.TSUnknown {
		options.AllowSyntheticDefaultImports = core.TSTrue
	}
	return &resolutionSettings{
		options:  options,
		resolver: module.NewResolver(resolutionHost{project.fs, folder}, ResolverOptions(options), "", ""),
		formats:  make(map[string]ast.SourceFileMetaData),
	}
}

func (project *projectResolver) indexReferences(solution *tsoptions.ParsedCommandLine) {
	raw, ok := solution.Raw.(*collections.OrderedMap[string, any])
	if !ok {
		return
	}
	files, _ := raw.Get("files")
	if list, ok := files.([]any); !ok || len(list) != 0 {
		return
	}
	for _, reference := range solution.ProjectReferences() {
		config := core.ResolveProjectReferencePath(reference)
		if _, inside := project.relative(project.folder, config); !inside {
			continue
		}
		parsed := project.parseConfig(config)
		if parsed == nil {
			continue
		}
		settings := project.newSettings(tspath.GetDirectoryPath(config), parsed.CompilerOptions())
		project.references = append(project.references, settings)
		for _, name := range parsed.FileNames() {
			key := project.key(name)
			if _, included := project.indexed[key]; included && project.referenced[key] == nil {
				project.referenced[key] = settings
			}
		}
	}
}

// ConfigError carries a user-facing diagnostic through resolver callbacks that have no error return.
type ConfigError struct {
	Filename string
	Message  string
}

func (diagnostic ConfigError) Error() string {
	return fmt.Sprintf("Invalid compiler configuration %s: %s", diagnostic.Filename, diagnostic.Message)
}

// removedOptions are the compiler options TypeScript 6 still accepts and typescript-go no longer declares, with the
// type of their value.
var removedOptions = map[string]string{
	"importsNotUsedAsValues":         "string",
	"preserveValueImports":           "boolean",
	"suppressImplicitAnyIndexErrors": "boolean",
	"suppressExcessPropertyErrors":   "boolean",
	"noStrictGenericChecks":          "boolean",
	"noImplicitUseStrict":            "boolean",
	"keyofStringsOnly":               "boolean",
	"charset":                        "string",
	"out":                            "string",
}

// removedOption returns the assignment of a removed option that typescript-go reports as unknown, nil for any other
// diagnostic. It reads the file that raised it because the option may come from an extended config.
func removedOption(diagnostic *ast.Diagnostic) (string, *ast.PropertyAssignment) {
	if diagnostic.Code() != diagnostics.Unknown_compiler_option_0.Code() || diagnostic.File() == nil {
		return "", nil
	}
	name := astnav.GetTokenAtPosition(diagnostic.File(), diagnostic.Pos())
	if name == nil || !ast.IsStringLiteral(name) || name.Parent == nil || !ast.IsPropertyAssignment(name.Parent) {
		return "", nil
	}
	for option := range removedOptions {
		if strings.EqualFold(option, name.Text()) {
			return option, name.Parent.AsPropertyAssignment()
		}
	}
	return "", nil
}

// validateRemovedOption checks the value of a removed option as TypeScript 6 does; nil accepts it.
func validateRemovedOption(diagnostic *ast.Diagnostic) *ast.Diagnostic {
	option, assignment := removedOption(diagnostic)
	if assignment == nil {
		return diagnostic
	}
	value, expected := assignment.Initializer, removedOptions[option]
	valid := value.Kind == ast.KindNullKeyword
	switch expected {
	case "boolean":
		valid = valid || value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword
	case "string":
		valid = valid || value.Kind == ast.KindStringLiteral
	}
	if !valid {
		return ast.NewCompilerDiagnostic(diagnostics.Compiler_option_0_requires_a_value_of_type_1, option, expected)
	}
	if option == "importsNotUsedAsValues" && value.Kind == ast.KindStringLiteral &&
		!slices.Contains([]string{"remove", "preserve", "error"}, strings.ToLower(value.Text())) {
		return ast.NewCompilerDiagnostic(diagnostics.Argument_for_0_option_must_be_Colon_1, "--"+option, "'remove', 'preserve', 'error'")
	}
	return nil
}

// preservesValueImports is the value of preserveValueImports, which typescript-go only names in its diagnostics. The
// config's own value wins over one it extends.
func preservesValueImports(config string, reported []*ast.Diagnostic) bool {
	preserved := false
	for _, diagnostic := range reported {
		option, assignment := removedOption(diagnostic)
		if option != "preserveValueImports" {
			continue
		}
		preserved = assignment.Initializer.Kind == ast.KindTrueKeyword
		if diagnostic.File().FileName() == config {
			return preserved
		}
	}
	return preserved
}

func (project *projectResolver) readOptions(config string) *core.CompilerOptions {
	// Input discovery is already complete. Only referenced projects need their source lists.
	host := resolutionHost{wrapvfs.Wrap(project.fs, wrapvfs.Replacements{GetAccessibleEntries: func(string) vfs.Entries { return vfs.Entries{} }}), project.folder}
	parsed, configDiagnostics := tsoptions.GetParsedCommandLineOfConfigFile(config, nil, nil, host, nil)
	if parsed != nil {
		configDiagnostics = append(configDiagnostics, parsed.Errors...)
	}
	const emptyFileList, noInputs = 18002, 18003
	ownBroken, lost := project.reportBroken(config, parsed, configDiagnostics)
	project.noteIgnoredOptions(config, configDiagnostics)
	// Every missing base is noted before the first error stops the scan.
	var invalid *ConfigError
	for _, reported := range configDiagnostics {
		diagnostic := validateRemovedOption(reported)
		if diagnostic == nil || lost[reported] || tsconfig.Tolerated(diagnostic) || diagnostic.Code() == emptyFileList || diagnostic.Code() == noInputs {
			continue
		}
		if base, missing := sharedcore.MissingPackageBase(diagnostic, tspath.GetDirectoryPath(config)); missing {
			if project.program != nil {
				// Node parses the loaded config object, so a missing base has no source location there.
				detail := diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), "\n", locale.Default)
				message := "Note: " + detail + " Checked with this config's own settings until it is installed. " + tsconfig.GeneratedHint(base)
				project.program.NoteOnce("maint-base:"+base, strings.TrimRight(message, " "))
			}
			continue
		}
		// The values of a broken config are recovered guesses.
		if invalid != nil || ownBroken {
			continue
		}
		invalid = &ConfigError{Filename: config, Message: diagnosticMessage(diagnostic)}
	}
	if invalid != nil {
		panic(*invalid)
	}
	// A generated config can disappear between discovery and reading. Keep
	// the normal resolver defaults when its only diagnostic was a missing base.
	if parsed == nil {
		return nil
	}
	project.indexReferences(parsed)
	options := parsed.CompilerOptions()
	if preservesValueImports(config, configDiagnostics) {
		// Both options keep an import whose names are only used as types, and the rules ask nothing else of this one.
		options.IsolatedModules = core.TSTrue
	}
	return options
}

func (project *projectResolver) settings(folder string) *resolutionSettings {
	if known := project.folders[folder]; known != nil {
		return known
	}
	parent := tspath.GetDirectoryPath(folder)
	root := project.key(folder) == project.key(project.folder) || folder == parent
	config := project.config(folder)
	if config == "" && !root {
		project.folders[folder] = project.settings(parent)
		return project.folders[folder]
	}
	if config == "" {
		config, _ = sharedcore.CoveringConfig(project.fs, project.folder)
	}
	var options *core.CompilerOptions
	if config != "" {
		options = project.readOptions(tspath.NormalizePath(config))
	}
	if options == nil {
		options = &core.CompilerOptions{Module: core.ModuleKindESNext, ModuleResolution: core.ModuleResolutionKindBundler, AllowJs: core.TSTrue}
	}
	if root && options.Paths == nil {
		project.inheritAliases(options)
	}
	project.folders[folder] = project.newSettings(folder, options)
	return project.folders[folder]
}

func (project *projectResolver) fileSettings(filename string) *resolutionSettings {
	defaults := project.settings(tspath.GetDirectoryPath(filename))
	if referenced := project.referenced[project.key(filename)]; referenced != nil {
		return referenced
	}
	return defaults
}

func (project *projectResolver) existingAsset(specifier, filename string) bool {
	// A name such as `.env` has no extension in Node.
	if (!strings.HasPrefix(specifier, "./") && !strings.HasPrefix(specifier, "../")) || path.Ext(specifier) == "" ||
		path.Ext(specifier) == path.Base(specifier) || moduleExtension.MatchString(specifier) {
		return false
	}
	target := tspath.GetNormalizedAbsolutePath(specifier, tspath.GetDirectoryPath(filename))
	relative, inside := project.relative(project.folder, target)
	if !inside {
		return false
	}
	current := project.folder
	for part := range strings.SplitSeq(relative, "/") {
		if _, link := project.fs.GetAccessibleEntries(current).Symlinks[part]; link {
			return false
		}
		current = tspath.CombinePaths(current, part)
	}
	return project.fs.FileExists(target)
}

func (project *projectResolver) resolve(specifier, filename string, usage *ast.Node, onUnscanned func(model.UnscannedLocation)) (string, bool) {
	filename = tspath.GetNormalizedAbsolutePath(filename, project.folder)
	key := project.key(filename)
	if _, indexed := project.indexed[key]; !indexed && !project.containers[key] {
		return "", false
	}
	settings := project.fileSettings(filename)
	resolved, ok := project.resolveWith(settings, specifier, filename, usage, onUnscanned)
	if !ok && project.isComponent(filename) {
		resolved, ok = project.resolveFromReferences(specifier, filename, usage)
	}
	if !ok {
		if aliased, aliases := project.aliasedSettings(settings, filename); aliased != nil && namesAlias(aliases, specifier) {
			return project.resolveWith(aliased, specifier, filename, usage, onUnscanned)
		}
	}
	return resolved, ok
}

func (project *projectResolver) resolveWith(settings *resolutionSettings, specifier, filename string, usage *ast.Node, onUnscanned func(model.UnscannedLocation)) (string, bool) {
	mode := settings.mode(filename, usage)
	resolved, _ := settings.resolver.ResolveModuleName(specifier, filename, mode, nil)
	if !resolved.IsResolved() {
		if onUnscanned != nil && project.existingAsset(specifier, filename) {
			onUnscanned(model.UnscannedLocationProject)
		}
		return "", false
	}
	target := resolved.ResolvedFileName
	if local, ok := project.indexedTarget(target); ok {
		return local, true
	}
	if local, ok := project.describedScript(target, filename); ok {
		return local, true
	}
	if onUnscanned != nil {
		location := model.UnscannedLocationProject
		if strings.Contains(target, "/node_modules/") {
			location = model.UnscannedLocationPackage
		}
		onUnscanned(location)
	}
	return "", false
}

func (project *projectResolver) indexedTarget(target string) (string, bool) {
	if local, ok := project.indexed[project.key(target)]; ok {
		return local, true
	}
	if relative, inside := project.relative(project.realFolder, project.fs.Realpath(target)); inside {
		if local, ok := project.indexed[project.key(relative)]; ok {
			return local, true
		}
	}
	return "", false
}

// describedScript is the JavaScript file beside a declaration file, which an import of the declarations loads at run
// time. One declaration file naming another loads nothing.
func (project *projectResolver) describedScript(target, importer string) (string, bool) {
	parts := declarationName.FindStringSubmatch(target)
	if parts == nil || declarationName.MatchString(importer) {
		return "", false
	}
	stem := strings.TrimSuffix(target, parts[0])
	extensions := []string{parts[1] + "js"}
	if parts[1] == "." {
		extensions = append(extensions, ".jsx")
	}
	for _, extension := range extensions {
		if local, ok := project.indexedTarget(stem + extension); ok {
			return local, true
		}
	}
	return "", false
}

func (settings *resolutionSettings) metadata(filename string) ast.SourceFileMetaData {
	if known, ok := settings.formats[filename]; ok {
		return known
	}
	var metadata ast.SourceFileMetaData
	resolution := settings.options.GetModuleResolutionKind()
	if resolution >= core.ModuleResolutionKindNode16 && resolution <= core.ModuleResolutionKindNodeNext || strings.Contains(filename, "/node_modules/") {
		scope := settings.resolver.GetPackageScopeForPath(tspath.GetDirectoryPath(filename))
		if scope.Exists() {
			metadata.PackageJsonType, _ = scope.Contents.Type.GetValue()
		}
		metadata.ImpliedNodeFormat = ast.GetImpliedNodeFormatForFile(filename, metadata.PackageJsonType)
	} else if tspath.FileExtensionIsOneOf(filename, []string{".mts", ".cts", ".mjs", ".cjs"}) {
		metadata.ImpliedNodeFormat = ast.GetImpliedNodeFormatForFile(filename, "")
	}
	settings.formats[filename] = metadata
	return metadata
}

// The compiler's Program.GetModeForUsageLocation is unavailable for standalone parsed files.
func (settings *resolutionSettings) mode(filename string, usage *ast.Node) core.ResolutionMode {
	metadata := settings.metadata(filename)
	if usage == nil || usage.Parent == nil {
		return metadata.ImpliedNodeFormat
	}
	parent := usage.Parent
	var attributes *ast.Node
	switch {
	case ast.IsImportDeclaration(parent) && ast.IsExclusivelyTypeOnlyImportOrExport(parent):
		attributes = parent.AsImportDeclaration().Attributes
	case ast.IsExportDeclaration(parent) && ast.IsExclusivelyTypeOnlyImportOrExport(parent):
		attributes = parent.AsExportDeclaration().Attributes
	case ast.IsLiteralTypeNode(parent) && ast.IsImportTypeNode(parent.Parent):
		attributes = parent.Parent.AsImportTypeNode().Attributes
	}
	if override, ok := attributes.GetResolutionModeOverride(); ok {
		return override
	}
	options := settings.options
	resolution := options.GetModuleResolutionKind()
	node := resolution >= core.ModuleResolutionKindNode16 && resolution <= core.ModuleResolutionKindNodeNext
	if !node && !options.GetResolvePackageJsonExports() && !options.GetResolvePackageJsonImports() {
		return core.ResolutionModeNone
	}
	if ast.IsRequireCall(parent, false) || ast.IsExternalModuleReference(parent) && ast.IsImportEqualsDeclaration(parent.Parent) {
		return core.ResolutionModeCommonJS
	}
	emit := ast.GetEmitModuleFormatOfFileWorker(filename, options, metadata)
	if ast.IsImportCall(ast.WalkUpParenthesizedExpressions(parent)) {
		if ast.ShouldTransformImportCall(filename, options, emit) {
			return core.ResolutionModeCommonJS
		}
		return core.ResolutionModeESM
	}
	if emit == core.ModuleKindCommonJS {
		return core.ResolutionModeCommonJS
	}
	if emit.IsNonNodeESM() || emit == core.ModuleKindPreserve {
		return core.ResolutionModeESM
	}
	return core.ResolutionModeNone
}
