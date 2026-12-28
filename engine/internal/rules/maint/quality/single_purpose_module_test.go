package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// moduleReason returns the reason of the large-module finding, with the file parsed by its own extension.
func moduleReason(t *testing.T, source, file string) string {
	t.Helper()
	name := "/project/" + file
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, source, core.GetScriptKindFromFileName(name))
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	for _, finding := range CheckSizeLimits(fileSystem, parsed, file, nil, nil) {
		if finding.RuleID() == "large-module" {
			return finding.String("contextualReason")
		}
	}
	t.Fatal("no large-module finding")
	return ""
}

func TestModuleOfOneLiteralTable(t *testing.T) {
	rows := repeatLines(610, "row: 'text',")
	table := "{\n" + rows + "}"
	members := repeatLines(610, "Row = 'row',")
	tests := []struct {
		name, source, file, reason string
	}{
		{"type import", "import type { Row } from './row';\nconst rows: Row = " + table + ";\nexport default rows;", "src/rows.ts", literalModuleReason},
		{"import used as a type", "import { Row } from './row';\nexport const rows: Row = " + table + ";", "src/rows.ts", literalModuleReason},
		{"import used in satisfies", "import { type Row } from './row';\nexport const rows = " + table + " satisfies Row;", "src/rows.ts", literalModuleReason},
		{"import used as a value", "import { first } from './row';\nexport const rows = [first, " + table + "];", "src/rows.ts", ""},
		{"import that only runs code", "import './setup';\nexport const rows = " + table + ";", "src/rows.ts", ""},
		{"import in JavaScript", "import { Row } from './row';\nexport const rows = " + table + ";", "src/rows.js", ""},
		{"type import beside a function", "import type { Row } from './row';\nexport const rows: Row = " + table + ";\nexport function load() {}", "src/rows.ts", ""},

		{"export list", "const rows = " + table + ";\nexport { rows };", "src/rows.ts", literalModuleReason},
		{"two names in the export list", "const rows = " + table + ";\nconst other = {};\nexport { rows, other };", "src/rows.ts", ""},

		{"enum", "export enum Row {\n" + members + "}", "src/row.ts", literalModuleReason},
		{"enum exported by name", "enum Row {\n" + members + "}\nexport default Row;", "src/row.ts", literalModuleReason},
		{"enum with a calculated member", "export enum Row {\n" + members + "Last = 1 << 4 }", "src/row.ts", ""},
		{"enum beside a table", "export enum Row {\n" + members + "}\nexport const labels = {};", "src/row.ts", ""},

		{"classic script", "var ROWS = " + table + ";", "src/rows.js", literalScriptReason},
		{"classic script with two tables", "var ROWS = " + table + ";\nvar OTHER = {};", "src/rows.js", ""},
		{"classic script with code", "var ROWS = " + table + ";\nstart(ROWS);", "src/rows.js", ""},
		{"classic script with a call", "var ROWS = [load(), " + table + "];", "src/rows.js", ""},
		{"table without an export in a module", "var ROWS = " + table + ";", "src/rows.mjs", ""},
		{"table without an export in TypeScript", "var ROWS = " + table + ";", "src/rows.ts", ""},
		{"changeable export", "export var rows = " + table + ";", "src/rows.js", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if reason := moduleReason(t, test.source, test.file); reason != test.reason {
				t.Errorf("reason %q, want %q", reason, test.reason)
			}
		})
	}
}

func TestModuleOfOneStaticDrawing(t *testing.T) {
	paths := repeatLines(610, `<path d="M0 0" strokeWidth={1.5} />`)
	svg := `<svg viewBox="0 0 9 9">` + "\n" + paths + "</svg>"
	icon := "const Icon = () => (" + svg + ");\n"
	const exported = "export default Icon;\n"
	withElement := func(element string) string {
		return "const Icon = (props) => (<svg>\n" + paths + element + "</svg>);\n" + exported
	}
	tests := []struct {
		name, source string
		hidden       bool
	}{
		{"arrow function", icon + exported, true},
		{"function with one return", "import type { Props } from './props';\nexport function Icon(props: Props) { return (" + svg + "); }", true},
		{"props passed on", "interface Props { size: number }\nexport const Icon = ({ size = 24, ...rest }: Props) => (<svg width={size} {...rest}>\n" + paths + "</svg>);", true},
		{"wrapped component", "import { memo, forwardRef } from 'react';\nconst Icon = memo(forwardRef((props, ref) => (<svg ref={ref} {...props}>\n" + paths + "</svg>)));\n" + exported, true},
		{"wrapped at the export", "import * as React from 'react';\n" + icon + "export default React.memo(Icon);", true},
		{"groups and comments", withElement("<g style={{ opacity: 0.5 }}>{/* dot */}<title>{props.title}</title></g>"), true},

		{"long types beside a small drawing", "interface Props {\n" + repeatLines(610, "size?: number;") + "}\nexport const Icon = (props: Props) => (<svg {...props}><path d='M0 0' /></svg>);", false},
		{"sprite of symbols", withElement("<symbol id='arrow'><path d='M0 0' /></symbol>"), false},
		{"second component", icon + "export const Other = () => (<svg />);\n" + exported, false},
		{"helper", icon + "function scale(size) { return size * 2; }\n" + exported, false},
		{"constant", icon + "const NAMES = ['icon'];\n" + exported, false},
		{"own wrapper", "const wrap = (inner) => inner;\n" + icon + "export default wrap(Icon);", false},
		{"state", "import { useState } from 'react';\nexport default function Icon() { const [on] = useState(false); return (" + svg + "); }", false},
		{"list of shapes", withElement("{props.dots.map((dot) => <circle r={dot} />)}"), false},
		{"condition", withElement("{props.open && <circle r={1} />}"), false},
		{"calculated attribute", withElement("<circle r={props.size * 2} />"), false},
		{"handler", withElement("<circle onClick={props.onClick} />"), false},
		{"imported value", "import { color } from './theme';\n" + withElement("<circle fill={color} />"), false},
		{"component inside", "import { Dot } from './dot';\n" + withElement("<Dot />"), false},
		{"page inside", withElement("<foreignObject><div /></foreignObject>"), false},
		{"calculated default", "export const Icon = ({ size = measure() }) => (<svg width={size}>\n" + paths + "</svg>);", false},
		{"drawing inside a page", "export const Icon = () => (<div>" + svg + "</div>);", false},
		{"not exported", icon, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			want := ""
			if test.hidden {
				want = staticDrawingReason
			}
			if reason := moduleReason(t, test.source, "src/icon.tsx"); reason != want {
				t.Errorf("reason %q, want %q", reason, want)
			}
		})
	}
}
