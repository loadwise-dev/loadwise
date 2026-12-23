package corerules_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func reportedRules(document *template.MarkupDocument, files map[string]string) []string {
	var rules []string
	for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
		rules = append(rules, finding.RuleID())
	}
	return rules
}

func TestAnElementTakenOffThePageByAClassIsNotReported(t *testing.T) {
	styles := map[string]string{"/r/row.module.css": ".field {\n  display: none;\n}\n.shown { display: none; }\n.wrap .shown { display: block; }\n"}
	for _, check := range []struct {
		source, rule string
		reported     bool
	}{
		{`<button className="hidden" />`, "a11y-button-missing-name", false},
		{`<button className="hidden md:block" />`, "a11y-button-missing-name", true},
		{`<button className={open ? 'x' : 'hidden'} />`, "a11y-button-missing-name", true},
		{`<input type="file" aria-hidden="true" className={cn('hidden')} />`, "a11y-aria-hidden-focus", false},
		{`<input type="file" aria-hidden="true" className={cn('hidden', extra)} />`, "a11y-aria-hidden-focus", true},
		{`<input type="file" className={styles.field} />`, "a11y-missing-form-label", false},
		{`<input type="file" className={styles.shown} />`, "a11y-missing-form-label", true},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"},
			"import styles from './row.module.css'\nexport const Row = () => "+check.source+";", core.ScriptKindTSX)
		document := a11ycore.JSXDocument(file, "row.tsx")
		if got := slices.Contains(reportedRules(document, styles), check.rule); got != check.reported {
			t.Errorf("%s: %s reported %v, want %v", check.source, check.rule, got, check.reported)
		}
	}
}

func TestSettingFieldsAndScriptFedVideos(t *testing.T) {
	for source, want := range map[string]bool{
		`<input type="email" bind:value={adminConfig.ADMIN_EMAIL} />`: false,
		`<input type="email" bind:value={form.email} />`:              true,
	} {
		document := template.TemplateDocument("row.svelte", source, template.DialectSvelte, nil)
		if got := slices.Contains(reportedRules(document, nil), "a11y-input-missing-autocomplete"); got != want {
			t.Errorf("%s: reported %v, want %v", source, got, want)
		}
	}
	for script, wantContextual := range map[string]bool{"video.srcObject = stream": true, "start()": false} {
		document := template.TemplateDocument("row.svelte", "<script>"+script+"</script><video id=\"feed\" autoplay />",
			template.DialectSvelte, nil)
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-media-autoplay" && (finding.String("contextualReason") != "") != wantContextual {
				t.Errorf("%s: contextual reason %q", script, finding.String("contextualReason"))
			}
		}
	}
}
