package finish

import (
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/maint"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
)

func TestUnportedFixRules(t *testing.T) {
	finding := func(ruleID string, fixed bool) *jsv.Object {
		object := jsv.NewObject()
		object.Set("ruleId", ruleID)
		if fixed {
			object.Set("fix", jsv.NewObject())
		}
		return object
	}
	needs := PortedExcept([]string{"a", "b", "c"}, func(ruleID string) bool { return ruleID == "b" })
	got := UnportedFixRules([]*jsv.Object{finding("c", true), finding("x", false), finding("a", false),
		finding("b", false), finding("c", false), finding("a", false)}, needs)
	if strings.Join(got, ",") != "a,c" {
		t.Errorf("UnportedFixRules = %v", got)
	}
	if UnportedFixRules([]*jsv.Object{finding("a", false)}, nil) != nil {
		t.Error("a nil predicate needs no JavaScript")
	}
	if reasons := RequestFallbacks(Request{Format: "json"}); len(reasons) != 0 {
		t.Errorf("plain json falls back: %v", reasons)
	}
	if reasons := RequestFallbacks(Request{Baseline: true, Format: "sarif"}); strings.Join(reasons, ",") != "baseline,format sarif" {
		t.Errorf("RequestFallbacks = %v", reasons)
	}
}

// TestDefaultModeBuilders lists every rule with a JavaScript fix builder that a default check shows (not hidden by
// default), and whether Go builds its fix. The migration rules are left out: only `loadwise rel migrations`, which
// stays in JavaScript, reports them. LOADWISE_FINISH_BUILDERS writes the list to a file.
func TestDefaultModeBuilders(t *testing.T) {
	sourceRegistry := source.BuildersWith(testEnv(t.TempDir()).SourceBuilderOptions())
	maintRegistry := maint.Builders()
	maps.Copy(maintRegistry, maint.ExtractionBuilders())
	var lines []string
	shown, ported := 0, 0
	add := func(group string, rules []string, has func(string) bool) {
		for _, ruleID := range rules {
			if IsRuleHiddenByDefault(ruleID) || strings.HasPrefix(ruleID, "migration-") {
				continue
			}
			shown++
			status := "JavaScript only"
			if has(ruleID) {
				status = "ported"
				ported++
			}
			lines = append(lines, group+" "+ruleID+" "+status)
		}
	}
	add("source", source.AllJavaScriptRules(), func(ruleID string) bool { _, ok := sourceRegistry[ruleID]; return ok })
	add("maintainability", maint.AllJavaScriptRules(), func(ruleID string) bool { _, ok := maintRegistry[ruleID]; return ok })
	summary := strings.Join(lines, "\n") + "\n" + JSString(float64(ported)) + " of " + JSString(float64(shown)) + " default-mode builders ported\n"
	t.Log("\n" + summary)
	if out := os.Getenv("LOADWISE_FINISH_BUILDERS"); out != "" {
		if err := os.WriteFile(out, []byte(summary), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
