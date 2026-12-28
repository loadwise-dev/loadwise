package corerules_test

import "testing"

func TestClickAroundTheTriggerOfTheCaller(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	const page = "/p/src/Settings.tsx"
	component := func(name, header, markup string, contextual bool) projectExample {
		source := header + "\n  return " + markup + ";\n}"
		return projectExample{name, page, rule, map[string]string{page: source, "/p/package.json": "{}"}, contextual}
	}
	example := func(name, markup string, contextual bool) projectExample {
		return component(name, "export function Settings(props) {", markup, contextual)
	}
	const received = `<div onClick={() => setVisible(true)}>{trigger}</div>`
	checkProjects(t, []projectExample{
		example("trigger of the caller", `<div onClick={() => setVisible(true)}>{props.trigger}</div>`, true),
		example("styled trigger", `<div className="card" onClick={() => setVisible(true)}>{props.trigger}</div>`, false),
		example("label of the caller", `<div onClick={() => setVisible(true)}>{props.label}</div>`, false),
		component("element of the caller", "interface Props { trigger: React.ReactNode }\nexport function Settings({ trigger }: Props) {", received, true),
		component("text of the caller", "interface Props { trigger: string }\nexport function Settings({ trigger }: Props) {", received, false),
		component("text in props", "type Props = { trigger?: string };\nexport function Settings(props: Props) {", `<div onClick={() => setVisible(true)}>{props.trigger}</div>`, false),
		component("default text", "export function Settings({ trigger = 'Open' }) {", received, false),
		component("own text", "export function Settings() {\n  const trigger = translate('open');", received, false),
		component("own element", "export function Settings({ label }) {\n  const trigger: React.ReactNode = <span>{label}</span>;", received, false),
		component("item of a list", "export function Settings({ triggers }) {", `<ul>{triggers.map((trigger) => <li key={trigger} onClick={() => edit(trigger)}>{trigger}</li>)}</ul>`, false),
		{"text of a Svelte component", "/p/src/Settings.svelte", rule, map[string]string{"/p/src/Settings.svelte": "<script>\n  export let trigger;\n</script>\n<div on:click={() => (open = true)}>{trigger}</div>\n", "/p/package.json": "{}"}, false},
	})
}

func TestButtonNamedByPageScript(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page = "/p/src/picker.html"
	const button = `<div><button id="close"><svg></svg></button></div>`
	const labels = `const closeButton = byId<HTMLButtonElement>("close"); start(() => { closeButton.setAttribute("aria-label", labels.close); });`
	example := func(name, markup, scriptFile, script string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, scriptFile: script, "/p/package.json": "{}"}, contextual}
	}
	checkProjects(t, []projectExample{
		example("script of the same name", button, "/p/src/picker.ts", labels, true),
		example("another button", button, "/p/src/picker.ts", `byId("open").setAttribute("aria-label", labels.open)`, false),
		example("another attribute", button, "/p/src/picker.ts", `byId("close").setAttribute("aria-expanded", "true")`, false),
		example("empty label", button, "/p/src/picker.ts", `byId("close").setAttribute("title", "")`, false),
		example("commented out", button, "/p/src/picker.ts", "  // byId('close').setAttribute('title', 'Close');", false),
		example("variable of another function", button, "/p/src/picker.ts", "function hide() {\n  const button = byId('close');\n  button.onclick = stop;\n}\n"+
			"function theme() {\n  const button = byId('theme');\n  button.setAttribute('aria-label', 'Theme');\n}", false),
		example("helper above the lookup", button, "/p/src/picker.ts", "let button;\nfunction label() {\n  button.setAttribute('aria-label', 'Close');\n}\nbutton = byId('close');\nlabel();", true),
	})
}

func TestMetadataOnlyPage(t *testing.T) {
	const rule = "a11y-html-missing-lang"
	const metadata = `<meta name="go-import" content="example.org/api git https://example.org/api">`
	checkProjects(t, []projectExample{
		onePage("only metadata", rule, "<html><head>\n"+metadata+"\n</head></html>", true),
		onePage("empty body", rule, "<html><head>"+metadata+"</head><body> </body></html>", true),
		onePage("redirect", rule, `<html><head><meta http-equiv="refresh" content="5; url=./index.html"></head></html>`, false),
		onePage("with a title", rule, "<html><head>"+metadata+"<title>Interface</title></head></html>", false),
		onePage("with text", rule, "<html><head>"+metadata+"</head><body>Moved</body></html>", false),
		onePage("template a bundler fills", rule, `<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body></body></html>`, false),
	})
}
