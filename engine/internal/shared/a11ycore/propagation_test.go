package a11ycore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestNamedPropagationOnlyHandler(t *testing.T) {
	const path = "/repo/view.tsx"
	const source = `
 const contain = (ev: React.SyntheticEvent) => ev.stopPropagation();
 const act = ev => {ev.stopPropagation(); openMenu()};
 let mutable = ev => ev.stopPropagation();
 const evaluate = ev => ev.stopPropagation(openMenu());
 const halt = ev => {ev.stopPropagation()};
 export const Forward = () => <header onClick={event => halt(event)}/>;
 export const WrongEvent = () => <li onClick={event => halt(other)}/>;
 export const MoreArgs = () => <footer onClick={event => halt(event, openMenu())}/>;
 export const Defaults = () => <p onClick={(event, extra=openMenu()) => halt(event)}/>;
 export const Active = () => <main onClick={event => act(event)}/>;
 export const Other = (halt) => <article onClick={event => halt(event)}/>;
 const next = event => { event.preventDefault(); advance() };
 const conditional = event => { if (enabled) event.preventDefault(); advance() };
 let mutableNext = event => { event.preventDefault(); advance() };
 const allowed = <button id="cancels" onClick={next}/>;
 const maybe = <button onClick={conditional}/>;
 const shadowed = next => <button onClick={next}/>;
 const reassigned = <button onClick={mutableNext}/>;
 export const Panel = () => <section onClick={contain}/>;
 export const Shadow = (contain) => <div onClick={contain}/>;
 export const Action = () => <span onClick={act}/>;
 export const Reassign = () => <aside onClick={mutable}/>;
 export const SideEffect = () => <article onClick={evaluate}/>;
 `
	filesystem := vfstest.FromMap(map[string]string{path: source}, true)
	host := compiler.NewCompilerHost("/repo", filesystem, "/lib", nil, nil)
	config := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	document := jsxDocument(program.GetSourceFile(path), path, typeChecker, nil)
	if len(document.Roots) != 15 {
		t.Fatalf("got %d roots", len(document.Roots))
	}
	for _, root := range document.Roots {
		click := template.AttributeNamed(root, "onclick")
		cancels := template.IsStaticValue(root, "id", "cancels")
		if click == nil || click.NonActivating != (root.TagName == "section" || root.TagName == "header") || click.PreventsDefault != cancels {
			t.Errorf("%s: unexpected click handler %+v", root.TagName, click)
		}
	}
}
