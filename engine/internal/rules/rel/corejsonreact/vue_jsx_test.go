package corejsonreact

import (
	"testing"
)

func TestVueOptionsListKeys(t *testing.T) {
	const render = "render() { return this.rows.map(row => <Item />) }"
	const props = "props: { rows: Array }, "
	const options = "export default { " + props + "mounted() {}, " + render + " };"
	const reactList = "export function List({rows}) { return rows.map(row => <Row/>) }"
	for _, sample := range []struct {
		name, source, project string
		want                  int
	}{
		{"mounted", options, "", 0},
		{"instance event", "export default { " + props + "render(){return this.rows.map(row => <Item onClick={() => this.$emit('select',row)} />)} }", "", 0},
		{"render helper", "export default {props:['rows'], methods:{items(){return this.rows.map(row => <Item>{this.$createElement(row.kind)}</Item>)}}, render(h){return this.items()} }", "", 0},
		{"same module React function", options + reactList, "", 1},
		{"React sibling", reactList, "", 1},
		{"different method", "export default { " + props + "mounted(){this.rows.map(row => <Item/>)},render(){return null}}", "", 1},
		{"ordinary object", "export default { " + props + render + "}", "", 1},
		{"lookalike string", "export default { " + props + "label:'this.$emit()', " + render + "}", "", 1},
		{"React renderer", "import React from 'react';" + options, "", 1},
		{"explicit import source", options, "react", 1},
		{"file pragma", "/** @jsxImportSource react */\n" + options, "", 1},
		{"factory", "/** @jsx React.createElement */\n" + options, "", 1},
		{"client component", "'use client';" + options, "", 1},
		{"nested React function", "export default { " + props + "mounted(){},render(){function List(rows){return rows.map(r => <Item/>)} return <List/>} }", "", 1},
	} {
		context := reactProjectContext(t, "/list.tsx", map[string]string{
			"/list.tsx":     sample.source,
			"/package.json": `{"dependencies":{"react":"18","vue":"2"}}`,
		})
		count := 0
		for _, finding := range checkReactBugs(context, "list.tsx", sample.project) {
			if finding.RuleID() == "react-list-missing-key" {
				count++
			}
		}
		if count != sample.want {
			t.Errorf("%s: got %d, want %d", sample.name, count, sample.want)
		}
	}
}
