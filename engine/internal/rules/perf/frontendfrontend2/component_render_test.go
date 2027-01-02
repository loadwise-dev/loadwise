package frontendfrontend2

import "testing"

func TestDecorativeNestedComponent(t *testing.T) {
	for _, example := range []struct {
		body       string
		contextual bool
	}{
		{`if (!active) return null; return <span className="status" />;`, true},
		{`return <span aria-hidden="true"><i className="star" /></span>;`, true},
		{`const [active] = React.useState(false); return <span className="status" />;`, false},
		{`usePresence(); return <span />;`, false},
		{`return <span aria-hidden="true"><input /></span>;`, false},
		{`return <span role="button" onClick={save} />;`, false},
		{`return <span ref={capture} />;`, false},
		{`return <span {...props} />;`, false},
		{`return <span aria-hidden={active}>{name}</span>;`, false},
		{`return <span aria-hidden="true"><Counter /></span>;`, false},
		{`return <span>{name}</span>;`, false},
	} {
		source := `import React from "react";
        export function Panel({active, name, ...props}) {
            const Marker = () => { ` + example.body + ` };
            return <section><Marker /></section>;
        }`
		got := findingState(t, "Panel.tsx", source, "react-component-defined-in-component")
		if got == noFinding || (got != "") != example.contextual {
			t.Errorf("%s: got %q, want contextual=%t", example.body, got, example.contextual)
		}
	}
}

func TestInlinePropsInsideReactMemo(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{`return <Memoized options={{ active }} />`, true},
		{`return useMemo(() => <Memoized options={{ active }} />, [])`, false},
		{`return useMemo(() => <Memoized options={{ active }} />, [active])`, true},
		{`return useMemo(() => () => <Memoized options={{ active }} />, [])`, true},
		{`function cache(fn) { return fn() }; return cache(() => <Memoized options={{ active }} />, [])`, true},
		{`return <plain options={{ active }} />`, false},
	} {
		source := `import { memo, useMemo } from "react";
        const Memoized = memo(Child);
        const plain = memo(Child);
        export function Panel({active}) { ` + example.source + ` }`
		if got := findingState(t, "Panel.tsx", source, "react-inline-object-in-jsx-prop") != noFinding; got != example.want {
			t.Errorf("%s: got %t, want %t", example.source, got, example.want)
		}
	}
}

func TestMemoPropOverwrittenByLiteralSpread(t *testing.T) {
	for _, sample := range []struct {
		element string
		want    bool
	}{
		{`<Child options={{}} {...{options: stable}} />`, false},
		{`<Child items={[]} {...{['items']: list}} />`, false},
		{`<Child onClick={() => null} {...{onClick}} />`, false},
		{`<Child {...{options: stable}} options={{}} />`, true},
		{`<Child options={{}} {...{items: list}} />`, true},
		{`<Child options={{}} {...props} />`, true},
		{`<Child options={{}} {...{options: stable}} {...{options: {}}} />`, true},
		{`<Child options={{}} {...{options: {}}} {...{options: stable}} />`, false},
		{`<Compared options={{}} {...{items: list}} />`, false},
	} {
		source := `import { memo } from "react";
        const Child = memo(View), Compared = memo(View, compare);
        const stable = {}, list = [], onClick = () => null;
        const once = <Child options={{}} {...{items: list}} />;
        export function Panel(props) { return ` + sample.element + `; }`
		if got := findingState(t, "Panel.tsx", source, "react-inline-object-in-jsx-prop") != noFinding; got != sample.want {
			t.Errorf("%s: got %t, want %t", sample.element, got, sample.want)
		}
	}
}
