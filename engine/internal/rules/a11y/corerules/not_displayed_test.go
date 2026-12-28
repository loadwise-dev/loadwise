package corerules_test

import (
	"slices"
	"strings"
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

func TestScopedFilePickerBehindTrigger(t *testing.T) {
	const input = `<input ref="picker" type="file" class="choose">`
	const script = `<script>function open() { this.$refs.picker.click() }</script>`
	const style = `<style lang="less" scoped>.choose { display: none; } .panel { .item { display: flex; } }</style>`
	for _, sample := range []struct {
		field, behavior, styles string
		contextual              bool
	}{
		{input, script, style, true},
		{input, "", style, false},
		{input, script, strings.Replace(style, "scoped", "", 1), false},
		{input, script, strings.Replace(style, "none", "block", 1), false},
		{input, script, strings.Replace(style, ".panel", ".choose", 1), false},
		{input, script, strings.Replace(style, "</style>", "input[type=file] { display:block; }</style>", 1), false},
		{input, script, strings.Replace(style, "</style>", "* { display:block !important; }</style>", 1), false},
		{input, script, style + "<style>.choose { display: block; }</style>", false},
		{strings.Replace(input, "<input", `<input style="display:block"`, 1), script, style, false},
		{strings.Replace(input, "<input", `<input :class="show"`, 1), script, style, false},
		{strings.Replace(input, "file", "text", 1), script, style, false},
	} {
		source := "<template>" + sample.field + "</template>" + sample.behavior + sample.styles
		document := template.VueBlockDocument("picker.vue", source, len("<template>"), nil)
		found := false
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-missing-form-label" {
				found = true
				if (finding.String("contextualReason") != "") != sample.contextual {
					t.Errorf("unexpected label context for %s", source)
				}
			}
		}
		if !found {
			t.Errorf("lost label finding for %s", source)
		}
	}
}

func TestHiddenPickerWithLocalStyles(t *testing.T) {
	const source = `
const useStyles = makeStyles()(() => ({
  picker: { visibility: 'hidden' },
  field: { display: 'flex' }
}));
function Sharing() {
  const { classes } = useStyles();
  const open = () => fileRef.current?.click();
  return <input className = { classes.picker } ref = { fileRef } tabIndex = { -1 } type = 'file' />;
}`
	for _, sample := range []struct {
		view       string
		contextual bool
	}{
		{source, true},
		{strings.Replace(source, "visibility: 'hidden'", "display: 'none'", 1), true},
		{strings.Replace(source, "hidden", "visible", 1), false},
		{strings.Replace(source, "classes.picker", "classes.field", 1), false},
		{strings.Replace(source, "fileRef.current", "otherRef.current", 1), false},
		{strings.Replace(source, "fileRef.current", "profileRef.current", 1), false},
		{strings.Replace(source, "classes } = useStyles", "classes } = useOtherStyles", 1), false},
		{strings.Replace(source, "{ classes.picker }", `"classes.picker"`, 1), false},
		{strings.Replace(source, "-1", "0", 1), false},
		{strings.Replace(source, "<input", `<input style={{visibility: "visible"}}`, 1), false},
		{strings.Replace(source, "field:", "picker:", 1), false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/share.tsx"}, sample.view, core.ScriptKindTSX)
		document := a11ycore.JSXDocument(file, "share.tsx")
		found := false
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-missing-form-label" {
				found = true
				if (finding.String("contextualReason") != "") != sample.contextual {
					t.Errorf("unexpected context in %s", sample.view)
				}
			}
		}
		if !found {
			t.Errorf("lost label finding in %s", sample.view)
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
