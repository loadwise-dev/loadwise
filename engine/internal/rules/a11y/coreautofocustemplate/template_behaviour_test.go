package coreautofocustemplate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestUnsupportedJinjaLeavesTheTemplateUnchecked(t *testing.T) {
	for _, text := range []string{
		"{% if show %}<img>",
		"{% if show %}<img>{% endfor %}",
		"{% raw %}<img>",
		"{% unsupported %}<img>",
		"{% if module %}<script type=\"module\">{% else %}<script>{% endif %}\nconst example = \"<img src='example.png'>\";\n</script>",
		"<scr{# note #}ipt>\nconst example = \"<img src='example.png'>\";\n</script>",
		"{{ '<img>' ",
	} {
		file := "/app/page.html.jinja"
		findings, skip := AnalyzeTemplateFile(vfstest.FromMap(map[string]string{file: text}, true), file, text, nil)
		if len(findings) != 0 || !strings.Contains(skip, "unsupported or unclosed Jinja") {
			t.Errorf("%q: %d findings, skipped %q", text, len(findings), skip)
		}
	}
}

// Sibling metadata is read again for every scan, so an edited component changes what its template shows.
func TestEditedSiblingComponentChangesTemplateStyles(t *testing.T) {
	const markup = `<img style="display:none" src="a.png">`
	component := func(styles string) string {
		return "@Component({ templateUrl: './card.html', " + styles + " }) class Card {}\n" +
			"    @Component({ templateUrl: './panel.html', styles: [] }) class Panel {}"
	}
	nested := component("...{ selector: 'card' }") +
		"@Component({templateUrl: './nested/card.html', styles: ['img { display:block }']}) class Nested {}"
	files := map[string]string{"/app/card.html": markup, "/app/panel.html": markup}
	for _, scan := range []struct {
		script string
		want   int
	}{
		{component("styles: []"), 0},
		{component("styleUrl: './card.css'"), 1},
		{component("...metadata"), 1},
		{nested, 0},
		{component("styles: ['  ']"), 0},
	} {
		files["/app/card.ts"] = scan.script
		fileSystem := vfstest.FromMap(files, true)
		var got []string
		for _, file := range []string{"/app/card.html", "/app/panel.html"} {
			findings, _ := AnalyzeTemplateFile(fileSystem, file, markup, nil)
			for _, finding := range findings {
				got = append(got, fmt.Sprint(finding.RuleID()))
			}
		}
		if len(got) != scan.want {
			t.Errorf("%s: findings %v, want %d", scan.script, got, scan.want)
		}
	}
}

func TestSvelteEachScopesLeaveOutTypeNames(t *testing.T) {
	source := `<script lang="ts" generics="T extends Row"></script>{#each items as item: T}<a/>{/each}`
	roots := template.TemplateDocument("Card.svelte", source, "svelte", nil).Roots
	if names := roots[len(roots)-1].ScopedNames.Values(); fmt.Sprint(names) != "[item]" {
		t.Errorf("scoped names = %v", names)
	}
}
