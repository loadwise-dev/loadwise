package corerules

import (
	"context"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFrameSpreadMultilineJSX(t *testing.T) {
	for _, example := range []struct {
		name        string
		wrapper     string
		blocksFrame bool
	}{
		{"forwarded children", `function Main({ children }) { return <main>
			{children}
		</main>; }
		export function Wrapper(props) { return <Main><Frame {...props} /></Main>; }`, false},
		{"alternate fragment", `export function Wrapper(props) {
			return props.compact ? <Frame {...props} /> : <>
				<Frame {...props} />
			</>;
		}`, false},
		{"inline space overrides children", `function Main(props) { return <main {...props}> </main>; }
		export function Wrapper(props) { return <Main><Frame {...props} /></Main>; }`, true},
		{"text alternative", `export function Wrapper(props) {
			return props.compact ? <Frame {...props} /> : <>No content</>;
		}`, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := map[string]string{
				"/package.json": `{"dependencies":{"next":"15.0.0"}}`,
				"/Frame.tsx": `export const Frame = ({ items }) => <div>
					{items ? items.map(item => typeof item === "object" ? <iframe {...item.frame} /> : <span />) : null}
				</div>;`,
				"/Wrapper.tsx": `import { Frame } from "./Frame"; ` + example.wrapper,
				"/load.ts": `import { z } from "zod";
					const schema = z.object({ data: z.object({ items: z.array(z.union([z.string(), z.object({ frame: z.object({ src: z.string() }) })])).optional() }) });
					export async function load(input: unknown) { const { data } = schema.parse(input); return { data }; }`,
				"/app/page.tsx": `import { Wrapper } from "../Wrapper";
					import { load } from "../load";
					export default async function Page() { const props = await load(raw); return <Wrapper items={props.data.items} />; }`,
			}
			fileSystem := vfstest.FromMap(files, true)
			options := &core.CompilerOptions{
				NoLib: core.TSTrue, Jsx: core.JsxEmitPreserve,
				Module: core.ModuleKindESNext, ModuleResolution: core.ModuleResolutionKindBundler,
			}
			config := tsoptions.NewParsedCommandLine(options, []string{"/app/page.tsx"}, tspath.ComparePathsOptions{
				CurrentDirectory: "/", UseCaseSensitiveFileNames: true,
			})
			program := compiler.NewProgram(compiler.ProgramOptions{
				Config: config, Host: compiler.NewCompilerHost("/", fileSystem, "/", nil, nil), SingleThreaded: core.TSTrue,
			})
			program.BindSourceFiles()
			typeChecker, releaseChecker := program.GetTypeChecker(context.Background())
			defer releaseChecker()
			findings := FrameSpreadFindingsWithChecker(fileSystem, program, typeChecker, program.GetSourceFile("/Frame.tsx"))
			if example.blocksFrame {
				if len(findings) != 0 {
					t.Fatalf("unexpected finding without a proven route: %v", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].RuleID() != "a11y-iframe-missing-title" || findings[0].Line() != 2 {
				t.Fatalf("expected one missing iframe title on line 2, got %v", findings)
			}
			related, _ := findings[0].Get("related")
			locations, ok := related.([]*rule.Object)
			expected := []string{"/Wrapper.tsx", "/app/page.tsx", "/load.ts"}
			if !ok || len(locations) != len(expected) {
				t.Fatalf("unexpected related locations: %v", related)
			}
			for i, file := range expected {
				if got := locations[i].String("file"); got != file {
					t.Errorf("related location %d: got %q, want %q", i, got, file)
				}
			}
		})
	}
}
