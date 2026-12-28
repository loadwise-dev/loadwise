package a11ycore

import (
	"strings"
	"testing"
)

func TestAWrappedComponentThatRendersAButtonIsRead(t *testing.T) {
	const source = `%DECLARATION%
export const Row = () => <li onClick={choose}><Label /></li>;`
	for declaration, want := range map[string]bool{
		`const Label = () => <div><button type="button">name</button></div>;`:          true,
		`function Label() { const size = 1; return <><i /><button>name</button></>; }`: true,
		`const Label = () => <div><button onClick={remove}>name</button></div>;`:       false,
		`const Label = (props) => <button {...props}>name</button>;`:                   false,
		`const Label = () => <div>{open && <button>name</button>}</div>;`:              false,
		`const Label = () => <span>name</span>;`:                                       false,
		`function Label() { if (short) return <i />; return <button>name</button>; }`:  false,
		`import { Label } from "some-package";`:                                        false,
	} {
		document := clickDocument(t, "/repo/row.tsx", strings.Replace(source, "%DECLARATION%", declaration, 1))
		row := document.Roots[len(document.Roots)-1]
		if got := row.Children[0].RendersNativeButton; got != want {
			t.Errorf("%s: %v, want %v", declaration, got, want)
		}
	}
}
