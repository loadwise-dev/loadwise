package checkrun

import (
	"encoding/json"
	"strings"
	"testing"
)

const templateConfig = `{"compilerOptions":{"strict":true,"allowJs":true},"include":["src"]}`

func TestTemplateReviewsAreAudited(t *testing.T) {
	const used = "<!-- loadwise-reviewed a11y-img-missing-alt -- decorative -->"
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"sample","dependencies":{"vue":"3.5.0"}}`,
		"tsconfig.json": templateConfig,
		"src/main.ts":   "export const ready = true;\n",
		"src/Card.vue": "<script setup lang=\"ts\">\n// loadwise-reviewed floating-promise -- stale\nconst value = 1;\n</script>\n<template>\n  <div>\n  " +
			used + "\n  <img src=\"a.png\">\n  <img src=\"b.png\"> " + used + "\n  " + used + "\n  <p>{{ value }}</p>\n  </div>\n</template>\n",
	})
	result := runMode(t, project, []string{"--only", "rel,a11y", "--report-unused-dismissals", "--json"})
	var report struct {
		Accessibility    struct{ Findings []struct{ RuleID string } }
		UnusedDismissals []struct {
			DismissedRule string
			Line          int
		}
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatal(err, result.Stderr)
	}
	if len(report.Accessibility.Findings) != 0 || len(report.UnusedDismissals) != 2 ||
		report.UnusedDismissals[0].Line != 2 || report.UnusedDismissals[1].Line != 10 {
		t.Errorf("findings %+v, unused %+v, stderr %s", report.Accessibility.Findings, report.UnusedDismissals, result.Stderr)
	}
}

func TestSecurityHintsWorkInComponents(t *testing.T) {
	const ruleID = "template-raw-html-binding"
	for name, comment := range map[string]string{"none": "", "template": "<!-- loadwise-reviewed " + ruleID + " -- sanitized on the server -->"} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"package.json":  `{"name":"sample","dependencies":{"vue":"3.5.0"}}`,
				"tsconfig.json": templateConfig,
				"src/main.ts":   "export const ready = true;\n",
				"src/Card.vue": "<script setup lang=\"ts\">\nconst props = defineProps<{ body: string }>();\n</script>\n<template>\n  <div>\n  " +
					comment + "\n  <p v-html=\"props.body\"></p>\n  </div>\n</template>\n",
			})
			result := runMode(t, project, []string{"--only", "sec", "--all-findings", "--json"})
			if !strings.Contains(result.Stdout, `"file": "src/Card.vue"`) {
				t.Fatalf("no finding in the template: %.1500s %s", result.Stdout, result.Stderr)
			}
			if reviewed := strings.Contains(result.Stdout, "Reviewed in source: sanitized on the server"); reviewed != (comment != "") {
				t.Errorf("reviewed %v:\n%.1500s", reviewed, result.Stdout)
			}
		})
	}
}

func TestHintInAComponentScriptIsALineComment(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"sample","dependencies":{"vue":"3.5.0"}}`,
		"tsconfig.json": templateConfig,
		"src/main.ts":   "export const ready = true;\n",
		"src/Card.vue":  "<script setup lang=\"ts\">\nconst box = document.getElementById(\"box\")!;\nbox.innerHTML = location.hash;\n</script>\n<template><p>x</p></template>\n",
	})
	result := runMode(t, project, []string{"--only", "sec", "--all-findings"})
	flat := strings.Join(strings.Fields(result.Stdout), " ")
	if !strings.Contains(flat, "src/Card.vue:3") || strings.Contains(flat, "In Vue and HTML templates") {
		t.Errorf("a script finding needs the // form only:\n%s", result.Stdout)
	}
}
