// Port of lib/security/files/azure-pipelines.ts.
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
	azurePipelinesPath             = jsre.MustCompile(`(?:^|\/)(?:azure-pipelines\.ya?ml|\.azure-pipelines\/[^/]+\.ya?ml)$`, "i")
	azureUntrustedMacro            = jsre.MustCompile(`\$\((Build\.SourceVersion(?:Message|Author)|Build\.SourceBranch(?:Name)?|System\.PullRequest\.SourceBranch(?:Name)?)\)`, "gi")
	azureExpression                = jsre.MustCompile(`\$\{\{((?:[^}$]|\}(?!\})|\$(?!\{\{))*)\}\}`, "g")
	azureUntrustedTemplateVariable = jsre.MustCompile(`^\s*variables\[\s*'(Build\.SourceBranch(?:Name)?)'\s*\]\s*$`, "i")
	azureScriptStepKeys            = []string{"script", "bash", "powershell", "pwsh"}
	azureScriptTaskInputs          = map[string][]string{
		"azurecli":        {"inlinescript"},
		"azurepowershell": {"inline"},
		"bash":            {"script"},
		"cmdline":         {"script"},
		"powershell":      {"script"},
		"pythonscript":    {"script"},
	}
)

// IsAzurePipelinesFile is isAzurePipelinesFile of azure-pipelines.ts.
func IsAzurePipelinesFile(file string) bool {
	return azurePipelinesPath.Test(system.NormalizeSlashes(file))
}

func azureTaskScripts(step *yamlkit.Map) []any {
	taskNode := secmisc.StringNode(step.Get("task", true))
	if taskNode == nil {
		return nil
	}
	taskVal, _ := taskNode.Value.(string)
	task := jskit.ToLowerCase(jskit.Trim(strings.Split(taskVal, "@")[0]))
	inputNames, ok := azureScriptTaskInputs[task]
	inputs := secmisc.MapNode(step.Get("inputs", true))
	if !ok || inputs == nil {
		return nil
	}
	var out []any
	for _, pair := range inputs.Items {
		keyStr := "undefined"
		if kn := secmisc.StringNode(pair.Key); kn != nil {
			keyStr, _ = kn.Value.(string)
		}
		lowerKey := jskit.ToLowerCase(keyStr)
		for _, want := range inputNames {
			if lowerKey == want {
				out = append(out, pair.Value)
				break
			}
		}
	}
	return out
}

func azureScriptsOf(step *yamlkit.Map) []any {
	if step.Has("task") {
		return azureTaskScripts(step)
	}
	out := make([]any, 0, len(azureScriptStepKeys))
	for _, key := range azureScriptStepKeys {
		out = append(out, step.Get(key, true))
	}
	return out
}

func reportAzure(reportAt secmisc.Report, offset int, variable string, form string) {
	reportAt(
		"azure-pipelines-script-injection",
		offset,
		fmt.Sprintf("`%s` pastes %s, text the commit or branch author controls, into the script before it runs, so the author can inject commands. Map it to an environment variable with `env:` and read that variable instead.", form, variable),
	)
}

func reportAzureScript(node any, text *secmisc.UnitText, reportAt secmisc.Report) {
	script := secmisc.StringNode(node)
	if script == nil || !script.HasRange {
		return
	}
	start, end := script.Range[0], script.Range[1]
	source := text.Slice(start, end)
	for _, m := range azureUntrustedMacro.All(source) {
		full, _ := m.Group(0)
		v, _ := m.Group(1)
		reportAzure(reportAt, text.UnitOffset(start, m.Index), v, full)
	}
	for _, m := range azureExpression.All(source) {
		full, _ := m.Group(0)
		inner, _ := m.Group(1)
		if variable := azureUntrustedTemplateVariable.Exec(inner); variable != nil {
			v, _ := variable.Group(1)
			reportAzure(reportAt, text.UnitOffset(start, m.Index), v, full)
		}
	}
}

// CheckAzurePipelines is checkAzurePipelines of azure-pipelines.ts.
func CheckAzurePipelines(file string, text string) []model.FileFinding {
	if !IsAzurePipelinesFile(file) {
		return nil
	}
	parsed := secmisc.ParseCiDocuments(text)
	if parsed == nil {
		return nil
	}
	source := secmisc.NewUnitText(text)
	for _, root := range parsed.Roots {
		for _, step := range secmisc.ListItemMaps(root) {
			for _, script := range azureScriptsOf(step) {
				reportAzureScript(script, source, parsed.Report)
			}
		}
	}
	return secmisc.SortFindings(*parsed.Findings)
}
