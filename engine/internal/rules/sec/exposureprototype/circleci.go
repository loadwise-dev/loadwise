package exposureprototype

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

var (
	circleciPath          = jsre.MustCompile(`(?:^|\/)\.circleci\/config\.ya?ml$`, "i")
	circlePipelineValue   = jsre.MustCompile(`<<\s*(pipeline\.(?:git\.(?:branch|commit\.(?:subject|body|author\.(?:name|email)))|trigger_parameters\.(?:github_app|gitlab)\.(?:branch|commit_message|commit_title|commit_author_name|commit_author_email)))\s*>>`, "g")
	circleUntrustedVar    = jsre.MustCompile(`\$\{?(CIRCLE_BRANCH)(?!\w)`, "g")
	circleFirstPartyNS    = "circleci"
	circleConditionFields = []string{"when", "unless"}
)

func IsCircleciFile(file string) bool {
	return circleciPath.Test(system.NormalizeSlashes(file))
}

// circleStepCommand is the script of `run: <script>` or `run: {command: <script>}`.
func circleStepCommand(step *yamlkit.Map) *yamlkit.Scalar {
	run := step.Get("run", true)
	if command := secmisc.StringNode(run); command != nil {
		return command
	}
	runMap := secmisc.MapNode(run)
	if runMap == nil {
		return nil
	}
	return secmisc.StringNode(runMap.Get("command", true))
}

// appendConditionalSteps queues the steps nested in the step's conditions.
func appendConditionalSteps(pending []any, step *yamlkit.Map) []any {
	for _, cond := range circleConditionFields {
		if cm := secmisc.MapNode(step.Get(cond, true)); cm != nil {
			pending = append(pending, cm.Get("steps", true))
		}
	}
	return pending
}

func circleRunCommands(root *yamlkit.Map) []*yamlkit.Scalar {
	var pending []any
	for _, owner := range append(secmisc.MapValues(root.Get("jobs", true)), secmisc.MapValues(root.Get("commands", true))...) {
		if m := secmisc.MapNode(owner); m != nil {
			pending = append(pending, m.Get("steps", true))
		}
	}
	var commands []*yamlkit.Scalar
	for len(pending) > 0 {
		steps := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		seq := yamlkit.AsSeq(steps)
		if seq == nil {
			continue
		}
		for _, item := range seq.Items {
			step := secmisc.MapNode(item)
			if step == nil {
				continue
			}
			if command := circleStepCommand(step); command != nil {
				commands = append(commands, command)
			}
			pending = appendConditionalSteps(pending, step)
		}
	}
	return commands
}

func reportCirclePipelineValues(command *yamlkit.Scalar, text *secmisc.UnitText, report secmisc.Report) {
	if !command.HasRange {
		return
	}
	start, end := command.Range[0], command.Range[1]
	source := text.Slice(start, end)
	for _, m := range circlePipelineValue.All(source) {
		full, _ := m.Group(0)
		expr, _ := m.Group(1)
		report(
			"circleci-script-injection",
			text.UnitOffset(start, m.Index),
			fmt.Sprintf("`%s` pastes %s, text the commit or branch author controls, into the command before it runs, so the author can inject commands. Set it under `environment:` and read the variable instead.", full, expr),
		)
	}
}

func reportCircleOrbs(node any, report secmisc.Report) {
	for _, value := range secmisc.MapValues(node) {
		orb := secmisc.StringNode(value)
		if orb == nil || !orb.HasRange {
			continue
		}
		trimmed := jskit.Trim(orb.Value.(string))
		// `const [name, version = ''] = ...split('@')`: the version ends at a second `@`.
		parts := strings.Split(trimmed, "@")
		name := parts[0]
		version := ""
		if len(parts) > 1 {
			version = parts[1]
		}
		namespace := jskit.ToLowerCase(strings.Split(name, "/")[0])
		if namespace == circleFirstPartyNS || (version != "volatile" && !strings.HasPrefix(version, "dev:")) {
			continue
		}
		report(
			"circleci-unpinned-orb",
			orb.Range[0],
			fmt.Sprintf(`Orb "%s" uses the moving version "%s", so whoever publishes %s orbs can change the steps that run with this project's secrets. Pin a full released version such as @1.2.3.`, trimmed, version, namespace),
		)
	}
}

func reportCircleImages(root *yamlkit.Map, report secmisc.Report) {
	owners := append(secmisc.MapValues(root.Get("jobs", true)), secmisc.MapValues(root.Get("executors", true))...)
	for _, owner := range owners {
		m := secmisc.MapNode(owner)
		if m == nil {
			continue
		}
		docker := yamlkit.AsSeq(m.Get("docker", true))
		if docker == nil {
			continue
		}
		for _, item := range docker.Items {
			if im := secmisc.MapNode(item); im != nil {
				secmisc.ReportMutableImage(im.Get("image", true), "circleci-unpinned-image", "Docker executor", report)
			}
		}
	}
}

func CheckCircleci(file string, text string) []model.FileFinding {
	if !IsCircleciFile(file) {
		return nil
	}
	parsed := secmisc.ParseCiDocuments(text)
	if parsed == nil {
		return nil
	}
	source := secmisc.NewUnitText(text)
	for _, root := range parsed.Roots {
		commands := circleRunCommands(root)
		for _, command := range commands {
			reportCirclePipelineValues(command, source, parsed.Report)
		}
		secmisc.ReportShellInjectionsIn(commands, source, circleUntrustedVar, "circleci-script-injection", parsed.Report)
		reportCircleOrbs(root.Get("orbs", true), parsed.Report)
		reportCircleImages(root, parsed.Report)
	}
	return secmisc.SortFindings(*parsed.Findings)
}
