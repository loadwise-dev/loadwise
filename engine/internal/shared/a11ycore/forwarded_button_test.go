package a11ycore

import (
	"strings"
	"testing"
)

func TestAButtonThatHandsOnTheCallersClickIsRead(t *testing.T) {
	const source = `%DECLARATION%
declare const position: { width: number };
declare const untyped: any;
declare const handlers: { width: number; onClick?: (event: Event) => void };
export const Row = () => <li onClick={choose}><Key %SPREAD% /></li>;`
	const forwarding = `const Key = ({ onClick, width }) => <button onClick={onClick}>{width}</button>;`
	for _, test := range []struct {
		declaration, spread string
		want                bool
	}{
		{forwarding, "", true},
		{forwarding, "{...position}", true},
		{forwarding, "{...untyped}", false},
		{forwarding, "{...handlers}", false},
		{`const Key = ({ onClick, ...rest }) => <button onClick={onClick}>k</button>;`, "{...position}", false},
		{`const Key = (props) => <button onClick={props.onClick}>k</button>;`, "", false},
		{`const Key = ({ onClick = stop }) => <button onClick={onClick}>k</button>;`, "", false},
		{`const Key = ({ onClick }) => <button onClick={(event) => { event.stopPropagation(); onClick(); }}>k</button>;`, "", false},
		{`const Key = ({ onClick }) => <button onClick={onClick} disabled>k</button>;`, "", false},
	} {
		written := strings.Replace(strings.Replace(source, "%DECLARATION%", test.declaration, 1), "%SPREAD%", test.spread, 1)
		document := clickDocument(t, "/repo/row.tsx", written)
		row := document.Roots[len(document.Roots)-1]
		if got := row.Children[0].RendersNativeButton; got != test.want {
			t.Errorf("%s %s: %v, want %v", test.declaration, test.spread, got, test.want)
		}
	}
}
