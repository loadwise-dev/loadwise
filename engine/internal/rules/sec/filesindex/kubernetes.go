// Port of lib/security/files/kubernetes.ts.
package filesindex

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// KubernetesRule is kubernetesRule of kubernetes.ts.
const KubernetesRule = "kubernetes-privileged-container"

// KubernetesResult is the `{ findings, coverageNote? }` result of checkKubernetes.
type KubernetesResult struct {
	Findings []model.FileFinding
	// CoverageNote is "" when undefined.
	CoverageNote string
}

type workloadDefinition struct {
	versions []string
	path     []string
}

var (
	podTemplate  = []string{"spec", "template", "spec"}
	appsVersions = []string{"apps/v1", "apps/v1beta2", "extensions/v1beta1"}
	// workloadKinds is Object.keys(workloadPath), in its order.
	workloadKinds = []string{"Pod", "ReplicationController", "Deployment", "ReplicaSet", "DaemonSet", "StatefulSet", "Job", "CronJob"}
	workloadPath  = map[string]workloadDefinition{
		"Pod":                   {versions: []string{"v1"}, path: []string{"spec"}},
		"ReplicationController": {versions: []string{"v1"}, path: podTemplate},
		"Deployment":            {versions: append(slices.Clone(appsVersions), "apps/v1beta1"), path: podTemplate},
		"ReplicaSet":            {versions: append(slices.Clone(appsVersions), "apps/v1beta1"), path: podTemplate},
		"DaemonSet":             {versions: appsVersions, path: podTemplate},
		"StatefulSet":           {versions: []string{"apps/v1", "apps/v1beta1", "apps/v1beta2"}, path: podTemplate},
		"Job":                   {versions: []string{"batch/v1"}, path: podTemplate},
		"CronJob":               {versions: []string{"batch/v1", "batch/v1beta1"}, path: append([]string{"spec", "jobTemplate"}, podTemplate...)},
	}
	podContainers = []string{"containers", "initContainers", "ephemeralContainers"}
	helmMarker    = jsre.MustCompile(`^\{\{\s*(?:-\s*)?(?:\.[\w$]|(?:include|template|if|with|range|end|else|define)\b)`, "")
	// The indent excludes line breaks: `\s` would rescan a whole run of blank lines from every line start in it.
	workloadKindLine = jsre.MustCompile(`^[^\S\n]*["']?kind["']?\s*:\s*["']?(?:`+strings.Join(workloadKinds, "|")+`)["']?\s*(?:#.*)?$`, "m")
	apiVersionKey    = jsre.MustCompile(`(?:^|[\n{,])[^\S\n]*["']?apiVersion["']?\s*:`, "")
	kindKey          = jsre.MustCompile(`(?:^|[\n{,])[^\S\n]*["']?kind["']?\s*:`, "")
)

// IsKubernetesCandidate is isKubernetesCandidate of kubernetes.ts.
func IsKubernetesCandidate(text string) bool {
	return apiVersionKey.Test(text) && kindKey.Test(text)
}

// kubernetesAt is `at(node, keys)`: the node below `keys`, nil when a step is not a map or lacks the key.
func kubernetesAt(node any, keys []string) any {
	current := node
	for _, key := range keys {
		mapping := yamlkit.AsMap(current)
		if mapping == nil {
			return nil
		}
		current = mapping.Get(key, true)
	}
	return current
}

// kubernetesMapValue is `mapValue(node, key)`: the value of a map key, a scalar's value rather than the scalar.
func kubernetesMapValue(node any, key string) any {
	mapping := yamlkit.AsMap(node)
	if mapping == nil {
		return nil
	}
	return mapping.Get(key, false)
}

// hasUnrenderedHelmMap reports a map token that starts a Helm action. Bare Helm actions can parse as nested flow
// maps, so the check is restricted to YAML map tokens: comments and quoted text elsewhere do not mask coverage.
func hasUnrenderedHelmMap(document *yamlkit.Document, source *secmisc.UnitText) bool {
	found := false
	yamlkit.VisitWith(document, yamlkit.Visitor{Map: func(_ yamlkit.VisitKey, item yamlkit.Item, _ []yamlkit.Item) yamlkit.VisitResult {
		base := item.(*yamlkit.Map).Base()
		if base.HasRange && source.Slice(base.Range[0], base.Range[0]+2) == "{{" &&
			helmMarker.Test(source.Slice(base.Range[0], base.Range[1])) {
			found = true
			return yamlkit.VisitResult{Action: yamlkit.VisitBreak}
		}
		return yamlkit.VisitResult{}
	}})
	return found
}

func isTemplatedValue(value any) bool {
	text, isString := value.(string)
	return isString && helmMarker.Test(jskit.TrimStart(text))
}

func isWorkloadKind(kind any) bool {
	text, isString := kind.(string)
	if !isString {
		return false
	}
	_, known := workloadPath[text]
	return known
}

// namesWorkload: an unparsed or unrendered document can still name its kind on a plain line, even when a template
// action folds into the parsed kind value.
func namesWorkload(document *yamlkit.Document, source string) bool {
	return isWorkloadKind(kubernetesMapValue(document.Contents, "kind")) || workloadKindLine.Test(source)
}

// CheckKubernetes is checkKubernetes of kubernetes.ts. Coverage gaps are notes, not skipped files: Helm charts and
// other templated YAML are common, and an unrendered template must not change the exit code, the baseline or bulk
// fixes.
func CheckKubernetes(text string) KubernetesResult {
	if !IsKubernetesCandidate(text) {
		return KubernetesResult{Findings: []model.FileFinding{}}
	}
	options := yamlkit.NewOptions()
	lineCounter := &yamlkit.LineCounter{}
	options.LineCounter = lineCounter
	options.PrettyErrors = false
	// Operate only on the parse tree. Alias expansion and construction of tagged objects are unnecessary.
	documents := yamlkit.ParseAllDocuments(text, options).Documents
	source := secmisc.NewUnitText(text)
	mayContainTemplate := strings.Contains(text, "{{")
	findings := []model.FileFinding{}
	needsRendering := false
	hasInvalidDocument := false
	inspectPod := func(pod any, kind string) {
		for _, group := range podContainers {
			entries := yamlkit.AsSeq(kubernetesAt(pod, []string{group}))
			if entries == nil {
				continue
			}
			for _, container := range entries.Items {
				privileged := yamlkit.AsScalar(kubernetesAt(container, []string{"securityContext", "privileged"}))
				if privileged == nil {
					continue
				}
				if isTemplatedValue(privileged.Value) {
					needsRendering = true
				}
				if requested, isBool := privileged.Value.(bool); !isBool || !requested || !privileged.HasRange {
					continue
				}
				position := lineCounter.LinePos(privileged.Range[0])
				findings = append(findings, rule.EmptyFinding().
					Set("ruleId", KubernetesRule).Set("line", position.Line).Set("column", position.Column).
					Set("message", "A Kubernetes "+kind+" "+group+" entry explicitly requests privileged execution. Review its need for host privileges.").
					Set("contextualReason", "Some node administration or infrastructure workloads require privileged containers."))
			}
		}
	}
	var visit func(node any)
	visit = func(node any) {
		kind := kubernetesMapValue(node, "kind")
		version := kubernetesMapValue(node, "apiVersion")
		if isWorkloadKind(kind) && isTemplatedValue(version) {
			needsRendering = true
		}
		kindText, kindIsString := kind.(string)
		versionText, versionIsString := version.(string)
		if !kindIsString || !versionIsString {
			return
		}
		if kindText == "List" && versionText == "v1" {
			if items := yamlkit.AsSeq(kubernetesAt(node, []string{"items"})); items != nil {
				for _, item := range items.Items {
					visit(item)
				}
			}
			return
		}
		definition, known := workloadPath[kindText]
		if !known || !slices.Contains(definition.versions, versionText) {
			return
		}
		inspectPod(kubernetesAt(node, definition.path), kindText)
	}
	for index, document := range documents {
		templated := mayContainTemplate && hasUnrenderedHelmMap(document, source)
		// A parse error can end the document range early, so read its source up to the next document.
		start, end := 0, source.Length()
		if document.HasRange {
			start = document.Range[0]
		}
		if index+1 < len(documents) && documents[index+1].HasRange {
			end = documents[index+1].Range[0]
		}
		if (templated || len(document.Errors) > 0) && namesWorkload(document, source.Slice(start, end)) {
			needsRendering = needsRendering || templated
			hasInvalidDocument = hasInvalidDocument || !templated
		}
		if len(document.Errors) == 0 {
			visit(document.Contents)
		}
	}
	var notes []string
	if needsRendering {
		notes = append(notes, "A Kubernetes workload template needs rendering before review.")
	}
	if hasInvalidDocument {
		notes = append(notes, "A Kubernetes workload YAML document could not be parsed.")
	}
	return KubernetesResult{Findings: findings, CoverageNote: strings.Join(notes, " ")}
}

func init() {
	rule.RegisterDirect(rule.Direct{
		Entry: "checkKubernetes", Checker: "sec", Unit: filesIndexUnit, Rules: []string{KubernetesRule}, Run: replayCheckKubernetes,
	})
}

func replayCheckKubernetes(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := directTargetText(call)
	if err != nil {
		return nil, err
	}
	return CheckKubernetes(text).Findings, nil
}
