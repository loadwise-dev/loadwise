// The security context comes from secexposureunit, which reaches exposurefrontend.
package exposurefrontend_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposurefrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposureunit"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestAssessedUrlValues(t *testing.T) {
	const untrusted, unknown, safe = 0, 2, -1
	const nextHook = "import { useSearchParams } from 'next/navigation';\nexport function View() { "
	const routerHook = "import { useSearchParams } from 'react-router-dom';\nexport function View() { "
	for source, want := range map[string]int{
		"const url = new URL(location.href); const q = url.searchParams.get('q'); sink(q);":                                       untrusted,
		"const url = new URL(window.location.href); const q = url.searchParams.get('q'); const html = `<b>${q}</b>`; sink(html);": untrusted,
		"const params = new URLSearchParams(location.search); sink(params.get('q'));":                                             untrusted,
		nextHook + "const params = useSearchParams(); const q = params.get('q'); sink(q); }":                                      untrusted,
		nextHook + "sink(useSearchParams().getAll('q')); }":                                                                       untrusted,
		routerHook + "const [params] = useSearchParams(); sink(params.get('q')); }":                                               untrusted,

		// What a callback returns becomes part of the result.
		"sink(['a'].map((item) => `<b>${item}${location.hash}</b>`).join(''));":                                                        untrusted,
		"export function View(props: { id: string }) { sink(['a'].map((item) => { return `<b>${item}${props.id}</b>`; }).join('')); }": unknown,
		"sink(['a'].map((item) => `<b>${item}</b>`).join(''));":                                                                        safe,
		"sink('a'.replace(/a/, () => location.hash));":                                                                                 untrusted,
		"declare const names: string[]; names.forEach((name) => sink(name));":                                                          unknown,

		nextHook + "const params = useSearchParams(); sink(params.toString()); }":                                        unknown,
		"declare function useSearchParams(): URLSearchParams;\nconst params = useSearchParams(); sink(params.get('q'));": unknown,
		"import { usePathname } from 'next/navigation';\nexport function View() { sink(usePathname()); }":                unknown,
		"const url = new URL('https://a.com/?q=1'); const q = url.searchParams.get('q'); sink(q);":                       safe,
	} {
		project := testprogram.New(t, map[string]string{
			"main.tsx": source + "\nexport {};",
			"sink.d.ts": "/// <reference lib=\"dom\" />\ndeclare function sink(value: unknown): void;\n" +
				"declare module 'next/navigation' { export function useSearchParams(): URLSearchParams; export function usePathname(): string; }\n" +
				"declare module 'react-router-dom' { export function useSearchParams(): [URLSearchParams, () => void]; }",
		})
		file := project.File(t, "main.tsx")
		context := secexposureunit.SecurityContextOf(&rule.Context{Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file})
		got := safe
		if assessed := exposurefrontend.Assess(testprogram.SinkArgument(t, file, "sink"), context, 0); assessed != nil {
			got = assessed.Rank
		}
		if got != want {
			t.Errorf("%s: rank %d, want %d", source, got, want)
		}
	}
}
