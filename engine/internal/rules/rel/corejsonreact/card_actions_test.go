package corejsonreact

import "testing"

func TestAntdCardActionsNeedNoKeys(t *testing.T) {
	const antd = `import {Card} from "antd";`
	const links = `links.map((link: any) => <a href={link.url}>{link.name}</a>)`
	view := func(card string) string {
		return antd + `export const View = ({links, show}: any) => ` + card + `;`
	}
	whole := view(`<Card actions={` + links + `} />`)
	for _, example := range []struct {
		name, source, antdRange string
		contextual              bool
	}{
		{"whole list", whole, "^4.24.5", true},
		{"conditional list", view(`<Card actions={show ? ` + links + ` : []} />`), "~5.1.0", true},
		{"spread into the list", view(`<Card actions={[<b key="edit" />, ...` + links + `]} />`), "4.0.0", true},
		{"nested array entry", view(`<Card actions={[<b key="edit" />, ` + links + `]} />`), "^4.24.5", false},
		{"card body", view(`<Card>{` + links + `}</Card>`), "^4.24.5", false},
		{"another prop", view(`<Card extra={` + links + `} />`), "^4.24.5", false},
		{"unknown release", whole, "latest", false},
		{"another library", `import {Card} from "./card";export const View = ({links}: any) => <Card actions={` + links + `} />;`, "^4.24.5", false},
	} {
		context := reactProjectContext(t, "/demo.tsx", map[string]string{
			"/demo.tsx":     example.source,
			"/package.json": `{"dependencies":{"antd":"` + example.antdRange + `"}}`,
		})
		var flags []bool
		for _, finding := range checkReactBugs(context, "demo.tsx", "") {
			if finding.RuleID() == "react-list-missing-key" {
				flags = append(flags, finding.String("contextualReason") != "")
			}
		}
		if len(flags) != 1 || flags[0] != example.contextual {
			t.Errorf("%s: got contextual flags %v, want [%v]", example.name, flags, example.contextual)
		}
	}
}
