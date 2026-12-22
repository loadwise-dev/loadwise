package lwconfig

import (
	"errors"
	"math"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// defaultLimitNames are the keys of defaultLimits (lib/maintainability/quality/limits.ts), in order.
var defaultLimitNames = []string{"largeModuleLines", "largeClassMembers", "longParameterCount"}

var defaultLimitValues = map[string]float64{"largeModuleLines": 600, "largeClassMembers": 30, "longParameterCount": 5}

// MaintainabilityParallelFrom is PARALLEL_FROM_FILES of lib/maintainability/scan.ts: from this many changed files on,
// a changed-lines run scans the whole project.
const MaintainabilityParallelFrom = 600

// MaintPolicy is the maintainability policy of a project: policyFromConfig of lib/maintainability/project.ts, with
// the sections kept as the engine payload writes them.
type MaintPolicy struct {
	Exclude    []string
	Boundaries []any
	Placement  []any
	DataAccess *rule.Object
	Limits     *rule.Object
}

func objectWithKeys(value any, allowed []string, name string) (*rule.Object, error) {
	object, isObject := asObject(value)
	if !isObject || slices.ContainsFunc(ownKeys(object), func(key string) bool { return !slices.Contains(allowed, key) }) {
		return nil, errors.New("Invalid " + name + ". Allowed keys: " + strings.Join(allowed, ", "))
	}
	return object, nil
}

// folderSlash is the slash that ends a folder name. A line break before it is not a name that one can end.
var folderSlash = regexp.MustCompile(`([^\n\r\x{2028}\x{2029}])/$`)

var absoluteName = regexp.MustCompile(`^(?:[A-Za-z]:|/)`)

// relativeName is relativeName of lib/maintainability/project.ts.
func relativeName(value any, allowRoot bool) (string, error) {
	text, isString := value.(string)
	if !isString || text == "" || strings.Contains(text, "\x00") {
		return "", errors.New("Expected a project-relative path.")
	}
	normalized := strings.TrimPrefix(strings.ReplaceAll(text, `\`, "/"), "./")
	normalized = folderSlash.ReplaceAllString(normalized, "$1")
	if allowRoot && normalized == "." {
		return ".", nil
	}
	if absoluteName.MatchString(normalized) || slices.ContainsFunc(strings.Split(normalized, "/"), func(part string) bool {
		return part == "" || part == "." || part == ".."
	}) {
		return "", errors.New("Expected a project-relative path: " + text)
	}
	return normalized, nil
}

// PolicyFromConfig is policyFromConfig of lib/maintainability/project.ts for the "maintainability" section (nil when
// absent).
func PolicyFromConfig(config any) (*MaintPolicy, error) {
	if config == nil {
		config = rule.NewObject()
	}
	section, err := objectWithKeys(config, []string{"exclude", "boundaries", "placement", "dataAccess", "limits"}, "maintainability config")
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"exclude", "boundaries", "placement"} {
		if _, isList := get(section, key).([]any); hasOwn(section, key) && !isList {
			return nil, errors.New(key + " must be an array.")
		}
	}
	policy := &MaintPolicy{Exclude: []string{}, Boundaries: []any{}, Placement: []any{}}
	excluded, _ := get(section, "exclude").([]any)
	for _, name := range excluded {
		relative, err := relativeName(name, false)
		if err != nil {
			return nil, err
		}
		policy.Exclude = append(policy.Exclude, relative)
	}
	boundaries, _ := get(section, "boundaries").([]any)
	for _, item := range boundaries {
		boundary, err := objectWithKeys(item, []string{"from", "disallow"}, "boundary")
		if err != nil {
			return nil, err
		}
		disallow, isList := get(boundary, "disallow").([]any)
		if !isList || len(disallow) == 0 {
			return nil, errors.New("A boundary needs disallow folders.")
		}
		from, err := relativeName(get(boundary, "from"), true)
		if err != nil {
			return nil, err
		}
		folders := []any{}
		for _, name := range disallow {
			folder, err := relativeName(name, true)
			if err != nil {
				return nil, err
			}
			folders = append(folders, folder)
		}
		policy.Boundaries = append(policy.Boundaries, rule.NewObject().Set("from", from).Set("disallow", folders))
	}
	placement, _ := get(section, "placement").([]any)
	for _, item := range placement {
		if _, err := objectWithKeys(item, []string{"suffix", "under"}, "placement rule"); err != nil {
			return nil, err
		}
	}
	if err := checkPlacement(placement); err != nil {
		return nil, err
	}
	for _, item := range placement {
		policy.Placement = append(policy.Placement, ordered(item))
	}
	if hasOwn(section, "dataAccess") {
		if policy.DataAccess, err = validateDataAccess(get(section, "dataAccess")); err != nil {
			return nil, err
		}
	}
	policy.Limits, err = validateLimits(section)
	return policy, err
}

var placementSuffixCharacters = regexp.MustCompile(`[/\\\x00]`)

var placementAbsolute = regexp.MustCompile(`(?i)^[a-z]:|^[/\\]`)

// checkPlacement is the validation of checkPlacement in lib/maintainability/architecture/layout.ts.
func checkPlacement(rules []any) error {
	suffixes := map[string]bool{}
	for index, item := range rules {
		label := "placement[" + strconv.Itoa(index) + "]"
		placementRule, _ := asObject(item)
		suffix, isString := get(placementRule, "suffix").(string)
		if !isString || jsTrim(suffix) == "" || placementSuffixCharacters.MatchString(suffix) {
			return errors.New(label + ".suffix must be a nonempty filename suffix.")
		}
		if suffixes[suffix] {
			return errors.New(label + " duplicates placement suffix " + suffix + ".")
		}
		suffixes[suffix] = true
		under, isList := get(placementRule, "under").([]any)
		if !isList || len(under) == 0 {
			return errors.New(label + ".under must list one or more project folders.")
		}
		for _, folder := range under {
			if err := placementPath(folder, label+".under"); err != nil {
				return err
			}
		}
	}
	return nil
}

func placementPath(value any, label string) error {
	text, isString := value.(string)
	if !isString || jsTrim(text) == "" || placementAbsolute.MatchString(text) || strings.Contains(text, "\x00") {
		return errors.New(label + " must be a project-relative path.")
	}
	normalized := strings.TrimSuffix(path.Clean(strings.ReplaceAll(text, `\`, "/")), "/")
	if normalized == ".." || strings.HasPrefix(normalized, "../") {
		return errors.New(label + " points outside the project.")
	}
	return nil
}

var (
	invalidDataAccessPath = regexp.MustCompile(`[\x00-\x1f*?]`)
	dataAccessModuleName  = regexp.MustCompile(`^(?:node:|#|@(?:[\w-][\w.-]*)?/)?[\w-][\w.-]*(?:/[\w-][\w.-]*)*$`)
)

// validateDataAccess is validateDataAccess of lib/maintainability/architecture/data-access.ts, with its module set
// written as the array the engine payload carries.
func validateDataAccess(raw any) (*rule.Object, error) {
	section, isObject := asObject(raw)
	if !isObject || slices.ContainsFunc(ownKeys(section), func(key string) bool {
		return key != "modules" && key != "allowIn" && key != "typescriptExecution"
	}) {
		return nil, errors.New("dataAccess accepts modules, allowIn and typescriptExecution.")
	}
	execution, present := section.Get("typescriptExecution")
	if present && execution != "emit" && execution != "node" {
		return nil, errors.New("dataAccess.typescriptExecution must be emit or node.")
	}
	if !present {
		execution = "emit"
	}
	literals := func(key string) ([]string, error) {
		values, isList := get(section, key).([]any)
		valid := hasOwn(section, key) && isList && len(values) > 0
		var unique []string
		for _, value := range values {
			text, isString := value.(string)
			valid = valid && isString && jsTrim(text) != "" && text == jsTrim(text) && !invalidDataAccessPath.MatchString(text)
			if valid && !slices.Contains(unique, text) {
				unique = append(unique, text)
			}
		}
		if !valid {
			return nil, errors.New("dataAccess." + key + " requires nonempty literal names or paths.")
		}
		return unique, nil
	}
	withinProject := func(value string) (string, error) {
		if strings.Contains(value, ":") {
			return "", errors.New("dataAccess paths must be relative paths inside the project.")
		}
		return relativeName(value, false)
	}
	names, err := literals("modules")
	if err != nil {
		return nil, err
	}
	modules, localPaths, allowedPaths := []any{}, []any{}, []any{}
	for _, name := range names {
		switch {
		case len(name) >= 2 && name[:2] == "./":
			local, err := withinProject(name)
			if err != nil {
				return nil, err
			}
			localPaths = append(localPaths, local)
		case dataAccessModuleName.MatchString(name):
			if !slices.Contains(modules, any(name)) {
				modules = append(modules, name)
			}
		default:
			return nil, errors.New("dataAccess.modules requires a package name, module alias or ./project/path.")
		}
	}
	allowIn, err := literals("allowIn")
	if err != nil {
		return nil, err
	}
	for _, folder := range allowIn {
		allowed, err := withinProject(folder)
		if err != nil {
			return nil, err
		}
		allowedPaths = append(allowedPaths, allowed)
	}
	return rule.NewObject().
		Set("modules", modules).
		Set("localPaths", localPaths).
		Set("allowedPaths", allowedPaths).
		Set("typescriptExecution", execution), nil
}

// validateLimits is validateLimits of lib/maintainability/project.ts: the defaults merged with the section's limits.
func validateLimits(section *rule.Object) (*rule.Object, error) {
	limits := any(rule.NewObject())
	if value, present := section.Get("limits"); present {
		limits = value
	}
	object, err := objectWithKeys(limits, defaultLimitNames, "limits")
	if err != nil {
		return nil, err
	}
	merged := rule.NewObject()
	for _, name := range defaultLimitNames {
		merged.Set(name, defaultLimitValues[name])
	}
	for _, name := range ownKeys(object) {
		value, isNumber := get(object, name).(float64)
		if !isNumber || value != math.Trunc(value) || math.Abs(value) > 1<<53-1 || value < 1 {
			return nil, errors.New("Limit " + name + " must be a positive integer.")
		}
		merged.Set(name, value)
	}
	return merged, nil
}

// MaintPayloadInput is what the maintainability child reads besides its settings when it sends a scan to the engine
// (scanInGo of lib/maintainability/engine-scan.ts). File names are project-relative with forward slashes.
type MaintPayloadInput struct {
	Settings *Settings
	// Root is the scanned project folder.
	Root string
	// JSFiles are the scanned JavaScript and TypeScript sources the limits are computed for.
	JSFiles []string
	// Ignored and IgnoredSubtrees are the files and folders the config's "ignore" left out of the inventory.
	Ignored, IgnoredSubtrees []string
	// Inventory lists every scanned file; InScope (workspace folders) is answered for each.
	Inventory []string
	// WorkspaceFolders are the --workspace folders, project-relative; nil without --workspace.
	WorkspaceFolders []string
	// ChangedFiles are the files of a changed-lines run; nil for a full scan.
	ChangedFiles []string
	// InventorySkips is true when listing the inventory skipped an unreadable entry.
	InventorySkips bool
	// Preview is the CLI's previewIdentifiers: no --fix, --fix-selection, --write-baseline or --ignore.
	Preview bool
}

// MaintPayload is the policy and options of the maintainability engine request as JSON.stringify writes them.
func MaintPayload(input MaintPayloadInput) (policy, options *rule.Object, err error) {
	settings := input.Settings
	parsed, err := PolicyFromConfig(settings.Maintainability)
	if err != nil {
		return nil, nil, err
	}
	exclude := jskit.AnyItems(parsed.Exclude)
	policy = rule.NewObject().
		Set("exclude", exclude).
		Set("boundaries", parsed.Boundaries).
		Set("placement", parsed.Placement).
		Set("limits", parsed.Limits)
	if settings.DeclarativeRules != nil {
		rules := []any{}
		for _, declarative := range settings.DeclarativeRules {
			object := rule.NewObject().Set("ruleId", declarative.RuleID).Set("module", declarative.Module)
			object.Set("message", declarative.Message).Set("level", declarative.Level)
			rules = append(rules, object)
		}
		policy.Set("declarativeRules", rules)
	}
	if parsed.DataAccess != nil {
		policy.Set("dataAccess", parsed.DataAccess)
	}
	if settings.Filename != "" {
		limits := rule.NewObject()
		for _, file := range input.JSFiles {
			limits.Set(file, configuredLimits(settings, input.Root, parsed.Limits, file))
		}
		policy.Set("limitsFor", ordered(limits))
	}
	if settings.HasIgnore() {
		policy.Set("ignored", trueSet(input.Ignored))
		policy.Set("ignoredSubtrees", trueSet(input.IgnoredSubtrees))
	}

	changed := input.ChangedFiles != nil && len(input.ChangedFiles) < MaintainabilityParallelFrom
	inScope := input.WorkspaceFolders != nil
	reusable := !changed && !inScope && len(parsed.Exclude) == 0 && !settings.HasIgnore() && !input.InventorySkips
	options = rule.NewObject().Set("indexIdentifiers", true)
	if input.Preview && reusable {
		options.Set("previewIdentifiers", true)
	}
	if changed {
		enabled := rule.NewObject()
		for _, ruleID := range registry().MaintainabilityChangedModeRules {
			enabled.Set(ruleID, settings.MayEnableRule(ruleID))
		}
		options.Set("mayEnableRule", enabled)
	}
	if inScope {
		scope := rule.NewObject()
		for _, file := range input.Inventory {
			scope.Set(file, slices.ContainsFunc(input.WorkspaceFolders, func(folder string) bool {
				return strings.HasPrefix(file, folder+"/")
			}))
		}
		options.Set("inScope", ordered(scope))
	}
	return policy, options, nil
}

func trueSet(files []string) *rule.Object {
	set := rule.NewObject()
	for _, file := range files {
		set.Set(file, true)
	}
	return ordered(set).(*rule.Object)
}

// configuredLimits is configuredLimits of lib/maintainability/quality/limits.ts for one file.
func configuredLimits(settings *Settings, root string, legacy *rule.Object, file string) *rule.Object {
	base := filepath.Dir(settings.Filename)
	relative, err := filepath.Rel(base, resolvePath(root, file))
	if err != nil {
		relative = file
	}
	relative = filepath.ToSlash(relative)
	option := func(ruleID, key string) (float64, bool) {
		options := settings.RuleOptions(ruleID, relative)
		if options == nil {
			return 0, false
		}
		value, isNumber := get(options, key).(float64)
		return value, isNumber
	}
	limits := rule.NewObject()
	if options := settings.RuleOptions("stray-console", relative); options != nil {
		if methods, isList := get(options, "allowedMethods").([]any); isList {
			limits.Set("allowedConsoleMethods", ordered(methods))
		}
	}
	for _, limit := range []struct{ name, ruleID, key string }{
		{"largeModuleLines", "large-module", "maxLines"},
		{"largeClassMembers", "large-class", "maxMethods"},
		{"longParameterCount", "long-parameter-list", "maxParams"},
	} {
		if value, found := option(limit.ruleID, limit.key); found {
			limits.Set(limit.name, value)
		} else {
			limits.Set(limit.name, get(legacy, limit.name))
		}
	}
	for _, limit := range []struct{ name, ruleID, key string }{
		{"maxClassLines", "large-class", "maxLines"},
		{"maxDepth", "deep-control-flow", "maxDepth"},
		{"maxComplexity", "high-branch-complexity", "maxComplexity"},
		{"minDuplicateNodes", "duplicate-implementation", "minNodes"},
	} {
		if value, found := option(limit.ruleID, limit.key); found {
			limits.Set(limit.name, value)
		}
	}
	return limits
}
