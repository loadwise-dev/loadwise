package requestnode2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestContextFactoryUsesValueDeclaration(t *testing.T) {
	const source = `
	import {createContext} from 'react';
	export type Preferences = { visible: boolean; options: { editing: boolean } };
	const Preferences = createContext<Preferences | null>(null);
	type Props = { children: unknown; visible?: boolean; options: { editing?: boolean } };
	export const Settings = ({children, visible, options}: Props) => {
		return (
			<Preferences.Provider value={{
				visible: visible ?? false,
				options: { editing: options.editing ?? true },
			}}>
				{children}
			</Preferences.Provider>
		);
	};`
	for name, sample := range map[string]struct {
		code string
		want int
	}{
		"type before context": {source, 1},
		"mutable binding":     {strings.Replace(source, "const Preferences", "let Preferences", 1), 0},
		"local factory": {strings.Replace(source, "import {createContext} from 'react';",
			"function createContext<T>(initial: T) { return {Provider: () => null, Consumer: () => initial}; }", 1), 0},
	} {
		t.Run(name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"settings.tsx": sample.code})
			file := project.File(t, "settings.tsx")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			context.Scan.ProofOnlyRules = map[string]bool{"react-context-value-recreated": true}
			confirmed := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.Details != nil && report.Details.String("confidenceReason") == evidence.FreshProviderValue {
					confirmed++
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsJsxOpeningElement(node) {
					checkReactContextValueRecreated(node, context)
				}
			})
			if confirmed != sample.want {
				t.Errorf("got %d confirmations, want %d", confirmed, sample.want)
			}
		})
	}
}

func TestContextPropDefaults(t *testing.T) {
	const source = `
	import {createContext, useState} from 'react';
	const Preferences = createContext(null);
	type Props = {
		children: unknown;
		shown?: boolean;
		stamp?: number;
		options: { enabled?: boolean; label?: string; get random(): number };
	};
	export function Settings({children, shown, options}: Props) {
		return <Preferences.Provider value={{
			shown: shown ?? false,
			flags: { enabled: options.enabled ?? true, label: options.label ?? "View" }
		}}>{children}</Preferences.Provider>;
	}
	export const Alias = ({children, shown: visible}: Props) =>
		<Preferences value={{shown: visible ?? true}}>{children}</Preferences>;
	export function Reassigned({children, stamp}: Props) {
		stamp = performance.now();
		return <Preferences value={{stamp: stamp ?? 0}}>{children}</Preferences>;
	}
	export function Mutated({children, options}: Props) {
		options.enabled = performance.now() > 1000;
		return <Preferences value={{flags: {enabled: options.enabled ?? true}}}>{children}</Preferences>;
	}
	export function Stateful({children}: Props) {
		const [shown, setShown] = useState();
		return <Preferences value={{shown: shown ?? true, setShown}}>{children}</Preferences>;
	}
	export const Getter = ({children, options}: Props) =>
		<Preferences value={{flags: {sample: options.random ?? 0}}}>{children}</Preferences>;
	export const Unknown = ({children, options}: any) =>
		<Preferences value={{flags: {enabled: options.enabled ?? true}}}>{children}</Preferences>;
	export const Dynamic = ({children, shown}: Props) =>
		<Preferences value={{shown: shown ?? compute()}}>{children}</Preferences>;
	export const Allocates = ({children, options}: Props) =>
		<Preferences value={{flags: options ?? {}}}>{children}</Preferences>;
	export const Spread = ({children, options}: Props) =>
		<Preferences value={{flags: {...options, enabled: options.enabled ?? true}}}>{children}</Preferences>;
	export const Inline = ({shown}: Props) =>
		<Preferences value={{shown: shown ?? false}}><Panel /></Preferences>;
	const Private = ({children, shown}: Props) =>
		<Preferences value={{shown: shown ?? false}}>{children}</Preferences>;
	`
	project := testprogram.New(t, map[string]string{"provider.tsx": source})
	file := project.File(t, "provider.tsx")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var confirmed []bool
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		confirmed = append(confirmed, report.Details != nil &&
			report.Details.String("confidence") == "confirmed" && report.Details.String("confidenceReason") == evidence.FreshProviderValue)
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsJsxOpeningElement(node) {
			checkReactContextValueRecreated(node, context)
		}
	})
	if !slices.Equal(confirmed, []bool{true, true, false, false, false, false, false, false, false, false, false, false}) {
		t.Errorf("context confirmations = %v", confirmed)
	}
}
