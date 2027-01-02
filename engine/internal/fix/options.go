package fix

// The command line of `loadwise fix`: its arguments, target and options.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

var checkers = []text.Checker{
	{Name: "perf", Title: "Performance", JSONKey: "performance"},
	{Name: "rel", Title: "Reliability", JSONKey: "reliability"},
	{Name: "maint", Title: "Maintainability", JSONKey: "maintainability"},
	{Name: "sec", Title: "Security", JSONKey: "security"},
	{Name: "a11y", Title: "Accessibility", JSONKey: "accessibility"},
}

func checkerFor(selector string) *text.Checker {
	index := slices.IndexFunc(checkers, func(checker text.Checker) bool {
		return selector == checker.Name || selector == checker.JSONKey
	})
	if index < 0 {
		return nil
	}
	return &checkers[index]
}

var commandOptions = func() []lwconfig.Option {
	options := []lwconfig.Option{{Name: "help", Type: "boolean", Short: "h"}}
	for _, name := range []string{"staged", "uncommitted", "yes", "apply", "all", "unsafe-fixes", "interactive", "dry-run",
		"handoff", "review", "json", "all-findings", "include-contextual", "patch", "record-reversal", "comments",
		"no-comments", "no-format", "no-verify-types"} {
		options = append(options, lwconfig.Option{Name: name, Type: "boolean"})
	}
	for _, name := range []string{"config", "changed-since", "reverse", "polyglot-preview", "recipe"} {
		options = append(options, lwconfig.Option{Name: name, Type: "string"})
	}
	for _, name := range []string{"workspace", "rule", "id", "only"} {
		options = append(options, lwconfig.Option{Name: name, Type: "string", Multiple: true})
	}
	return options
}()

// values are the parsed options with the questions the command asks of them.
type values struct{ *lwconfig.ParsedArgs }

func (v values) on(name string) bool { return v.Booleans[name] }

func (v values) text(name string) (string, bool) {
	value, given := v.Strings[name]
	return value, given
}

func (v values) given(name string) bool {
	_, isText := v.Strings[name]
	return isText
}

func (v values) appliesAutomatic() bool { return v.on("apply") || v.on("yes") }

// list is a repeatable option whose entries may hold several comma-separated items; nil when it was not given.
func (v values) list(name string) []string {
	entries, given := v.Multiples[name]
	if !given {
		return nil
	}
	return splitLists(entries)
}

func splitLists(entries []string) []string {
	items := []string{}
	for _, entry := range entries {
		for item := range strings.SplitSeq(entry, ",") {
			items = append(items, jskit.Trim(item))
		}
	}
	return items
}

// command is a validated `loadwise fix` command line.
type command struct {
	// args are the arguments as they were given.
	args      []string
	scope     Scope
	scopeArgs []string
	// selected are the chosen checkers, nil for the project's own.
	selected []string
	// ids and rules keep the order they were given in; nil when not given.
	ids, rules   []string
	applyCommand string
	approval     Approval
	recipe       string

	interactive, dryRun, recordReversal, handoff, allFindings, requestReview, json, patch bool
	comments, format, verifyTypes                                                         bool
	uncommitted                                                                           bool
	pythonPreviewHash                                                                     string
}

var sourceHash = regexp.MustCompile(`^[\da-f]{64}$`)

func usage(message string) error { return fixwrite.UsageError(message) }

func validatePatchAndHandoff(v values, stdoutTTY bool) error {
	automatic := v.appliesAutomatic()
	switch {
	case v.given("polyglot-preview") && v.on("patch"):
		return usage("Choose either --patch or --polyglot-preview.")
	case v.on("patch") && (automatic || v.on("json") || v.on("handoff") || v.on("review")):
		return usage("--patch is read-only and prints only a Git patch. Use it without --apply, --yes, --json, --handoff, or --review.")
	case v.on("patch") && stdoutTTY:
		return usage("For --patch, redirect stdout to a file or pipe.")
	case !v.on("handoff"):
		return nil
	case automatic || v.on("all") || v.on("unsafe-fixes") || v.given("recipe"):
		return usage("--handoff is read-only. Use it separately from --apply, --yes, --all, --unsafe-fixes and --recipe.")
	case v.on("json"):
		return usage("--handoff prints Markdown. Use check --json for a read-only JSON report.")
	case v.on("review"):
		return usage("--review cannot be combined with --handoff.")
	case v.on("comments") || v.on("no-comments") || v.on("no-format"):
		return usage("--handoff cannot be combined with --comments, --no-comments or --no-format.")
	}
	return nil
}

func previewHash(v values, ids []string) (string, error) {
	hash, given := v.text("polyglot-preview")
	if !given {
		return "", nil
	}
	hash = strings.ToLower(hash)
	if !sourceHash.MatchString(hash) || len(ids) != 1 || ids[0] == "" {
		return "", usage("--polyglot-preview needs the saved SHA-256 source hash and one finding --id. Multiple edits may overlap.")
	}
	if v.appliesAutomatic() || v.on("all") || v.on("handoff") || v.on("review") || v.on("record-reversal") || v.given("recipe") {
		return "", usage("--polyglot-preview is read-only. It cannot use an apply or review-recording mode.")
	}
	return hash, nil
}

func namesOnlyCheckers(operand string) bool {
	return !slices.ContainsFunc(strings.Split(operand, ","), func(item string) bool { return checkerFor(jskit.Trim(item)) == nil })
}

// isDirectoryOperand is true for a folder. A path that is not one, and is not a word that may be meant as a checker, is
// a mistake.
func isDirectoryOperand(operand, cwd string) (bool, error) {
	if namesOnlyCheckers(operand) {
		return false, nil
	}
	info, err := observed.Stat(fixwrite.Resolve(cwd, operand))
	exists := err == nil
	if exists && info.IsDir() {
		return true, nil
	}
	if exists || filepath.IsAbs(operand) || strings.ContainsAny(operand, "/"+string(os.PathSeparator)) {
		reason := "does not exist"
		if exists {
			reason = "is not a directory"
		}
		return false, usage(`Project directory "` + operand + `" ` + reason + ".")
	}
	return false, nil
}

// target settles the folder, the checkers and the arguments that repeat the scope.
func (c *command) target(v values, cwd string) error {
	var directories, selectors []string
	for _, operand := range v.Positionals {
		isDirectory, err := isDirectoryOperand(operand, cwd)
		if err != nil {
			return err
		}
		if isDirectory {
			directories = append(directories, operand)
		} else {
			selectors = append(selectors, operand)
		}
	}
	if len(directories) > 1 {
		return usage("fix accepts at most one project directory.")
	}
	c.scope = Scope{Caller: cwd, Directory: fixwrite.Resolve(cwd, "."), Workspaces: v.Multiples["workspace"], Staged: v.on("staged")}
	if len(directories) == 1 {
		c.scope.Directory = fixwrite.Resolve(cwd, directories[0])
		if strings.HasPrefix(directories[0], "-") {
			directories[0] = "./" + directories[0]
		}
		c.scopeArgs = append(c.scopeArgs, directories[0])
	}
	if config, given := v.text("config"); given {
		c.scopeArgs = append(c.scopeArgs, text.OptionArguments("--config", config)...)
	}
	for _, selector := range c.scope.Workspaces {
		c.scopeArgs = append(c.scopeArgs, text.OptionArguments("--workspace", selector)...)
	}
	since, hasSince := v.text("changed-since")
	if v.on("uncommitted") {
		c.scopeArgs = append(c.scopeArgs, "--uncommitted")
		head := "HEAD"
		c.scope.Ref = &head
	} else if hasSince {
		c.scope.Ref = &since
	}
	if v.on("staged") {
		c.scopeArgs = append(c.scopeArgs, "--staged")
	}
	if hasSince {
		c.scopeArgs = append(c.scopeArgs, text.OptionArguments("--changed-since", since)...)
	}
	for _, selector := range splitLists(slices.Concat(v.Multiples["only"], selectors)) {
		checker := checkerFor(selector)
		if checker == nil {
			return usage(`Invalid checker "` + selector + `". Choose performance, reliability, maintainability, security, or accessibility.`)
		}
		if !slices.Contains(c.selected, checker.Name) {
			c.selected = append(c.selected, checker.Name)
		}
	}
	return nil
}

func validRules(rules []string) error {
	if slices.Contains(rules, "") {
		return usage("--rule must be a nonempty rule ID for each selection.")
	}
	for _, rule := range rules {
		if lwconfig.PillarOfRule(rule) == "" {
			return usage(`Unknown Loadwise rule "` + rule + `" in --rule.`)
		}
	}
	return nil
}

func distinct(items []string) []string {
	var kept []string
	for _, item := range items {
		if !slices.Contains(kept, item) {
			kept = append(kept, item)
		}
	}
	return kept
}

// applyCommandOf is the command that applies what a preview shows. The flags are taken out as they stand before "--":
// the parser refuses one as the value of another option, so what follows "--" stays verbatim.
func applyCommandOf(args []string, namesFixes bool) string {
	parts := []string{"npx", "loadwise", "fix"}
	if !namesFixes {
		parts = append(parts, "--apply")
	}
	options := true
	for _, argument := range args {
		options = options && argument != "--"
		switch {
		case options && slices.Contains([]string{"--apply", "--yes", "--dry-run"}, argument):
			continue
		case options && argument == "--include-contextual":
			// The launcher hands `--all-findings` on under its older name; the printed command uses the current one.
			argument = "--all-findings"
		}
		parts = append(parts, text.QuoteArgument(argument, runtime.GOOS == "windows"))
	}
	return strings.Join(parts, " ")
}

func newCommand(args []string, v values, cwd string, stdoutTTY bool) (*command, error) {
	if err := validatePatchAndHandoff(v, stdoutTTY); err != nil {
		return nil, err
	}
	ids := v.list("id")
	hash, err := previewHash(v, ids)
	if err != nil {
		return nil, err
	}
	recipe, hasRecipe := v.text("recipe")
	c := &command{ids: distinct(ids), pythonPreviewHash: hash, recipe: recipe, interactive: v.on("interactive"),
		recordReversal: v.on("record-reversal"), handoff: v.on("handoff"),
		allFindings: v.on("all-findings") || v.on("include-contextual"), requestReview: v.on("review"), json: v.on("json"),
		patch: v.on("patch"), comments: !v.on("no-comments"), format: !v.on("no-format"),
		verifyTypes: !v.on("no-verify-types"), uncommitted: v.on("uncommitted")}
	c.dryRun = c.patch || hash != "" || v.on("dry-run") ||
		!c.interactive && !v.appliesAutomatic() && !v.on("all") && ids == nil && !c.handoff
	switch {
	case ids != nil:
		c.approval = ApprovedEach
	case v.on("all") || v.on("unsafe-fixes"):
		c.approval = ApprovedReview
	}
	switch {
	case c.recordReversal && (c.dryRun || c.handoff):
		return nil, usage("--record-reversal requires an applied run with --apply, --all, or --id.")
	case c.requestReview && c.dryRun:
		return nil, usage("--review saves an applied fix report; add --apply, --all or --id, or use check --review for a read-only report.")
	case slices.Contains(ids, ""):
		return nil, usage("--id must be a nonempty finding ID for each selection.")
	case ids != nil && c.handoff:
		return nil, usage("--id cannot be combined with --handoff.")
	case hasRecipe && (!v.on("all") || jskit.Trim(recipe) == ""):
		return nil, usage("--recipe needs --all and a recipe name or local filename.")
	}
	if err := c.target(v, cwd); err != nil {
		return nil, err
	}
	if hash != "" && c.selected != nil && !slices.Equal(c.selected, []string{"maint"}) {
		return nil, usage("--polyglot-preview only supports the maintainability checker.")
	}
	rules := v.list("rule")
	if err := validRules(rules); err != nil {
		return nil, err
	}
	c.rules = distinct(rules)
	c.applyCommand = applyCommandOf(args, v.on("all") || ids != nil)
	return c, nil
}
