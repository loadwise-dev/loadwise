package agentreview

// Suggests a `security.models` entry when several false-positive verdicts for a rule the models cover go through the
// same project helper. The suggestion is only text for a person to review: nothing here writes a config.

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptosecrets"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

// traceSite is a place a false-positive verdict's trace passes through: an absolute file and a one-based line.
type traceSite struct {
	file string
	line int
}

type falsePositiveVerdict struct {
	ruleID string
	sites  []traceSite
}

// Verdicts through one helper needed before it is worth suggesting; fewer may be coincidence.
const minimumVerdicts = 3

// Sink kinds of the rules RuleSinkKinds leaves to the kind the rule traces under.
var tracedKindByRule = map[string]string{
	"command-injection":      "shell",
	"path-traversal":         "path",
	"ssrf-request-url":       "url",
	"reflected-xss-response": "html",
	"xpath-injection":        "xpath",
	"code-injection":         "code",
	"template-injection":     "template",
	"zip-slip-extraction":    "archive-path",
}

var sourceExtension = lazyregexp.MustCompile(`\.[cm]?[jt]sx?$`)

var moduleExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// modelFor is the models group that could cover a rule, with the sink kind a sanitizer would have to name.
func modelFor(ruleID string) (group, kind string, ok bool) {
	if covered, known := authcryptosecrets.CoveredRules.Get(ruleID); known {
		return string(covered.Group), "", true
	}
	if authcryptosecrets.RuleSinkKinds.Has(ruleID) {
		if declared, _ := authcryptosecrets.RuleSinkKinds.Get(ruleID); declared != nil {
			return "sanitizers", string(*declared), true
		}
		return "", "", false
	}
	kind = tracedKindByRule[ruleID]
	return "sanitizers", kind, kind != ""
}

func isFile(path string) bool {
	info, err := observed.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func projectModule(fromFile, specifier, projectRoot string) string {
	if !strings.HasPrefix(specifier, ".") {
		return ""
	}
	target := specifier
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(fromFile), specifier)
	}
	target = sourceExtension.ReplaceAllString(target, "")
	candidates := []string{target}
	for _, extension := range moduleExtensions {
		candidates = append(candidates, target+extension, filepath.Join(target, "index"+extension))
	}
	if !slices.ContainsFunc(candidates, isFile) {
		return ""
	}
	relative := relativePosix(projectRoot, target)
	relative = strings.ReplaceAll(relative, `\`, "/")
	if strings.HasPrefix(relative, "..") || filepath.IsAbs(relative) ||
		slices.Contains(strings.Split(relative, "/"), "node_modules") {
		return ""
	}
	return "./" + relative
}

type helperCall struct{ module, export string }

// projectHelper is the helper a call goes through, when it is imported from this project.
func projectHelper(call syntaxops.ImportedCall, fromFile, projectRoot string) (helperCall, bool) {
	namespaced := call.Exported == "*"
	exported := call.Exported
	if namespaced {
		exported = call.Member
	}
	if exported == "" {
		return helperCall{}, false
	}
	module := projectModule(fromFile, call.Module, projectRoot)
	// A named import called as `helper.method()` calls a method, not the helper.
	if module == "" || (call.Member != "") != namespaced {
		return helperCall{}, false
	}
	return helperCall{module, exported}, true
}

// helperCalls reads the helpers imported from this project that the code at each site calls.
func helperCalls(sites []traceSite, projectRoot string) (map[traceSite][]helperCall, error) {
	var files []string
	lines := map[string][]int{}
	for _, site := range sites {
		if _, seen := lines[site.file]; !seen {
			files = append(files, site.file)
		}
		if !slices.Contains(lines[site.file], site.line) {
			lines[site.file] = append(lines[site.file], site.line)
		}
	}
	found := map[traceSite][]helperCall{}
	for _, file := range files {
		raw, err := observed.ReadFile(file)
		if err != nil {
			continue
		}
		calls, err := syntaxops.ImportedCalls(file, system.DecodeUTF8(raw), lines[file])
		if err != nil {
			return nil, errors.New(err.Error())
		}
		for position, line := range lines[file] {
			recordHelpers(found, traceSite{file, line}, calls[position], projectRoot)
		}
	}
	return found, nil
}

func recordHelpers(found map[traceSite][]helperCall, site traceSite, calls []syntaxops.ImportedCall, projectRoot string) {
	for _, call := range calls {
		if helper, ok := projectHelper(call, site.file, projectRoot); ok {
			found[site] = append(found[site], helper)
		}
	}
}

// helpersAlong are the distinct helpers called at the sites, in the order first met.
func helpersAlong(sites []traceSite, helpersAt map[traceSite][]helperCall) []helperCall {
	var helpers []helperCall
	seen := map[string]int{}
	for _, site := range sites {
		for _, helper := range helpersAt[site] {
			key := helper.module + "#" + helper.export
			if at, known := seen[key]; known {
				helpers[at] = helper
				continue
			}
			seen[key] = len(helpers)
			helpers = append(helpers, helper)
		}
	}
	return helpers
}

type modelSuggestion struct {
	group, module, export string
	kinds, ruleIDs        []string
	verdicts              int
}

// entry is the object to paste into `security.models.<group>`.
func (suggestion *modelSuggestion) entry() *jsv.Object {
	entry := jsv.NewObject(
		jsv.Member{Key: "module", Value: suggestion.module},
		jsv.Member{Key: "export", Value: suggestion.export},
	)
	if len(suggestion.kinds) > 0 {
		entry.Set("kinds", jskit.AnyItems(suggestion.kinds))
	}
	return entry
}

func (suggestion *modelSuggestion) value() *jsv.Object {
	return jsv.NewObject(
		jsv.Member{Key: "group", Value: suggestion.group},
		jsv.Member{Key: "entry", Value: suggestion.entry()},
		jsv.Member{Key: "verdicts", Value: float64(suggestion.verdicts)},
		jsv.Member{Key: "ruleIds", Value: jskit.AnyItems(suggestion.ruleIDs)},
	)
}

// suggestModels is the entries to review, for helpers that at least minimumVerdicts false-positive verdicts go through.
func suggestModels(verdicts []falsePositiveVerdict, projectRoot string) ([]*modelSuggestion, error) {
	var modelled []falsePositiveVerdict
	var sites []traceSite
	for _, verdict := range verdicts {
		if _, _, ok := modelFor(verdict.ruleID); ok {
			modelled = append(modelled, verdict)
			sites = append(sites, verdict.sites...)
		}
	}
	// Too few to suggest anything, so no source needs reading.
	if len(modelled) < minimumVerdicts {
		return nil, nil
	}
	helpersAt, err := helperCalls(sites, projectRoot)
	if err != nil {
		return nil, err
	}
	var ordered []*modelSuggestion
	groups := map[[2]string]*modelSuggestion{}
	for _, verdict := range modelled {
		group, kind, _ := modelFor(verdict.ruleID)
		for _, helper := range helpersAlong(verdict.sites, helpersAt) {
			key := [2]string{group, helper.module + "#" + helper.export}
			found := groups[key]
			if found == nil {
				found = &modelSuggestion{group: group, module: helper.module, export: helper.export}
				groups[key] = found
				ordered = append(ordered, found)
			}
			found.verdicts++
			if !slices.Contains(found.ruleIDs, verdict.ruleID) {
				found.ruleIDs = append(found.ruleIDs, verdict.ruleID)
			}
			if kind != "" && !slices.Contains(found.kinds, kind) {
				found.kinds = append(found.kinds, kind)
			}
		}
	}
	ordered = slices.DeleteFunc(ordered, func(suggestion *modelSuggestion) bool { return suggestion.verdicts < minimumVerdicts })
	slices.SortStableFunc(ordered, func(left, right *modelSuggestion) int {
		if left.verdicts != right.verdicts {
			return right.verdicts - left.verdicts
		}
		return jskit.LocaleCompare(left.module, right.module)
	})
	return ordered, nil
}

func siteKey(ruleID string, site traceSite) string {
	return ruleID + "\x00" + fixhistory.Resolve(site.file) + "\x00" + strconv.Itoa(site.line)
}

// savedFalsePositives is the false-positive verdicts saved for project, each at its flagged line; extraSites adds
// known trace steps.
func savedFalsePositives(project string, extraSites map[string][]traceSite) []falsePositiveVerdict {
	root := fixhistory.FindProjectRoot(project)
	var verdicts []falsePositiveVerdict
	for _, saved := range listVerdicts(project, nil) {
		if saved.Status != "false-positive" || saved.Line == nil {
			continue
		}
		file := saved.RootFile
		if !filepath.IsAbs(file) {
			file = filepath.Join(root, file)
		}
		flagged := traceSite{fixhistory.Resolve(file), *saved.Line}
		sites := append([]traceSite{flagged}, extraSites[siteKey(saved.RuleID, flagged)]...)
		verdicts = append(verdicts, falsePositiveVerdict{saved.RuleID, sites})
	}
	return verdicts
}

// listVerdicts is the verdicts that hold findings back right now, of one rule when given, by rule and file.
func listVerdicts(project string, rule *string) []checkrun.SavedOutcome {
	var listed []checkrun.SavedOutcome
	for _, saved := range checkrun.ActiveVerdicts(project) {
		if rule == nil || saved.RuleID == *rule {
			listed = append(listed, saved)
		}
	}
	slices.SortStableFunc(listed, func(left, right checkrun.SavedOutcome) int {
		if order := jskit.LocaleCompare(left.RuleID, right.RuleID); order != 0 {
			return order
		}
		return jskit.LocaleCompare(left.RootFile, right.RootFile)
	})
	return listed
}

func formatSuggestions(suggestions []*modelSuggestion) []string {
	var lines []string
	for _, suggestion := range suggestions {
		lines = append(lines, "Suggested security.models entry (a suggestion to review; Loadwise never applies it): "+
			strconv.Itoa(suggestion.verdicts)+" false-positive verdicts for "+strings.Join(suggestion.ruleIDs, ", ")+
			" go through "+suggestion.export+" in "+suggestion.module+".")
		models := jsv.NewObject(jsv.Member{Key: "security", Value: jsv.NewObject(jsv.Member{Key: "models",
			Value: jsv.NewObject(jsv.Member{Key: suggestion.group, Value: []any{suggestion.entry()}})})})
		for line := range strings.SplitSeq(jsv.MustStringify(models, 2), "\n") {
			lines = append(lines, "  "+line)
		}
		lines = append(lines, "  Add it only if "+suggestion.export+
			" makes the value safe for every caller, then a covered finding becomes contextual instead of repeating.")
	}
	return lines
}
