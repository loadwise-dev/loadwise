// Port of lib/shared/config.ts.
package sharedcoreunit

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/a11ycore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/exposuremass"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/orm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

// loadwise.config.json: one file for the checker selection, ignored paths, per-rule levels and each pillar's policy.
// Every checker calls loadSettings once and filters its findings through the result, so a new pillar gets the
// whole configuration by making that one call.

// SourceSettingsValues is the `values` parameter of loadSourceSettings: `ignore` holds rule ids from the command line
// and LoadwiseConfig is the `loadwise-config` option (nil when absent).
type SourceSettingsValues struct {
	Ignore         []string
	LoadwiseConfig *string
}

const configFileName = "loadwise.config.json"
const jsoncConfigFileName = "loadwise.config.jsonc"

var showUnprovenRulesVariable = jsre.MustCompile(`^(?:1|true)$`, "i")
var topLevelKeys = []string{
	"$schema",
	"extends",
	"checkers",
	"ignore",
	"rules",
	"showUnprovenRules",
	"overrides",
	"performance",
	"maintainability",
	"rulePacks",
	"security",
	"accessibility",
}

// pillarNames of reporting/checker-names.ts (the keys of reportNames), which stays in Node.
var pillarNames = []string{"perf", "rel", "maint", "sec", "a11y"}

// configuredRuleIds of reporting/pillar-rules.ts stays in Node: it reads the rule registry of every checker.
func configuredRuleIds() *jskit.Set[string] {
	panic("TODO(F-scan-program): Node must send the configured rule ids (registered and polyglot) with the job")
}

// rememberedVerdicts of agent/remembered-verdicts.ts stays in Node: it reads the agent's review history. The
// function it returns gives a finding's remembered verdict, "" when there is none.
func rememberedVerdicts(fileBase string) func(finding *rule.Finding) string {
	panic("TODO(F-scan-program): Node must send the remembered verdicts of the project")
}

// withdrawConfirmation of reporting/confidence.ts stays in Node (it asks isDefaultHidingReason of the finding's
// reason): a finding that is not hidden by default keeps its confirmation.
func withdrawConfirmation(finding *rule.Finding) {
	panic("TODO(F-scan-program): Node must apply withdrawConfirmation to the settled findings")
}

// loadedConfig is LoadedConfig of settings.ts. model.LoadedConfig cannot say whether `showUnprovenRules` was set, which
// the nearest-config rule needs, so the Go side keeps the flag as a pointer here.
type loadedConfig struct {
	filename          string
	directory         string
	config            model.LoadwiseConfig
	showUnprovenRules *bool
	parent            *loadedConfig
	// declarativeRules is nil when undefined.
	declarativeRules []DeclarativeImportRule
}

func readConfigFile(fileSystem vfs.FS, filename string) (string, error) {
	contents, found := fileSystem.ReadFile(filename)
	if !found {
		return "", errors.New("Cannot find config file " + filename)
	}
	return contents, nil
}

var unsafeExtends = jsre.MustCompile(`(?:^(?:[\w+.-]+:|[/\\]))|\0`, "")
var extendsLineBreak = jsre.MustCompile(`[\r\n]`, "")

// configSource is the result of parseConfigSource.
type configSource struct {
	filename  string
	directory string
	config    *rule.Object
	packPaths []string
	// parentPath is "" when the config does not extend another.
	parentPath string
}

func parseConfigSource(filename string, source string) (*configSource, error) {
	text := strings.TrimPrefix(source, "\uFEFF")
	jsonc := jskit.ToLowerCase(nodeExtname(filename)) == ".jsonc"
	contents := text
	if jsonc {
		masked, err := template.MaskJsonComments(filename, text)
		if err != nil {
			return nil, err
		}
		contents = masked
	}
	config, err := parseOrderedJSON(contents)
	if err != nil {
		var syntaxError *template.JSONSyntaxError
		if errors.As(err, &syntaxError) {
			format := "JSON"
			if jsonc {
				format = "JSONC"
			}
			return nil, template.JsoncSyntaxError(filename, contents, syntaxError.Message, format)
		}
		return nil, err
	}
	// A repeated key silently drops its first value, which would hide a policy scope or a rule
	// level.
	if duplicateErr := orm.RejectDuplicateKeys(contents, "config key"); duplicateErr != nil {
		return nil, errors.New("Invalid " + filename + ": " + duplicateErr.Error())
	}
	if !isRecord(config) {
		return nil, errors.New("Invalid " + filename + ": expected a JSON object.")
	}
	configObject := asRecord(config)
	var packPaths any = []any{}
	if hasOwn(configObject, "rulePacks") {
		packPaths = property(configObject, "rulePacks")
	}
	problems := []string{}
	if !stringList(packPaths, "rulePacks", &problems) {
		return nil, errors.New("Invalid " + filename + ": " + problems[0])
	}
	directory := nodeDirname(filename)
	requested := property(configObject, "extends")
	if hasOwn(configObject, "extends") {
		requestedText, isString := requested.(string)
		if !isString || requestedText == "" || requestedText != jskit.Trim(requestedText) || extendsLineBreak.Test(requestedText) || unsafeExtends.Test(requestedText) {
			return nil, errors.New("Invalid " + filename + ": extends must name a relative local configuration file.")
		}
	}
	parentPath := ""
	if requestedText, isString := requested.(string); isString {
		parentPath = nodeResolve(directory, system.NormalizeSlashes(requestedText))
	}
	return &configSource{filename: filename, directory: directory, config: configObject, packPaths: stringsOf(packPaths), parentPath: parentPath}, nil
}

func validatedConfig(source *configSource, knownRules *jskit.Set[string], declarativeRules []DeclarativeImportRule, parent *loadedConfig) (*loadedConfig, error) {
	if parent != nil {
		for _, inheritedRule := range parent.declarativeRules {
			knownRules.Add(inheritedRule.RuleID)
		}
	}
	for _, declarativeRule := range declarativeRules {
		if knownRules.Has(declarativeRule.RuleID) {
			return nil, errors.New(source.filename + ": duplicate inherited rule ID " + declarativeRule.RuleID + ".")
		}
		knownRules.Add(declarativeRule.RuleID)
	}
	if err := validateConfig(source.config, source.filename, knownRules); err != nil {
		return nil, err
	}
	config, showUnprovenRules := loadwiseConfigOf(source.config)
	if parent == nil {
		return &loadedConfig{
			filename:          source.filename,
			directory:         source.directory,
			config:            config,
			showUnprovenRules: showUnprovenRules,
			declarativeRules:  declarativeRules,
		}, nil
	}
	inherited := parent.config
	if config.Checkers == nil {
		config.Checkers = inherited.Checkers
	}
	if config.Performance == nil {
		config.Performance = inherited.Performance
	}
	if config.Maintainability == nil {
		config.Maintainability = inherited.Maintainability
	}
	if config.Security == nil {
		config.Security = inherited.Security
	}
	if config.Accessibility == nil {
		config.Accessibility = inherited.Accessibility
	}
	loaded := &loadedConfig{
		filename:          source.filename,
		directory:         source.directory,
		config:            config,
		showUnprovenRules: showUnprovenRules,
		parent:            parent,
	}
	if parent.declarativeRules != nil || declarativeRules != nil {
		loaded.declarativeRules = append(append([]DeclarativeImportRule{}, parent.declarativeRules...), declarativeRules...)
	}
	return loaded, nil
}

func parseLocalConfig(fileSystem vfs.FS, parsed *configSource, parent *loadedConfig) (*loadedConfig, error) {
	knownRules := configuredRuleIds()
	var declarativeRules []DeclarativeImportRule
	if len(parsed.packPaths) > 0 {
		loadedRules, err := loadRulePacks(fileSystem, parsed.directory, parsed.packPaths, knownRules)
		if err != nil {
			return nil, err
		}
		declarativeRules = loadedRules
	}
	return validatedConfig(parsed, knownRules, declarativeRules, parent)
}

func parseConfigFile(fileSystem vfs.FS, filename string, source string) (*loadedConfig, error) {
	parsed, err := parseConfigSource(filename, source)
	if err != nil {
		return nil, err
	}
	return parseLocalConfig(fileSystem, parsed, nil)
}

const maxInheritanceFiles = 32

func recordConfig(visited *jskit.Set[string], identity string, filename string) error {
	if visited.Has(identity) {
		return errors.New("Circular config inheritance at " + filename + ".")
	}
	if visited.Len() >= maxInheritanceFiles {
		return errors.New("Config inheritance exceeds " + strconv.Itoa(maxInheritanceFiles) + " files at " + filename + ".")
	}
	visited.Add(identity)
	return nil
}

// editorPolicyRoot: the TS tells `.git` by lstat, so a symbolic link to it does not count; the virtual file system
// follows links.
func editorPolicyRoot(fileSystem vfs.FS, directory string) string {
	canonicalRoot := fileSystem.Realpath(directory)
	for candidate := canonicalRoot; ; candidate = nodeDirname(candidate) {
		git := nodeJoin(candidate, ".git")
		if fileSystem.DirectoryExists(git) || fileSystem.FileExists(git) {
			return candidate
		}
		if candidate == nodeDirname(candidate) {
			return canonicalRoot
		}
	}
}

const maxEditorPolicyBytes = 256 * 1024

// readInheritedEditorConfig: the TS opens the file without following links and compares device and inode between
// lstat and fstat; identity is already a real path here and the virtual file system has no such guard.
func readInheritedEditorConfig(fileSystem vfs.FS, identity string) (string, error) {
	before := fileSystem.Stat(identity)
	if before == nil || !before.Mode().IsRegular() {
		return "", errors.New("Cannot read inherited config file " + identity)
	}
	tooLarge := errors.New("Inherited editor config exceeds the limit of 256 KiB: " + identity)
	if before.Size() > maxEditorPolicyBytes {
		return "", tooLarge
	}
	contents, found := fileSystem.ReadFile(identity)
	if !found {
		return "", errors.New("Cannot read inherited config file " + identity)
	}
	if len(contents) > maxEditorPolicyBytes {
		return "", tooLarge
	}
	return decodeUTF8Lossy(contents), nil
}

// chainOptions is the options parameter of loadConfigChain; the nil members are undefined.
type chainOptions struct {
	getEditorRoot func() string
	source        *string
	onParent      func(filename string)
}

func loadConfigChain(fileSystem vfs.FS, filename string, visited *jskit.Set[string], options chainOptions) (*loadedConfig, error) {
	identity := ""
	hasIdentity := false
	if visited.Len() > 0 && options.getEditorRoot != nil {
		if fileSystem.Stat(filename) == nil {
			return nil, errors.New("Cannot find config file " + filename)
		}
		identity = fileSystem.Realpath(filename)
		hasIdentity = true
		if !system.IsPathInsideOrEqual(options.getEditorRoot(), identity) {
			return nil, errors.New("Inherited config is outside the editor project: " + filename)
		}
	}
	var source string
	switch {
	case options.source != nil:
		source = *options.source
	case hasIdentity:
		contents, err := readInheritedEditorConfig(fileSystem, identity)
		if err != nil {
			return nil, err
		}
		source = contents
	default:
		contents, err := readConfigFile(fileSystem, filename)
		if err != nil {
			return nil, err
		}
		source = contents
	}
	parsed, err := parseConfigSource(filename, source)
	if err != nil {
		return nil, err
	}
	if parsed.parentPath != "" || visited.Len() > 0 {
		recordedIdentity := identity
		if !hasIdentity {
			recordedIdentity = fileSystem.Realpath(filename)
		}
		if err := recordConfig(visited, recordedIdentity, filename); err != nil {
			return nil, err
		}
	}
	var parent *loadedConfig
	if parsed.parentPath != "" {
		if options.onParent != nil {
			options.onParent(parsed.parentPath)
		}
		parent, err = loadConfigChain(fileSystem, parsed.parentPath, visited, chainOptions{getEditorRoot: options.getEditorRoot, onParent: options.onParent})
		if err != nil {
			return nil, err
		}
	}
	return parseLocalConfig(fileSystem, parsed, parent)
}

func loadEditorConfigFile(fileSystem vfs.FS, filename string, source string, directory string) (*loadedConfig, error) {
	root := ""
	hasRoot := false
	getEditorRoot := func() string {
		if !hasRoot {
			root = editorPolicyRoot(fileSystem, directory)
			hasRoot = true
		}
		return root
	}
	return loadConfigChain(fileSystem, filename, jskit.NewSet[string](), chainOptions{getEditorRoot: getEditorRoot, source: &source})
}

// parseEditorConfigFile of config.ts is asynchronous (promises and an AbortSignal) and belongs to the language server,
// which stays in Node: it is not ported.

var trustedBindingKeys = []string{"module", "export", "use"}
var moduleSpecifier = jsre.MustCompile(`^[\w@./:#-]+$`, "")
var exportName = jsre.MustCompile(`^[A-Za-z_$][\w$]*$`, "")
var trustedBindingUses = []string{"auth-route-middleware", "redirect-target-predicate"}
var securityKeys = []string{"trustedBindings", "models"}

func validateSecurityPolicy(security any, problems *[]string) {
	if !isRecord(security) {
		*problems = append(*problems, "security must be an object.")
		return
	}
	securityObject := asRecord(security)
	for _, key := range ownKeys(securityObject) {
		if !containsString(securityKeys, key) {
			*problems = append(*problems, "unknown key \""+key+"\" in security.")
		}
	}
	if hasOwn(securityObject, "models") {
		authcryptoplaintext.ValidateSecurityModels(property(securityObject, "models"), problems)
	}
	if !hasOwn(securityObject, "trustedBindings") {
		return
	}
	bindings, isArray := property(securityObject, "trustedBindings").([]any)
	if !isArray {
		*problems = append(*problems, "security.trustedBindings must be an array.")
		return
	}
	seen := jskit.NewSet[string]()
	for index, binding := range bindings {
		label := "security.trustedBindings[" + strconv.Itoa(index) + "]"
		bindingObject := asRecord(binding)
		valid := isRecord(binding)
		if valid {
			for _, key := range ownKeys(bindingObject) {
				if !containsString(trustedBindingKeys, key) {
					valid = false
					break
				}
			}
		}
		if !valid {
			*problems = append(*problems, label+" must be an object with module, export and use.")
			continue
		}
		module := property(bindingObject, "module")
		exported := property(bindingObject, "export")
		use := property(bindingObject, "use")
		if moduleText, isString := module.(string); !isString || !moduleSpecifier.Test(moduleText) {
			*problems = append(*problems, label+".module must be an exact module specifier.")
		}
		if exportedText, isString := exported.(string); !isString || !exportName.Test(exportedText) {
			*problems = append(*problems, label+".export must be an exact export name.")
		}
		if useText, isString := use.(string); !isString || !containsString(trustedBindingUses, useText) {
			*problems = append(*problems, label+".use must be one of "+strings.Join(trustedBindingUses, ", ")+".")
		}
		identity := jskit.JSONStringify([]any{module, exported, use})
		if seen.Has(identity) {
			*problems = append(*problems, label+" is a duplicate binding.")
		}
		seen.Add(identity)
	}
}

func validateConfig(config *rule.Object, filename string, knownRules *jskit.Set[string]) error {
	problems := []string{}
	for _, key := range ownKeys(config) {
		if containsString(topLevelKeys, key) {
			continue
		}
		problems = append(problems, "unknown key \""+key+"\". Allowed keys: "+strings.Join(topLevelKeys, ", ")+"."+system.DidYouMean(key, topLevelKeys))
	}
	if hasOwn(config, "$schema") {
		if _, isString := property(config, "$schema").(string); !isString {
			problems = append(problems, "$schema must be a string.")
		}
	}
	validateConfiguredCheckers(config, &problems)
	if hasOwn(config, "ignore") {
		patterns, isArray := property(config, "ignore").([]any)
		valid := isArray
		for _, pattern := range patterns {
			if !isIgnorePattern(pattern) {
				valid = false
				break
			}
		}
		if !valid {
			problems = append(problems, "ignore must be an array of non-empty strings or objects with one non-empty include glob.")
		}
	}
	if hasOwn(config, "rules") {
		checkRuleLevels(property(config, "rules"), "rules", knownRules, &problems)
	}
	if hasOwn(config, "showUnprovenRules") {
		if _, isBoolean := property(config, "showUnprovenRules").(bool); !isBoolean {
			problems = append(problems, "showUnprovenRules must be true or false.")
		}
	}
	if hasOwn(config, "overrides") {
		checkOverrides(property(config, "overrides"), knownRules, &problems)
	}
	for _, section := range []string{"performance", "maintainability"} {
		if hasOwn(config, section) && !isRecord(property(config, section)) {
			problems = append(problems, section+" must be an object.")
		}
	}
	if hasOwn(config, "security") {
		validateSecurityPolicy(property(config, "security"), &problems)
	}
	if hasOwn(config, "accessibility") {
		a11ycore.ValidateAccessibilityPolicy(property(config, "accessibility"), &problems)
	}
	if len(problems) > 0 {
		lines := make([]string, len(problems))
		for index, problem := range problems {
			lines[index] = "  - " + problem
		}
		return errors.New("Invalid " + filename + ":\n" + strings.Join(lines, "\n"))
	}
	return nil
}

func validateConfiguredCheckers(config *rule.Object, problems *[]string) {
	if !hasOwn(config, "checkers") {
		return
	}
	checkers := property(config, "checkers")
	names, isArray := checkers.([]any)
	if stringList(checkers, "checkers", problems) && len(names) == 0 {
		*problems = append(*problems, "checkers needs at least one name.")
	}
	if !isArray {
		return
	}
	for _, name := range names {
		text, isString := name.(string)
		if !isString || !containsString(pillarNames, text) {
			*problems = append(*problems, "unknown checker \""+templateString(name)+"\"; use "+strings.Join(pillarNames, ", ")+".")
		}
	}
}

// isFile of config.ts.
func configIsFile(fileSystem vfs.FS, filename string) bool {
	return isFile(fileSystem, filename)
}

// projectConfigFile is loadwise.config.json, or loadwise.config.jsonc when it is the only one in the folder. The
// empty string is undefined.
func projectConfigFile(fileSystem vfs.FS, directory string) string {
	for _, name := range []string{configFileName, jsoncConfigFileName} {
		filename := nodeJoin(directory, name)
		if configIsFile(fileSystem, filename) {
			return filename
		}
	}
	return ""
}

// loadConfigOptions is the parameter object of loadConfig; the nil members are undefined.
type loadConfigOptions struct {
	directory       string
	explicit        *string
	editorDirectory *string
	onParent        func(filename string)
}

// loadConfig: the explicit file wins; otherwise the config sits in the project folder. Returns nil when there is
// none.
func loadConfig(fileSystem vfs.FS, options loadConfigOptions) (*loadedConfig, error) {
	if options.explicit != nil && jskit.Trim(*options.explicit) == "" {
		return nil, errors.New("Expected a configuration file path.")
	}
	editorDirectory := options.editorDirectory
	if editorDirectory == nil && template.IsEditorScan(nil) {
		editorDirectory = &options.directory
	}
	var filename string
	if options.explicit == nil {
		filename = projectConfigFile(fileSystem, options.directory)
	} else {
		filename = nodeResolve(*options.explicit)
	}
	if filename == "" {
		return nil, nil
	}
	chain := chainOptions{onParent: options.onParent}
	if editorDirectory != nil {
		editorRoot := ""
		hasEditorRoot := false
		chain.getEditorRoot = func() string {
			if !hasEditorRoot {
				editorRoot = editorPolicyRoot(fileSystem, *editorDirectory)
				hasEditorRoot = true
			}
			return editorRoot
		}
	}
	return loadConfigChain(fileSystem, filename, jskit.NewSet[string](), chain)
}

// levelOf is "" for undefined.
func levelOf(setting model.RuleSetting) string {
	return setting.Level
}

func optionsOf(setting model.RuleSetting) model.RuleOptions {
	if setting.HasObject {
		return setting.Options
	}
	return nil
}

// mergedOptions is `{ ...merged, ...options }`.
func mergedOptions(merged model.RuleOptions, options model.RuleOptions) model.RuleOptions {
	result := jskit.NewMap[string, model.RuleOptionValue]()
	for _, source := range []model.RuleOptions{merged, options} {
		if source == nil {
			continue
		}
		source.Each(func(option string, value model.RuleOptionValue) {
			result.Set(option, value)
		})
	}
	return result
}

type layerOverride struct {
	matches func(relativeFile string) bool
	rules   *jskit.Map[string, model.RuleSetting]
}

type optionOverride struct {
	matches func(relativeFile string) bool
	options model.RuleOptions
}

type settingsLayer struct {
	directory       string
	config          model.LoadwiseConfig
	isIgnored       func(relativeFile string, subtree bool) bool
	overrides       []layerOverride
	optionOverrides *jskit.Map[string, []optionOverride]
}

// createSettings is what a checker needs from the config: its policy section, plus the filters that apply to its
// findings. loaded is nil when there is no config. RuleLayers of the TS settings has no field in model.LoadwiseSettings
// and nothing in Go reads it.
func createSettings(fileSystem vfs.FS, loaded *loadedConfig, cliIgnore []string) *model.LoadwiseSettings {
	config := model.LoadwiseConfig{}
	if loaded != nil {
		config = loaded.config
	}
	cliOff := jskit.NewSet(cliIgnore...)
	sources := []*loadedConfig{}
	for source := loaded; source != nil; source = source.parent {
		sources = append([]*loadedConfig{source}, sources...)
	}
	layers := make([]*settingsLayer, len(sources))
	for index, source := range sources {
		layer := &settingsLayer{
			directory:       source.directory,
			config:          source.config,
			isIgnored:       system.CreateIgnoreMatcher(source.config.Ignore),
			optionOverrides: jskit.NewMap[string, []optionOverride](),
		}
		for _, override := range source.config.Overrides {
			layer.overrides = append(layer.overrides, layerOverride{matches: system.CreateGlobMatcher(override.Files), rules: override.Rules})
		}
		for _, override := range layer.overrides {
			override.rules.Each(func(ruleID string, setting model.RuleSetting) {
				options := optionsOf(setting)
				if options == nil {
					return
				}
				entries, _ := layer.optionOverrides.Get(ruleID)
				layer.optionOverrides.Set(ruleID, append(entries, optionOverride{matches: override.matches, options: options}))
			})
		}
		layers[index] = layer
	}
	// LOADWISE_SHOW_UNPROVEN_RULES turns it on for one run or CI job; otherwise the nearest config that sets it
	// decides, like a rule level.
	showUnprovenRules := showUnprovenRulesVariable.Test(os.Getenv("LOADWISE_SHOW_UNPROVEN_RULES"))
	if !showUnprovenRules {
		for _, source := range sources {
			if source.showUnprovenRules != nil {
				showUnprovenRules = *source.showUnprovenRules
			}
		}
	}

	// ruleSettings is the generator of the TS: it calls visit with each setting in order.
	ruleSettings := func(ruleID string, file *string, visit func(setting model.RuleSetting)) {
		for _, layer := range layers {
			rules := layer.config.Rules
			if rules != nil && rules.Has(ruleID) {
				setting, _ := rules.Get(ruleID)
				visit(setting)
			}
			if file == nil || len(layer.overrides) == 0 {
				continue
			}
			relative := sharedcore.RelativeToBase(fileSystem, layer.directory, *file)
			for _, override := range layer.overrides {
				if override.rules.Has(ruleID) && override.matches(relative) {
					setting, _ := override.rules.Get(ruleID)
					visit(setting)
				}
			}
		}
	}

	// levelFor is "" for undefined.
	levelFor := func(ruleID string, file *string) string {
		if cliOff.Has(ruleID) {
			return "off"
		}
		level := ""
		ruleSettings(ruleID, file, func(setting model.RuleSetting) {
			level = levelOf(setting)
		})
		return level
	}

	ruleOptions := func(ruleID string, relativeFile string) model.RuleOptions {
		var merged model.RuleOptions
		var file *string
		if loaded != nil && relativeFile != "" {
			resolved := nodeResolve(loaded.directory, relativeFile)
			file = &resolved
		}
		for _, layer := range layers {
			rules := layer.config.Rules
			if rules != nil && rules.Has(ruleID) {
				setting, _ := rules.Get(ruleID)
				if baseOptions := optionsOf(setting); baseOptions != nil {
					merged = mergedOptions(merged, baseOptions)
				}
			}
			if file == nil {
				continue
			}
			entries, hasEntries := layer.optionOverrides.Get(ruleID)
			if !hasEntries {
				continue
			}
			relative := sharedcore.RelativeToBase(fileSystem, layer.directory, *file)
			for _, entry := range entries {
				if entry.matches(relative) {
					merged = mergedOptions(merged, entry.options)
				}
			}
		}
		return merged
	}

	isRuleOffEverywhere := func(ruleID string) bool {
		if cliOff.Has(ruleID) {
			return true
		}
		disabled := false
		for _, layer := range layers {
			rules := layer.config.Rules
			if rules != nil && rules.Has(ruleID) {
				setting, _ := rules.Get(ruleID)
				disabled = levelOf(setting) == "off"
			}
			if !disabled {
				continue
			}
			for _, override := range layer.overrides {
				if setting, has := override.rules.Get(ruleID); has && levelOf(setting) != "off" {
					disabled = false
					break
				}
			}
		}
		return disabled
	}

	isIgnoredIn := func(fileBase string, file string, subtree bool) bool {
		absolute := nodeResolve(fileBase, file)
		for _, layer := range layers {
			if len(layer.config.Ignore) > 0 && layer.isIgnored(sharedcore.RelativeToBase(fileSystem, layer.directory, absolute), subtree) {
				return true
			}
		}
		return false
	}

	settings := &model.LoadwiseSettings{
		Performance:     config.Performance,
		Maintainability: config.Maintainability,
		Security:        config.Security,
		Accessibility:   config.Accessibility,
		Checkers:        config.Checkers,
		RuleOptions:     ruleOptions,
		MayEnableRule: func(ruleID string) bool {
			return !isRuleOffEverywhere(ruleID)
		},
		IsRuleEnabled: func(ruleID string, filename string) bool {
			resolved := nodeResolve(filename, "")
			return levelFor(ruleID, &resolved) != "off"
		},
		IsRuleEnabledByBase: func(ruleID string, fileBase string, file string) bool {
			resolved := nodeResolve(fileBase, file)
			return levelFor(ruleID, &resolved) != "off"
		},
		IsRuleOffEverywhere: isRuleOffEverywhere,
		// Drops ignored paths and "off" rules and tags the rest with their "warn" or "error" level.
		// fileBase is the folder the findings' file paths are relative to.
		Apply: func(findings []*rule.Finding, fileBase string) []*rule.Finding {
			remembered := rememberedVerdicts(fileBase)
			kept := []*rule.Finding{}
			for _, finding := range findings {
				file := finding.File()
				if file != "" && isIgnoredIn(fileBase, file, false) {
					continue
				}
				var absoluteFile *string
				if file != "" {
					resolved := nodeResolve(fileBase, file)
					absoluteFile = &resolved
				}
				level := levelFor(finding.RuleID(), absoluteFile)
				if level == "off" {
					continue
				}
				if level != "" {
					finding.Set("level", level)
				}
				// An agent's saved false-positive or intentional verdict for this unchanged line; analyzer reasons stay.
				if finding.String("contextualReason") == "" {
					if verdict := remembered(finding); verdict != "" {
						finding.Set("contextualReason", verdict)
					}
				}
				// An explicit "warn" or "error" opts the rule out of the hidden-by-default policy, and so does a factual
				// confirmation (an exact dependency advisory match or a provider token format); other reasons stay.
				// `showUnprovenRules` shows the rules evidence has not admitted yet, as before the strict default.
				hidingReason := ""
				if level != "warn" && level != "error" {
					hidingReason, _ = exposuremass.DefaultHidingReason(finding)
				}
				if hidingReason == exposuremass.UnprovenRuleReason && showUnprovenRules {
					hidingReason = ""
				}
				if finding.String("contextualReason") == "" && hidingReason != "" {
					finding.Set("contextualReason", hidingReason)
				}
				if finding.String("contextualReason") != "" {
					withdrawConfirmation(finding)
				}
				kept = append(kept, finding)
			}
			return kept
		},
		// A contextual finding never counts, even when --include-contextual lists it, unless the checker shows it
		// without that option. Of the rest, "warn" never counts, "error" always counts, and others count when
		// isContract allows them.
		ExitCount: func(findings []*rule.Finding, isContract func(finding *rule.Finding) bool, isShownWithoutContextual func(finding *rule.Finding) bool) int {
			count := 0
			for _, finding := range findings {
				if finding.String("contextualReason") != "" && (isShownWithoutContextual == nil || !isShownWithoutContextual(finding)) {
					continue
				}
				level := finding.String("level")
				if level == "warn" {
					continue
				}
				if level == "error" || isContract == nil || isContract(finding) {
					count++
				}
			}
			return count
		},
		WarningNote: func(findings []*rule.Finding) string {
			count := 0
			for _, finding := range findings {
				if finding.String("level") == "warn" {
					count++
				}
			}
			if count == 0 {
				return ""
			}
			return strconv.Itoa(count) + " finding(s) are warnings and do not affect the exit code."
		},
	}
	if loaded != nil {
		filename, directory := loaded.filename, loaded.directory
		settings.Filename = &filename
		settings.Directory = &directory
		settings.DeclarativeRules = loaded.declarativeRules
	}
	for _, layer := range layers {
		if len(layer.config.Ignore) > 0 {
			// Lets a checker leave ignored files out of its scan; nil when the config ignores nothing.
			settings.IsIgnored = isIgnoredIn
			break
		}
	}
	return settings
}

func knownRuleIds(rules []DeclarativeImportRule) *jskit.Set[string] {
	known := configuredRuleIds()
	for _, declarativeRule := range rules {
		known.Add(declarativeRule.RuleID)
	}
	return known
}

func unknownRuleIds(ignore []string, rules []DeclarativeImportRule) []string {
	if len(ignore) == 0 {
		return nil
	}
	known := knownRuleIds(rules)
	unknown := []string{}
	for _, ruleID := range ignore {
		if !known.Has(ruleID) {
			unknown = append(unknown, ruleID)
		}
	}
	return unknown
}

func unknownRuleIdMessage(unknown []string, rules []DeclarativeImportRule) string {
	return "Unknown rule id: " + strings.Join(unknown, ", ") + system.DidYouMean(unknown[0], knownRuleIds(rules).Values())
}

// LoadSourceSettings applies --ignore during reporting so explicit fix IDs can still name those findings. It validates
// against the same built-in and project rules as other commands. The TS throws; the error is the thrown Error.
func LoadSourceSettings(fileSystem vfs.FS, values SourceSettingsValues, directory string) (*model.LoadwiseSettings, error) {
	settings, err := loadSettings(fileSystem, loadSettingsOptions{directory: directory, explicit: values.LoadwiseConfig})
	if err != nil {
		return nil, err
	}
	unknown := unknownRuleIds(values.Ignore, settings.DeclarativeRules)
	if len(unknown) > 0 {
		return nil, errors.New("Unknown source rule: " + unknown[0])
	}
	return settings, nil
}

// loadSettingsOptions is the parameter object of loadSettings. ignore holds rule ids from the command line, which beat
// the config. configFlag is the flag that selects a config file, which differs between `check` and the single
// checkers; "" is the default `--loadwise-config`.
type loadSettingsOptions struct {
	directory  string
	explicit   *string
	ignore     []string
	configFlag string
}

// loadSettings is the one hook every checker calls.
func loadSettings(fileSystem vfs.FS, options loadSettingsOptions) (*model.LoadwiseSettings, error) {
	configFlag := options.configFlag
	if configFlag == "" {
		configFlag = "--loadwise-config"
	}
	loaded, err := loadConfig(fileSystem, loadConfigOptions{directory: options.directory, explicit: options.explicit})
	if err != nil {
		return nil, err
	}
	if options.explicit == nil {
		noteIgnoredJsoncConfig(fileSystem, jskit.NewSet[string](), options.directory, configFileName, jsoncConfigFileName, configFlag)
	}
	var declarativeRules []DeclarativeImportRule
	if loaded != nil {
		declarativeRules = loaded.declarativeRules
	}
	unknown := unknownRuleIds(options.ignore, declarativeRules)
	if len(unknown) > 0 {
		return nil, errors.New(unknownRuleIdMessage(unknown, declarativeRules))
	}
	return createSettings(fileSystem, loaded, options.ignore), nil
}
