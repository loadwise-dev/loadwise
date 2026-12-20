package engine

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
)

func TestFrameSpreadBaseURLFallback(t *testing.T) {
	const frame = "/project/Frame.tsx"
	for _, testCase := range []struct {
		name  string
		paths string
		want  int
	}{
		{"implicit fallback", "{}", 1},
		{"unrelated alias", `{"@ui/*":["components/*"]}`, 1},
		{"explicit wildcard identical to fallback", `{"*":["*"]}`, 0},
		{"schema alias", `{"zod":["schema"]}`, 0},
		{"matching pattern", `{"z*d":["schema/*"]}`, 0},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			files := map[string]string{
				"/project/package.json":  `{"dependencies":{"next":"15.0.0"}}`,
				"/project/tsconfig.json": `{"extends":"./base.json"}`,
				"/project/base.json":     `{"compilerOptions":{"jsx":"preserve","module":"esnext","moduleResolution":"bundler","noLib":true,"baseUrl":".","paths":` + testCase.paths + `}}`,
				frame: `export function Frame({items}) {
					return <div>{items ? items.map(item => typeof item === "object" ? <iframe {...item.frame} /> : null) : null}</div>;
				}`,
				"/project/load.ts": `import { z } from "zod";
					const schema = z.object({ data: z.object({ items: z.array(z.union([
						z.string(), z.object({ frame: z.object({ src: z.string() }) })
					])) }) });
					export async function load(input: unknown) { const { data } = schema.parse(input); return { data }; }`,
				"/project/app/page.tsx": `import { Frame } from "Frame";
					import { load } from "../load";
					export default async function Page() {
						const props = await load(raw);
						return <Frame items={props.data.items} />;
					}`,
			}
			request := &protocol.Request{CurrentDirectory: "/project"}
			run := &scanRun{request: request, fs: newFixtureFS(files), parses: &sharedParses{}}
			run.scan = run.newScan(request, run.fs)
			loaded, err := run.load(&protocol.Job{Config: "/project/tsconfig.json", Roots: []string{"/project/app/page.tsx"}})
			if err != nil {
				t.Fatal(err)
			}
			defer loaded.release()
			program := loaded.program
			renderer := program.TS.GetSourceFile(frame)
			if renderer == nil {
				t.Fatal("baseUrl resolution failed to load the renderer")
			}
			findings := corerules.FrameSpreadFindingsWithChecker(loaded.fs, program.TS, program.Checker, renderer)
			if len(findings) != testCase.want {
				t.Fatalf("got %d iframe findings, want %d", len(findings), testCase.want)
			}
		})
	}
}
