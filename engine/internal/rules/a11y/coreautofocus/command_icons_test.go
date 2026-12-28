package coreautofocus_test

import (
	"context"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func commandFindings(source string) []*rule.Finding {
	options := &core.CompilerOptions{NoLib: core.TSTrue, Jsx: core.JsxEmitPreserve}
	config := tsoptions.NewParsedCommandLine(options, []string{"/commands.tsx"}, tspath.ComparePathsOptions{CurrentDirectory: "/", UseCaseSensitiveFileNames: true})
	fileSystem := vfstest.FromMap(map[string]string{"/commands.tsx": source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: compiler.NewCompilerHost("/", fileSystem, "/", nil, nil), SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, releaseChecker := program.GetTypeChecker(context.Background())
	defer releaseChecker()
	file := program.GetSourceFile("/commands.tsx")
	findings := corerules.CheckMarkupInFileSystem(nil, a11ycore.JSXDocument(file, "commands.tsx"))
	coreautofocus.ContextualizeCommandIcons(findings, file, typeChecker)
	return findings
}

func TestNamedCommandIcons(t *testing.T) {
	const icon = `<svg role="img"><path /></svg>`
	for _, sample := range []struct {
		source    string
		explained bool
	}{
		{`const c = { keyCommand: 'b', buttonProps: { 'aria-label': 'Bold' }, icon: ` + icon + ` };`, true},
		{`const c = { keyCommand: 'b', buttonProps: { title: 'Bold' }, icon: (` + icon + `) };`, true},
		{`const c = { keyCommand: 'b', buttonProps: { 'aria-label': '' }, icon: ` + icon + ` };`, false},
		{`const c = { keyCommand: 'b', buttonProps: { 'aria-label': 'Bold', ...rest }, icon: ` + icon + ` };`, false},
		{`const c = { keyCommand: 'b', buttonProps: { 'aria-label': 'Bold' }, ...rest, icon: ` + icon + ` };`, false},
		{`const c = { keyCommand: 'b', buttonProps: { 'aria-label': 'Bold' }, render: draw, icon: ` + icon + ` };`, false},
		{`import { bold } from '@uiw/react-md-editor'; const c = { ...bold, icon: ` + icon + ` };`, true},
		{`import { bold as strong } from '@uiw/react-md-editor'; const c = { ...strong, icon: ` + icon + ` };`, true},
		{`import { bold } from './commands'; const c = { ...bold, icon: ` + icon + ` };`, false},
		{`import { divider } from '@uiw/react-md-editor'; const c = { ...divider, icon: ` + icon + ` };`, false},
		{`import { bold } from '@uiw/react-md-editor'; const c = { ...bold, ...mine, icon: ` + icon + ` };`, false},
		{`import { bold } from '@uiw/react-md-editor'; const c = { ...bold, buttonProps: {}, icon: ` + icon + ` };`, false},
		{`import { bold } from '@uiw/react-md-editor'; function f(bold) { return { ...bold, icon: ` + icon + ` }; }`, false},
		{`const c = { name: 'Bold', icon: ` + icon + ` };`, false},
		{`const card = { title: 'No data', buttonProps: { 'aria-label': 'Add' }, icon: ` + icon + ` };`, false},
		{`const c = { keyCommand: 'b', buttonProps: { 'aria-label': 'Bold' }, label: ` + icon + ` };`, false},
	} {
		findings := commandFindings(sample.source)
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != sample.explained {
			t.Errorf("want explained=%v for %s, got %v", sample.explained, sample.source, findings)
		}
	}
}
