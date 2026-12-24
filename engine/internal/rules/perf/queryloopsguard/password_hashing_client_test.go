package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestPasswordHashInStatefulComponent(t *testing.T) {
	const save = "const save = async (pin) => { hashSync(pin, 10) }; "
	for _, example := range []struct {
		name, source string
		want         bool
	}{
		{"handler of a stateful component", "import {useState} from 'react'; export const Pin = () => { const [pin, setPin] = useState(''); " + save + "return save }", true},
		{"namespace hook", "import * as React from 'react'; export function Pin() { const [pin] = React.useState(''); " + save + "return save }", true},
		{"server component", "import {cache} from 'react'; export function Page() { " + save + "return save }", false},
		{"other hook", "import {cache} from 'react'; import {useState} from './state'; export function Page() { const [pin] = useState(''); " + save + "return save }", false},
		{"module function beside a component", "import {useState} from 'react'; export function Pin() { const [pin] = useState('') } export " + save, false},
		{"request handler", "import {useState} from 'react'; export function setup() { const [pin] = useState(''); return async (req) => { hashSync(req.body, 10) } }", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"pin.tsx": example.source})
			call := testprogram.Find(project.File(t, "pin.tsx"), func(node *ast.Node) bool {
				return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "hashSync"
			})
			if got := runsInStatefulComponent(requestPathOwner(call), project.Checker); got != example.want {
				t.Errorf("got %v, want %v", got, example.want)
			}
		})
	}
}
