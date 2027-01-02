package filesindex

// GitHub Actions checks for workflow files (.github/workflows/*.yml) and composite action metadata (action.yml):
// untrusted event text expanded into scripts, pull_request_target or workflow_run workflows that check out the pull
// request's code, and third-party actions on a mutable ref.

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

const (
	ruleScriptInjection     = "github-actions-script-injection"
	rulePullRequestCheckout = "github-actions-pull-request-target-checkout"
	ruleUnpinnedAction      = "github-actions-unpinned-action"
)

// ghaIndexAccess is an index such as `[0]` or `[*]`. The bound keeps an unclosed `[` from scanning to the end of the
// text from every `pages[` start, which made the search quadratic.
const ghaIndexAccess = `\[[^\]\n]{0,64}\]`

// ghaUntrustedFields are event fields that whoever opens the issue, pull request, comment or commit fully controls
// (GitHub Security Lab's list of untrusted input). Expressions are case-insensitive.
var ghaUntrustedFields = []string{
	`github\.event\.(?:issue|pull_request|discussion)\.(?:title|body)`,
	`github\.event\.(?:comment|review|review_comment)\.body`,
	`github\.event\.pages` + ghaIndexAccess + `\.page_name`,
	`github\.event\.commits` + ghaIndexAccess + `\.(?:message|(?:author|committer)\.(?:email|name))`,
	`github\.event\.head_commit\.(?:message|(?:author|committer)\.(?:email|name))`,
	`github\.event\.pull_request\.head\.(?:ref|label|repo\.(?:default_branch|description))`,
	`github\.event\.workflow_run\.(?:head_branch|display_title|head_repository\.(?:default_branch|description)|head_commit\.(?:message|(?:author|committer)\.(?:email|name)))`,
	`github\.head_ref`,
	// Serializing an object that holds those fields expands them too.
	`tojson\(\s*github(?:\.event(?:\.(?:issue|pull_request(?:\.head(?:\.repo)?)?|discussion|comment|review|review_comment|pages|commits(?:` + ghaIndexAccess + `)?|head_commit|workflow_run(?:\.(?:head_repository|head_commit))?))?)?\s*\)`,
}

// ghaUntrustedContext: a longer property name such as `github.head_ref_name` is a different, empty context.
var ghaUntrustedContext = func() *jsre.Regexp {
	wrapped := make([]string, len(ghaUntrustedFields))
	for index, field := range ghaUntrustedFields {
		wrapped[index] = `(?:` + field + `)(?![\w-])`
	}
	return jsre.MustCompile(strings.Join(wrapped, "|"), "gi")
}()

var (
	ghaWorkflowPath       = jsre.MustCompile(`(?:^|\/)\.github\/workflows\/[^/]+\.ya?ml$`, "i")
	ghaActionMetadataName = jsre.MustCompile(`(?:^|\/)action\.ya?ml$`, "i")
	// ghaExpression stops at the next `${{`, so an unterminated expression cannot make the scan quadratic. A `}}`
	// inside a string literal (`contains(x, '}}')`) does not end the expression. An escaped quote (`'it''s'`) reads
	// as two adjacent literals, which keeps the pattern unambiguous.
	ghaExpression     = jsre.MustCompile(`\$\{\{((?:'(?:[^'$]|\$(?!\{\{))*'|[^}$']|\}(?!\})|\$(?!\{\{))*)\}\}`, "g")
	ghaQuotedProperty = jsre.MustCompile(`\[\s*'([A-Za-z_][\w-]*)'\s*\]`, "g")
	ghaStringLiteral  = jsre.MustCompile(`'(?:[^']|'')*'`, "g")
	// ghaEnvironmentReference is not a property of another context, such as `matrix.env.NAME`.
	ghaEnvironmentReference = jsre.MustCompile(`(?<![.\w-])env\.([A-Za-z_][\w-]*)`, "gi")
	ghaPropertyTail         = jsre.MustCompile(`^(?:\.[\w-]+|\.\*|\[[^\]]*\])*`, "")
	ghaComparisonAfter      = jsre.MustCompile(`^\s*(?:==|!=|<=|>=|<|>)`, "")
	ghaComparisonBefore     = jsre.MustCompile(`(?:==|!=|<=|>=|<|>)\s*$`, "")
	ghaBooleanFunction      = jsre.MustCompile(`(?:contains|startswith|endswith)\s*$`, "i")
	ghaWordBefore           = jsre.MustCompile(`\w\s*$`, "")
	ghaPullRequestCode      = jsre.MustCompile(strings.Join([]string{
		`github\.event\.pull_request\.(?:head\.(?:sha|ref|repo\.(?:full_name|owner\.login)|user\.login)|merge_commit_sha)`,
		`github\.head_ref`,
		`refs\/pull\/`,
		`pull\/\$\{\{\s*github\.event\.(?:pull_request\.)?number\s*\}\}`,
		// The whole ref, so a branch such as `feature-pull/123/head-x` is not one.
		`(?<![\w./-])pull\/\d+\/(?:head|merge)(?![\w./-])`,
		`github\.event\.workflow_run\.(?:head_(?:sha|branch)|head_repository\.full_name)`,
	}, "|"), "i")
	// ghaTrustedCodeGuard: `if:` tests that limit a job or step to same-repository pull requests or to runs not
	// started by a pull request, where the checked-out code was pushed by someone with write access.
	ghaTrustedCodeGuard = jsre.MustCompile(strings.Join([]string{
		`github\.event\.(?:pull_request\.head\.repo|workflow_run\.head_repository)\.full_name\s*==\s*github\.repository\b`,
		`github\.repository\s*==\s*github\.event\.(?:pull_request\.head\.repo|workflow_run\.head_repository)\.full_name\b`,
		`github\.event\.pull_request\.head\.repo\.fork\s*==\s*false\b`,
		// Not when compared again: `!fork == false` means the run is a fork.
		`!\s*github\.event\.pull_request\.head\.repo\.fork\b(?!\s*[=!<>])`,
		`github\.event\.workflow_run\.event\s*==\s*'push'`,
		`github\.event_name\s*==\s*'(?!pull_request_target'|workflow_run')[\w-]+'`,
	}, "|"), "gi")
	ghaNegatedGroup      = jsre.MustCompile(`!\s*\(`, "")
	ghaNegationBefore    = jsre.MustCompile(`!\s*$`, "")
	ghaCommitSha         = jsre.MustCompile(`^[0-9a-f]{40}$`, "i")
	ghaVersionTag        = jsre.MustCompile(`^v?\d+(?:\.\d+)*$`, "i")
	ghaImageDigest       = jsre.MustCompile(`@sha256:[0-9a-f]{64}$`, "i")
	ghaDockerImage       = jsre.MustCompile(`^docker:\/\/`, "i")
	ghaTagPinnedWorkflow = jsre.MustCompile(`^slsa-framework\/slsa-github-generator\/\.github\/workflows\/`, "i")
)

// ghaLookBehind: operators and function names sit right before their operand; a bounded look-back keeps each check
// constant-time. ghaOperandReach is how far around a field the operand checks read, so many fields in one huge
// expression stay linear.
const (
	ghaLookBehind   = 32
	ghaOperandReach = 1024
)

const (
	trustedCodeReason = "An if: condition limits this checkout to same-repository or non-pull-request runs, whose code comes from someone with write access."
	firstPartyReason  = "GitHub-owned action on a release tag: only GitHub can move the tag. Pin the SHA to rule out a retagged release."
	// tagPinnedReason: the SLSA generator verifies its own tag and fails when called by SHA.
	tagPinnedReason = "The SLSA generator must be called by its release tag to verify its own provenance."
	notRunReason    = "GitHub runs only workflows in the repository root's .github/workflows; this file never executes."
	lockedReason    = "The ref is recorded with its commit SHA in .github/workflows/actions.lock, which `gh actions-lock --verify` checks."
	sameOwnerReason = "The action is maintained by the repository's own owner."
)

var (
	ghaPrivilegedTriggers = []string{"pull_request_target", "workflow_run"}
	ghaFirstPartyOwners   = map[string]bool{"actions": true, "github": true}
	// ghaTolerableErrors are parse errors that still leave a usable document tree.
	ghaTolerableErrors = map[yamlkit.ErrorCode]bool{
		yamlkit.CodeDuplicateKey:     true,
		yamlkit.CodeKeyOver1024Chars: true,
		yamlkit.CodeTagResolveFailed: true,
	}
)

// unknownWorkflowRepository: without a known repository the workflow is taken to run and nothing is locked or
// first-party.
func unknownWorkflowRepository() *model.WorkflowRepository {
	return &model.WorkflowRepository{RunsWorkflows: true, LockedRefs: jskit.NewSet[string]()}
}

func isWorkflowFile(file string) bool {
	return ghaWorkflowPath.Test(system.NormalizeSlashes(file))
}

func IsGithubActionsFile(file string) bool {
	return isWorkflowFile(file) || ghaActionMetadataName.Test(system.NormalizeSlashes(file))
}

// scalarText is `String(scalar.value)`.
func scalarText(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return jskit.NumberToString(typed)
	case string:
		return typed
	case []byte:
		parts := make([]string, len(typed))
		for index, unit := range typed {
			parts[index] = strconv.Itoa(int(unit))
		}
		return strings.Join(parts, ",")
	case yamlkit.MergeKey:
		return "Symbol(<<)"
	}
	return ""
}

func triggersOf(on any) []string {
	triggers := []string{}
	if scalar := yamlkit.AsScalar(on); scalar != nil {
		if value, isString := scalar.Value.(string); isString {
			return []string{value}
		}
	}
	if seq := yamlkit.AsSeq(on); seq != nil {
		for _, item := range seq.Items {
			if scalar := yamlkit.AsScalar(item); scalar != nil {
				triggers = append(triggers, scalarText(scalar.Value))
			}
		}
	}
	if m := yamlkit.AsMap(on); m != nil {
		for _, pair := range m.Items {
			if scalar := yamlkit.AsScalar(pair.Key); scalar != nil {
				triggers = append(triggers, scalarText(scalar.Value))
			}
		}
	}
	return triggers
}

// stringValue is the value of a scalar that holds a string, with false for any other node.
func stringValue(node any) (string, bool) {
	scalar := yamlkit.AsScalar(node)
	if scalar == nil {
		return "", false
	}
	value, isString := scalar.Value.(string)
	return value, isString
}

func stringNode(node any) *yamlkit.Scalar {
	if _, isString := stringValue(node); !isString {
		return nil
	}
	if scalar := yamlkit.AsScalar(node); scalar.HasRange {
		return scalar
	}
	return nil
}

// stringAt is a string value, and where to report it: an alias (`run: *script`, `uses: *action`) is reported at the
// alias, not at its anchor, which may sit in a value that is not checked, such as an `env:` entry.
type stringAt struct {
	scalar     *yamlkit.Scalar
	aliasAt    int
	hasAliasAt bool
}

func (at stringAt) value() string {
	return at.scalar.Value.(string)
}

func stringAtNode(node any, document *yamlkit.Document) (stringAt, bool) {
	alias := yamlkit.AsAlias(node)
	if alias == nil {
		scalar := stringNode(node)
		return stringAt{scalar: scalar}, scalar != nil
	}
	scalar := stringNode(alias.Resolve(document))
	if scalar == nil || !alias.HasRange {
		return stringAt{}, false
	}
	return stringAt{scalar: scalar, aliasAt: alias.Range[0], hasAliasAt: true}, true
}

func offsetOf(at stringAt) int {
	if at.hasAliasAt {
		return at.aliasAt
	}
	if at.scalar.HasRange {
		return at.scalar.Range[0]
	}
	return 0
}

// inputNode: action input names are case-insensitive (`Script`, `REF`).
func inputNode(inputs *yamlkit.Map, name string, document *yamlkit.Document) (stringAt, bool) {
	for _, pair := range inputs.Items {
		if key := yamlkit.AsScalar(pair.Key); key != nil && jskit.ToLowerCase(scalarText(key.Value)) == name {
			return stringAtNode(pair.Value, document)
		}
	}
	return stringAt{}, false
}

// stepInputs is a step's `with:` map, also when it is an alias (`with: *inputs`), which is where its inputs are then
// reported.
type stepInputs struct {
	inputs     *yamlkit.Map
	aliasAt    int
	hasAliasAt bool
}

func stepInputsOf(step *yamlkit.Map, document *yamlkit.Document) (stepInputs, bool) {
	node := step.Get("with", true)
	alias := yamlkit.AsAlias(node)
	if alias == nil {
		inputs := yamlkit.AsMap(node)
		return stepInputs{inputs: inputs}, inputs != nil
	}
	inputs := yamlkit.AsMap(alias.Resolve(document))
	if inputs == nil || !alias.HasRange {
		return stepInputs{}, false
	}
	return stepInputs{inputs: inputs, aliasAt: alias.Range[0], hasAliasAt: true}, true
}

// taintedVariable is an environment variable set from untrusted event text. A taintedEnvironment is keyed by the
// lower-cased name that case-insensitive `env.NAME` expressions use; the shell reads `$NAME` with its exact case.
type taintedVariable struct {
	name   string
	source string
}

type taintedEnvironment map[string]taintedVariable

// codeEnvironment holds the environment variable names (lower-cased) set to the pull request's ref, SHA or
// repository.
type codeEnvironment map[string]bool

type stepGroup struct {
	steps           []*yamlkit.Map
	environment     taintedEnvironment
	codeEnvironment codeEnvironment
	condition       string
	hasCondition    bool
}

// utf16Offsets converts the byte offsets of regular expression matches into UTF-16 offsets of text, in one pass
// while the offsets increase.
type utf16Offsets struct {
	text       string
	byteOffset int
	unitOffset int
}

func (offsets *utf16Offsets) at(byteOffset int) int {
	if byteOffset < offsets.byteOffset {
		offsets.byteOffset, offsets.unitOffset = 0, 0
	}
	offsets.unitOffset += jskit.Length(offsets.text[offsets.byteOffset:byteOffset])
	offsets.byteOffset = byteOffset
	return offsets.unitOffset
}

// unitSlice is `text.slice(start, end)` on the UTF-16 units of the text.
func unitSlice(units []uint16, start int, end int) string {
	start = max(0, min(start, len(units)))
	end = max(0, min(end, len(units)))
	if start >= end {
		return ""
	}
	return string(utf16.Decode(units[start:end]))
}

func replaceQuotedProperties(text string) string {
	return ghaQuotedProperty.Replace(text, func(match *jsre.Match) string { return "." + match.Groups[1] })
}

func pointsAtPullRequestCode(text string, code codeEnvironment) bool {
	normalized := replaceQuotedProperties(text)
	if ghaPullRequestCode.Test(normalized) {
		return true
	}
	for _, expression := range ghaExpression.All(normalized) {
		for _, reference := range ghaEnvironmentReference.All(expression.Groups[1]) {
			if code[jskit.ToLowerCase(reference.Groups[1])] {
				return true
			}
		}
	}
	return false
}

func codeEnvironmentOf(node any, inherited codeEnvironment) codeEnvironment {
	m := yamlkit.AsMap(node)
	if m == nil {
		return inherited
	}
	names := make(codeEnvironment, len(inherited))
	for name := range inherited {
		names[name] = true
	}
	for _, pair := range m.Items {
		key := yamlkit.AsScalar(pair.Key)
		if key == nil {
			continue
		}
		name := jskit.ToLowerCase(scalarText(key.Value))
		if value, isString := stringValue(pair.Value); isString && pointsAtPullRequestCode(value, inherited) {
			names[name] = true
		} else {
			delete(names, name)
		}
	}
	return names
}

// environmentOf: a narrower `env:` shadows the variables it redefines with a clean value.
func environmentOf(node any, inherited taintedEnvironment) taintedEnvironment {
	m := yamlkit.AsMap(node)
	if m == nil {
		return inherited
	}
	environment := make(taintedEnvironment, len(inherited))
	for name, variable := range inherited {
		environment[name] = variable
	}
	for _, pair := range m.Items {
		key := yamlkit.AsScalar(pair.Key)
		if key == nil {
			continue
		}
		name := scalarText(key.Value)
		source := ""
		if value, isString := stringValue(pair.Value); isString {
			source = untrustedSourceIn(value, inherited)
		}
		if source != "" {
			environment[jskit.ToLowerCase(name)] = taintedVariable{name: name, source: source}
		} else {
			delete(environment, jskit.ToLowerCase(name))
		}
	}
	return environment
}

func stepsOf(node any) []*yamlkit.Map {
	seq := yamlkit.AsSeq(node)
	if seq == nil {
		return nil
	}
	var steps []*yamlkit.Map
	for _, item := range seq.Items {
		if step := yamlkit.AsMap(item); step != nil {
			steps = append(steps, step)
		}
	}
	return steps
}

// stepGroups are the steps of every job in a workflow, or of a composite action's `runs`, with the env they inherit.
func stepGroups(root *yamlkit.Map) []stepGroup {
	workflowEnvironment := environmentOf(root.Get("env", true), taintedEnvironment{})
	workflowCodeEnvironment := codeEnvironmentOf(root.Get("env", true), codeEnvironment{})
	var groups []stepGroup
	if jobs := yamlkit.AsMap(root.Get("jobs", true)); jobs != nil {
		for _, pair := range jobs.Items {
			job := yamlkit.AsMap(pair.Value)
			if job == nil {
				continue
			}
			condition, hasCondition := conditionOf(job)
			groups = append(groups, stepGroup{
				steps:           stepsOf(job.Get("steps", true)),
				environment:     environmentOf(job.Get("env", true), workflowEnvironment),
				codeEnvironment: codeEnvironmentOf(job.Get("env", true), workflowCodeEnvironment),
				condition:       condition,
				hasCondition:    hasCondition,
			})
		}
	}
	if runs := yamlkit.AsMap(root.Get("runs", true)); runs != nil {
		groups = append(groups, stepGroup{
			steps:           stepsOf(runs.Get("steps", true)),
			environment:     taintedEnvironment{},
			codeEnvironment: codeEnvironment{},
		})
	}
	return groups
}

func conditionOf(node *yamlkit.Map) (string, bool) {
	condition := yamlkit.AsScalar(node.Get("if", true))
	if condition == nil {
		return "", false
	}
	return scalarText(condition.Value), true
}

// isTrustedCodeGuard: a guard only holds when nothing is ORed with it, no `!` inverts it, no comparison on either
// side tests it again, and it is not text inside a quoted string.
func isTrustedCodeGuard(condition string, present bool) bool {
	if !present || strings.Contains(condition, "||") || ghaNegatedGroup.Test(condition) {
		return false
	}
	units := utf16.Encode([]rune(condition))
	quoted := quotedPositions(condition, len(units))
	wrapped := wrappedPositions(units, quoted)
	offsets := &utf16Offsets{text: condition}
	for _, match := range ghaTrustedCodeGuard.All(condition) {
		index := offsets.at(match.Index)
		after := index + jskit.Length(match.Groups[0])
		before := unitSlice(units, index-ghaLookBehind, index)
		if !ghaNegationBefore.Test(before) &&
			!ghaComparisonBefore.Test(before) &&
			!quoted[index] &&
			!ghaComparisonAfter.Test(unitSlice(units, after, after+ghaOperandReach)) &&
			!wrapped[index] {
			return true
		}
	}
	return false
}

// quotedPositions are the positions strictly inside a string literal.
func quotedPositions(condition string, length int) []bool {
	quoted := make([]bool, length)
	offsets := &utf16Offsets{text: condition}
	for _, match := range ghaStringLiteral.All(condition) {
		index := offsets.at(match.Index)
		for position := index + 1; position < index+jskit.Length(match.Groups[0])-1; position++ {
			quoted[position] = true
		}
	}
	return quoted
}

// wrappedPositions are the positions inside parentheses that a function call (`contains(...)`) or a comparison
// (`(guard) == false`, `false == (guard)`) consumes: a guard there no longer decides the condition itself. The
// parentheses are matched once, so deep nesting stays linear, and parentheses inside a string literal are text.
func wrappedPositions(units []uint16, quoted []bool) []bool {
	parenthesis := func(position int) uint16 {
		if quoted[position] {
			return 0
		}
		return units[position]
	}
	closeOf := map[int]int{}
	var opens []int
	for position := range units {
		if parenthesis(position) == '(' {
			opens = append(opens, position)
		}
		if parenthesis(position) == ')' && len(opens) > 0 {
			closeOf[opens[len(opens)-1]] = position
			opens = opens[:len(opens)-1]
		}
	}
	wrapped := make([]bool, 0, len(units))
	var consumes []bool
	consumingDepth := 0
	for position := range units {
		wrapped = append(wrapped, consumingDepth > 0)
		if parenthesis(position) == '(' {
			closing, closed := closeOf[position]
			before := unitSlice(units, position-ghaLookBehind, position)
			consumed := ghaWordBefore.Test(before) ||
				ghaComparisonBefore.Test(before) ||
				!closed ||
				ghaComparisonAfter.Test(unitSlice(units, closing+1, closing+1+ghaOperandReach))
			consumes = append(consumes, consumed)
			if consumed {
				consumingDepth++
			}
		} else if parenthesis(position) == ')' && len(consumes) > 0 {
			last := consumes[len(consumes)-1]
			consumes = consumes[:len(consumes)-1]
			if last {
				consumingDepth--
			}
		}
	}
	return wrapped
}

// jobUses: a job-level `uses:` calls a reusable workflow; it is pinned the same way as a step action.
func jobUses(root *yamlkit.Map) []any {
	jobs := yamlkit.AsMap(root.Get("jobs", true))
	if jobs == nil {
		return nil
	}
	uses := make([]any, 0, len(jobs.Items))
	for _, pair := range jobs.Items {
		if job := yamlkit.AsMap(pair.Value); job != nil {
			uses = append(uses, job.Get("uses", true))
		} else {
			uses = append(uses, nil)
		}
	}
	return uses
}

func actionName(uses string) string {
	return jskit.ToLowerCase(strings.Split(uses, "@")[0])
}

func scriptNodes(step *yamlkit.Map, document *yamlkit.Document) []stringAt {
	if run, found := stringAtNode(step.Get("run", true), document); found {
		return []stringAt{run}
	}
	uses, hasUses := stringAtNode(step.Get("uses", true), document)
	withInputs, hasInputs := stepInputsOf(step, document)
	if !hasUses || actionName(uses.value()) != "actions/github-script" || !hasInputs {
		return nil
	}
	script, found := inputNode(withInputs.inputs, "script", document)
	if !found {
		return nil
	}
	if !script.hasAliasAt && withInputs.hasAliasAt {
		script.aliasAt, script.hasAliasAt = withInputs.aliasAt, true
	}
	return []stringAt{script}
}

// ghaReport is `(ruleId, offset, message, contextualReason?) => void`; "" stands for no reason. It returns the finding.
type ghaReport func(ruleID string, offset int, message string, contextualReason string) *rule.Finding

// ghaOutsiderEvents pairs the events anyone can raise with the repository's token with the fields that carry their
// text. `pull_request` is left out: a fork's run gets a read-only token and no secrets.
var ghaOutsiderEvents = []struct {
	trigger string
	fields  *jsre.Regexp
}{
	{"pull_request_target", jsre.MustCompile(`^github\.(?:head_ref$|event\.pull_request\.(?:title|body|head\.(?:ref|label))$)`, "i")},
	{"issues", jsre.MustCompile(`^github\.event\.issue\.(?:title|body)$`, "i")},
	{"issue_comment", jsre.MustCompile(`^github\.event\.(?:issue\.(?:title|body)|comment\.body)$`, "i")},
	{"discussion", jsre.MustCompile(`^github\.event\.discussion\.(?:title|body)$`, "i")},
	{"discussion_comment", jsre.MustCompile(`^github\.event\.(?:discussion\.(?:title|body)|comment\.body)$`, "i")},
}

var (
	// ghaAuthorGuard is an `if:` that may limit who reaches the step, itself or through an earlier job or step.
	ghaAuthorGuard = jsre.MustCompile(`author_association|github\.(?:triggering_)?actor|\.sender\.|\.user\.(?:login|id|type)|head\.repo|\.label|\b(?:needs|steps)\.`, "i")
	ghaEventTest   = jsre.MustCompile(`github\.event_name\b`, "i")
	// ghaMaintainerActivity are the activity types only someone with access to the repository can cause.
	ghaMaintainerActivity = jsre.MustCompile(`^(?:labeled|unlabeled|assigned|unassigned|milestoned|demilestoned|locked|unlocked|pinned|unpinned|transferred|answered|unanswered|category_changed|review_requested|review_request_removed|auto_merge_enabled|auto_merge_disabled|enqueued|dequeued)$`, "")
)

// outsiderTriggers are the events of a workflow that an outside account can raise itself.
func outsiderTriggers(on any, document *yamlkit.Document) []string {
	events := yamlkit.AsMap(on)
	if events == nil {
		return triggersOf(on)
	}
	return slices.DeleteFunc(triggersOf(on), func(trigger string) bool {
		settings := events.Get(trigger, true)
		if alias := yamlkit.AsAlias(settings); alias != nil {
			settings = alias.Resolve(document)
		}
		event := yamlkit.AsMap(settings)
		if event == nil {
			return false
		}
		// `types` is a list or one name, the two forms triggersOf reads.
		types := triggersOf(event.Get("types", true))
		return len(types) > 0 && !slices.ContainsFunc(types, func(activity string) bool { return !ghaMaintainerActivity.Test(activity) })
	})
}

// runsOnEvent: no condition on the event's name excludes this trigger.
func runsOnEvent(trigger string, conditions []string) bool {
	return !slices.ContainsFunc(conditions, func(condition string) bool {
		return ghaEventTest.Test(condition) && !strings.Contains(condition, "== '"+trigger+"'")
	})
}

// outsiderFieldTest reports whether an outside account chooses the text of a field in this workflow.
type outsiderFieldTest func(field string) bool

func outsiderFieldsOf(triggers []string, conditions ...string) outsiderFieldTest {
	guarded := slices.ContainsFunc(conditions, ghaAuthorGuard.Test)
	return func(field string) bool {
		return !guarded && slices.ContainsFunc(ghaOutsiderEvents, func(event struct {
			trigger string
			fields  *jsre.Regexp
		}) bool {
			return event.fields.Test(field) && slices.Contains(triggers, event.trigger) && runsOnEvent(event.trigger, conditions)
		})
	}
}

// ghaSource is the file text with its UTF-16 units, which the YAML ranges count, and its parsed document.
type ghaSource struct {
	text     string
	units    []uint16
	document *yamlkit.Document
}

// maskStringLiterals blanks string literal contents so quoted text is neither read as a context nor as an operator.
func maskStringLiterals(body string) string {
	return ghaStringLiteral.Replace(body, func(match *jsre.Match) string {
		return "'" + strings.Repeat(" ", jskit.Length(match.Groups[0])-2) + "'"
	})
}

// isBooleanOperand: `contains(x, 'a')` and `x == 'a'` expand to true or false, not to the text of x. start and end
// are UTF-16 offsets into body.
func isBooleanOperand(body []uint16, start int, end int) bool {
	rest := ghaPropertyTail.Replace(unitSlice(body, end, end+ghaOperandReach), func(*jsre.Match) string { return "" })
	if ghaComparisonAfter.Test(rest) || ghaComparisonBefore.Test(unitSlice(body, start-ghaLookBehind, start)) {
		return true
	}
	depth := 0
	for index := start - 1; index >= max(0, start-ghaOperandReach); index-- {
		switch {
		case body[index] == ')':
			depth++
		case body[index] == '(' && depth > 0:
			depth--
		case body[index] == '(' && ghaBooleanFunction.Test(unitSlice(body, index-ghaLookBehind, index)):
			return true
		}
	}
	return false
}

// untrustedText is a field of untrusted event text; source is "" when it is not read through a variable.
type untrustedText struct {
	field  string
	source string
}

func untrustedFieldIn(body string, environment taintedEnvironment) (untrustedText, bool) {
	masked := maskStringLiterals(replaceQuotedProperties(body))
	units := utf16.Encode([]rune(masked))
	offsets := &utf16Offsets{text: masked}
	for _, match := range ghaUntrustedContext.All(masked) {
		index := offsets.at(match.Index)
		if !isBooleanOperand(units, index, index+jskit.Length(match.Groups[0])) {
			return untrustedText{field: match.Groups[0]}, true
		}
	}
	offsets = &utf16Offsets{text: masked}
	for _, match := range ghaEnvironmentReference.All(masked) {
		index := offsets.at(match.Index)
		variable, tainted := environment[jskit.ToLowerCase(match.Groups[1])]
		if tainted && !isBooleanOperand(units, index, index+jskit.Length(match.Groups[0])) {
			return untrustedText{field: match.Groups[0], source: variable.source}, true
		}
	}
	return untrustedText{}, false
}

// untrustedSourceIn is the untrusted event text the first expression in `text` expands, "" when there is none.
func untrustedSourceIn(text string, environment taintedEnvironment) string {
	for _, match := range ghaExpression.All(text) {
		if found, ok := untrustedFieldIn(match.Groups[1], environment); ok {
			if found.source != "" {
				return found.source
			}
			return found.field
		}
	}
	return ""
}

func reportScriptInjections(step *yamlkit.Map, environment taintedEnvironment, source *ghaSource, outsider outsiderFieldTest, report ghaReport) {
	for _, node := range scriptNodes(step, source.document) {
		// Expressions sit on one source line, so the raw scalar text keeps their positions.
		if !node.scalar.HasRange {
			continue
		}
		start, end := node.scalar.Range[0], node.scalar.Range[1]
		scalarText := unitSlice(source.units, start, end)
		offsets := &utf16Offsets{text: scalarText}
		for _, match := range ghaExpression.All(scalarText) {
			found, ok := untrustedFieldIn(match.Groups[1], environment)
			if !ok {
				continue
			}
			origin := ""
			if found.source != "" {
				origin = " (set from `" + found.source + "`)"
			}
			offset := node.aliasAt
			if !node.hasAliasAt {
				offset = start + offsets.at(match.Index)
			}
			finding := report(
				ruleScriptInjection,
				offset,
				"`${{ "+found.field+" }}`"+origin+" is expanded into the script before it runs, so its author can inject commands. Pass it through `env:` and read the variable instead.",
				"",
			)
			field := found.field
			if found.source != "" {
				field = found.source
			}
			if outsider(field) && finding.String("contextualReason") == "" {
				finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.OutsiderTextInScript)
			}
		}
	}
	if len(environment) != 0 {
		reportEvaluatedVariables(step, environment, source, report)
	}
}

// `eval echo "$TITLE"` or `bash -c "$TITLE"` parses a variable's value as shell code, so passing event text through
// `env:` does not help when the script evaluates it. Both count only as a command (`echo eval "$TITLE"` prints), with
// every `eval` operand and the `sh -c` script read.
const (
	// ghaQuotedOnLine is a quoted string on one line, which runs to the line end when it is not closed there, so the
	// pattern cannot fail on a stray quote and retry at every later position.
	ghaQuotedOnLine = `'[^'\n]*(?:'|$)|"(?:[^"\\\n]|\\(?:[^\n]|$))*(?:"|$)`
	// ghaShellWord is a shell word; a backslash-newline is a continuation between words, not part of one.
	ghaShellWord = `(?:` + ghaQuotedOnLine + `|[^\s;&|'"\\]|\\[^\n])+`
	// ghaShellWithScriptFlag is a shell and its script flag, possibly combined with others (`-c`, `-lc`, `-ec`).
	ghaShellWithScriptFlag = `(?:[\w./-]*\/)?(?:ba|z|da|a)?sh[ \t]+-[A-Za-z]*c`
	// ghaCommandAssignments are `NAME=value` assignments before the command (`MODE=1 eval "$TITLE"`). The value stops
	// at every character that starts a command, so a scan from one command start never crosses into the next.
	ghaCommandAssignments = `(?:[A-Za-z_]\w*=[^\s;&|(){}\x60!]*[ \t]+)*`
	// ghaWordGap are blanks between words, including a backslash-newline continuation.
	ghaWordGap = `(?:[ \t]|\\\n)+`
	// ghaQuotedString is a quoted string anywhere in the text, running to the end when it is never closed.
	ghaQuotedString = `'[^']*(?:'|$)|"(?:[^"\\]|\\(?:[\s\S]|$))*(?:"|$)`
)

var (
	// ghaEvaluatedCommand: the command start is matched, not looked behind at, so a long run of blanks stays linear,
	// and a keyword needs a blank after it, so `do-do-do` is not read as one path after each `do`.
	ghaEvaluatedCommand = jsre.MustCompile(
		`((?:^|[;&|(){\x60!])[ \t]*|\b(?:then|do|else|if|while|until)[ \t]+)`+ghaCommandAssignments+`(?:eval(?:[ \t]+--)?((?:`+ghaWordGap+ghaShellWord+`)+)|`+ghaShellWithScriptFlag+ghaWordGap+`(`+ghaShellWord+`))`,
		"gm",
	)
	// ghaEvaluatorCommand is the start of a command whose quoted arguments are code rather than data.
	ghaEvaluatorCommand = jsre.MustCompile(
		`^[ \t]*(?:(?:then|do|else|if|while|until|!)[ \t]+)*`+ghaCommandAssignments+`(?:eval\b|`+ghaShellWithScriptFlag+`\b)`,
		"",
	)
	// ghaCommandSeparator is where a new command starts; ghaEvaluatedCommand accepts the same characters.
	ghaCommandSeparator = jsre.MustCompile(`[;&|\n(){\x60]`, "g")
	// ghaVariableReference is an escaped character (`\$TITLE` stays text) or a variable reference.
	ghaVariableReference = jsre.MustCompile(`\\[\s\S]|\$\{?([A-Za-z_]\w*)`, "g")
	ghaQuotedPart        = jsre.MustCompile(ghaQuotedString, "g")
	// ghaShellToken: quoted strings, an escaped character, a comment at the start of a word, and runs of other text,
	// so the script can be read as the shell does.
	ghaShellToken       = jsre.MustCompile(ghaQuotedString+`|\\(?:[\s\S]|$)|(?<!\S)#[^\n]*|[^'"#\\]+|[\s\S]`, "g")
	ghaLeadingVariable  = jsre.MustCompile(`^'\$\{?([A-Za-z_]\w*)`, "")
	ghaQuotedTokenStart = jsre.MustCompile(`^['"]`, "")
)

// blankExceptNewlines is `token.replaceAll(/[^\n]/g, ' ')`: one space per UTF-16 unit, so offsets stay UTF-16 exact.
func blankExceptNewlines(token string) string {
	var blanked strings.Builder
	for _, character := range token {
		switch {
		case character == '\n':
			blanked.WriteByte('\n')
		case character > 0xFFFF:
			blanked.WriteString("  ")
		default:
			blanked.WriteByte(' ')
		}
	}
	return blanked.String()
}

// executedShellText is the script with its comments and quoted data blanked, keeping offsets: only the quoted
// arguments of an `eval` or `sh -c` command are code. `echo 'x; eval "$TITLE"'` only prints.
func executedShellText(script string) string {
	var kept strings.Builder
	// Retain a bounded prefix for incomplete tokens and remember a recognized evaluator.
	commandHead := ""
	evaluates := false
	for _, match := range ghaShellToken.All(script) {
		token := match.Groups[0]
		isComment := strings.HasPrefix(token, "#")
		isQuoted := ghaQuotedTokenStart.Test(token)
		part := token
		if isComment || (isQuoted && !evaluates) {
			part = blankExceptNewlines(token)
		}
		kept.WriteString(part)
		var separators []*jsre.Match
		if !isQuoted && !strings.HasPrefix(token, "\\") {
			separators = ghaCommandSeparator.All(part)
		}
		command := commandHead + part
		if len(separators) > 0 {
			command = part[separators[len(separators)-1].Index+1:]
		}
		// Test the full token first, since leading shell assignments can be long.
		evaluates = (len(separators) == 0 && evaluates) || ghaEvaluatorCommand.Test(command)
		commandHead = jskit.Slice(jskit.TrimStart(command), 0, ghaLookBehind)
	}
	return kept.String()
}

// evaluatedVariables are the variables the shell expands into the evaluated code: all of them in unquoted or
// double-quoted text, and in single quotes only a leading one, which then runs as the command itself. An escaped
// `\$NAME` reaches the evaluated code as text, which expands it as data.
func evaluatedVariables(operands string) []string {
	code := jskit.TrimStart(operands)
	var names []string
	if leading := ghaLeadingVariable.Exec(code); leading != nil {
		names = append(names, leading.Groups[1])
	}
	expanded := ghaQuotedPart.Replace(code, func(part *jsre.Match) string {
		if strings.HasPrefix(part.Groups[0], "'") {
			return ""
		}
		return part.Groups[0]
	})
	for _, reference := range ghaVariableReference.All(expanded) {
		if name, ok := reference.Group(1); ok && name != "" {
			names = append(names, name)
		}
	}
	return names
}

// shellScriptOf: a quoted YAML `run:` is decoded first, since its quotes and escapes are YAML syntax; its findings are
// reported at the scalar. Plain and block scripts are read in place, so offsets stay exact.
func shellScriptOf(run *yamlkit.Scalar, source *ghaSource) (script string, offset int, hasOffset bool) {
	start, end := 0, 0
	if run.HasRange {
		start, end = run.Range[0], run.Range[1]
	}
	if run.Type == yamlkit.ScalarQuoteDouble || run.Type == yamlkit.ScalarQuoteSingle {
		return run.Value.(string), start, true
	}
	return unitSlice(source.units, start, end), 0, false
}

func reportEvaluatedVariables(step *yamlkit.Map, environment taintedEnvironment, source *ghaSource, report ghaReport) {
	run, found := stringAtNode(step.Get("run", true), source.document)
	if !found || !run.scalar.HasRange {
		return
	}
	script, offset, hasOffset := shellScriptOf(run.scalar, source)
	executed := executedShellText(script)
	offsets := &utf16Offsets{text: executed}
	for _, match := range ghaEvaluatedCommand.All(executed) {
		commandStart := match.Groups[1]
		operands, hasOperands := match.Group(2)
		if !hasOperands {
			operands = match.Groups[3]
		}
		for _, name := range evaluatedVariables(operands) {
			// Shell variable names are case-sensitive, unlike `env.NAME` in an expression.
			tainted, isTainted := environment[jskit.ToLowerCase(name)]
			if !isTainted || tainted.name != name {
				continue
			}
			var at int
			switch {
			case run.hasAliasAt:
				at = run.aliasAt
			case hasOffset:
				at = offset
			default:
				at = run.scalar.Range[0] + offsets.at(match.Index) + jskit.Length(commandStart)
			}
			report(
				ruleScriptInjection,
				at,
				"`$"+name+"` is set from `"+tainted.source+"` and the script evaluates it as shell code, so its author can inject commands. Use the variable as data instead of passing it to eval or sh -c.",
				"",
			)
			break
		}
	}
}

// checkoutContext: a privileged trigger runs with secrets and a write token, so checking out the pull request's own
// ref runs its code.
type checkoutContext struct {
	privilegedTrigger string
	jobCondition      string
	hasJobCondition   bool
	codeEnvironment   codeEnvironment
	document          *yamlkit.Document
}

func reportPullRequestCheckout(step *yamlkit.Map, context checkoutContext, report ghaReport) {
	uses, hasUses := stringAtNode(step.Get("uses", true), context.document)
	withInputs, hasInputs := stepInputsOf(step, context.document)
	if !hasUses || actionName(uses.value()) != "actions/checkout" || !hasInputs {
		return
	}
	var offsets []int
	for _, key := range []string{"ref", "repository"} {
		value, found := inputNode(withInputs.inputs, key, context.document)
		if !found || !pointsAtPullRequestCode(value.value(), context.codeEnvironment) {
			continue
		}
		if withInputs.hasAliasAt {
			offsets = append(offsets, withInputs.aliasAt)
		} else {
			offsets = append(offsets, offsetOf(value))
		}
	}
	if len(offsets) == 0 {
		return
	}
	reason := ""
	stepCondition, hasStepCondition := conditionOf(step)
	if isTrustedCodeGuard(context.jobCondition, context.hasJobCondition) || isTrustedCodeGuard(stepCondition, hasStepCondition) {
		reason = trustedCodeReason
	}
	report(
		rulePullRequestCheckout,
		slices.Min(offsets),
		"A "+context.privilegedTrigger+" workflow checks out the pull request's code, which then runs with this repository's secrets and write token. Check out the base ref, or move the build to a pull_request workflow.",
		reason,
	)
}

// reportUnpinnedUse: whoever controls a tag or branch can point it at new code that runs with the workflow's token
// and secrets.
func reportUnpinnedUse(uses string, offset int, report ghaReport, repository *model.WorkflowRepository) {
	if strings.HasPrefix(uses, "./") || strings.Contains(uses, "${{") {
		return
	}
	if ghaDockerImage.Test(uses) {
		if ghaImageDigest.Test(uses) {
			return
		}
		report(
			ruleUnpinnedAction,
			offset,
			`Docker image "`+uses+`" runs from a mutable tag, so whoever controls the image can change the code it runs. Pin it to an image digest (@sha256:...).`,
			"",
		)
		return
	}
	separator := strings.Index(uses, "@")
	if separator < 0 {
		return
	}
	name := uses[:separator]
	ref := uses[separator+1:]
	if ghaCommitSha.Test(ref) {
		return
	}
	owner := jskit.ToLowerCase(strings.Split(name, "/")[0])
	onTag := ghaVersionTag.Test(ref)
	kind := "Third-party action"
	if ghaFirstPartyOwners[owner] {
		kind = "GitHub-owned action"
	}
	refKind := "branch"
	if onTag {
		refKind = "tag"
	}
	reason := acceptedRefReason(uses, owner, onTag, repository)
	if reason == "" && onTag {
		reason = tagReason(name, owner)
	}
	report(
		ruleUnpinnedAction,
		offset,
		kind+` "`+uses+`" runs from the mutable `+refKind+` "`+ref+`", so whoever controls `+owner+" can change the code it runs. Pin it to a full commit SHA and keep the version in a comment.",
		reason,
	)
}

// acceptedRefReason: a ref the repository pins through its lock file, or a release tag of an action its own owner
// maintains. A branch moves with every push to it, so even the owner's own branch is a normal finding.
func acceptedRefReason(uses string, owner string, onTag bool, repository *model.WorkflowRepository) string {
	if repository.LockedRefs != nil && repository.LockedRefs.Has(uses) {
		return lockedReason
	}
	if onTag && repository.Owner != "" && repository.Owner == owner {
		return sameOwnerReason
	}
	return ""
}

// tagReason: release tags that are an accepted risk; a branch is always a normal finding.
func tagReason(name string, owner string) string {
	if ghaFirstPartyOwners[owner] {
		return firstPartyReason
	}
	if ghaTagPinnedWorkflow.Test(name) {
		return tagPinnedReason
	}
	return ""
}

func init() {
	rule.RegisterDirect(rule.Direct{
		Entry:   "checkGithubActions",
		Checker: "sec",
		Unit:    filesIndexUnit,
		Rules:   []string{ruleScriptInjection, rulePullRequestCheckout, ruleUnpinnedAction},
		Run:     replayCheckGithubActions,
	})
}

// recordedWorkflowRepository is a WorkflowRepository as the exporter records it, with the Set as `{"$set": [...]}`.
type recordedWorkflowRepository struct {
	RunsWorkflows *bool `json:"runsWorkflows"`
	LockedRefs    *struct {
		Values *[]string `json:"$set"`
	} `json:"lockedRefs"`
	Owner *string `json:"owner"`
}

func replayCheckGithubActions(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := DirectTargetText(call)
	if err != nil {
		return nil, err
	}
	file, err := directFileArgument(call)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	found, err := directArgument(call, "repository", &fields)
	if err != nil {
		return nil, err
	}
	if !found {
		return CheckGithubActions(file, text, nil), nil
	}
	for key := range fields {
		if key != "runsWorkflows" && key != "lockedRefs" && key != "owner" {
			return nil, rule.Unsupported("the repository argument of %s has the unknown field %q", call.Entry, key)
		}
	}
	var recorded recordedWorkflowRepository
	if _, err := directArgument(call, "repository", &recorded); err != nil {
		return nil, err
	}
	if recorded.RunsWorkflows == nil || recorded.LockedRefs == nil || recorded.LockedRefs.Values == nil {
		return nil, rule.Unsupported("the repository argument of %s lacks runsWorkflows or a recorded lockedRefs set", call.Entry)
	}
	repository := &model.WorkflowRepository{
		RunsWorkflows: *recorded.RunsWorkflows,
		LockedRefs:    jskit.NewSet(*recorded.LockedRefs.Values...),
	}
	if recorded.Owner != nil {
		repository.Owner = *recorded.Owner
	}
	return CheckGithubActions(file, text, repository), nil
}

// CheckGithubActions takes a nil repository to mean the unknown repository.
func CheckGithubActions(file string, text string, repository *model.WorkflowRepository) []model.FileFinding {
	if repository == nil {
		repository = unknownWorkflowRepository()
	}
	findings := []model.FileFinding{}
	if !IsGithubActionsFile(file) {
		return findings
	}
	lineCounter := &yamlkit.LineCounter{}
	options := yamlkit.NewOptions()
	options.LineCounter = lineCounter
	options.PrettyErrors = false
	// Read only the parse tree; custom tags are not expanded, and aliases are resolved only for `on:`, scripts,
	// `uses:` and action inputs.
	document := yamlkit.ParseDocument(text, options)
	for _, parseError := range document.Errors {
		if !ghaTolerableErrors[parseError.Code] {
			return findings
		}
	}
	root := yamlkit.AsMap(document.Contents)
	if root == nil {
		return findings
	}
	report := func(ruleID string, offset int, message string, ruleReason string) *rule.Finding {
		position := lineCounter.LinePos(offset)
		contextualReason := ruleReason
		if !repository.RunsWorkflows {
			contextualReason = notRunReason
		}
		finding := rule.EmptyFinding().
			Set("ruleId", ruleID).
			Set("line", position.Line).
			Set("column", position.Column).
			Set("message", message).
			SetIf(contextualReason != "", "contextualReason", contextualReason)
		findings = append(findings, finding)
		return finding
	}
	on := root.Get("on", true)
	if alias := yamlkit.AsAlias(on); alias != nil {
		on = alias.Resolve(document)
	}
	privilegedTrigger := ""
	for _, trigger := range triggersOf(on) {
		if trigger == ghaPrivilegedTriggers[0] || trigger == ghaPrivilegedTriggers[1] {
			privilegedTrigger = trigger
			break
		}
	}
	source := &ghaSource{text: text, units: utf16.Encode([]rune(text)), document: document}
	groups := stepGroups(root)
	outsiderEvents := outsiderTriggers(on, document)
	var usesNodes []any
	for _, group := range groups {
		for _, step := range group.steps {
			stepCondition, _ := conditionOf(step)
			outsider := outsiderFieldsOf(outsiderEvents, group.condition, stepCondition)
			reportScriptInjections(step, environmentOf(step.Get("env", true), group.environment), source, outsider, report)
			if privilegedTrigger == "" {
				continue
			}
			reportPullRequestCheckout(step, checkoutContext{
				privilegedTrigger: privilegedTrigger,
				jobCondition:      group.condition,
				hasJobCondition:   group.hasCondition,
				codeEnvironment:   codeEnvironmentOf(step.Get("env", true), group.codeEnvironment),
				document:          document,
			}, report)
		}
	}
	for _, group := range groups {
		for _, step := range group.steps {
			usesNodes = append(usesNodes, step.Get("uses", true))
		}
	}
	for _, node := range append(usesNodes, jobUses(root)...) {
		if uses, found := stringAtNode(node, document); found {
			reportUnpinnedUse(jskit.Trim(uses.value()), offsetOf(uses), report, repository)
		}
	}
	jskit.SortStable(findings, func(first, second model.FileFinding) int {
		if lineDifference := first.Line() - second.Line(); lineDifference != 0 {
			return lineDifference
		}
		return first.Column() - second.Column()
	})
	return findings
}
