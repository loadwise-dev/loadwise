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
	document := clickDocument(t, path, source)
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

func clickDocument(t *testing.T, path, source string) *template.MarkupDocument {
	t.Helper()
	filesystem := vfstest.FromMap(map[string]string{path: source}, true)
	host := compiler.NewCompilerHost("/repo", filesystem, "/lib", nil, nil)
	config := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue, AllowJs: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	return jsxDocument(program.GetSourceFile(path), path, typeChecker, nil)
}

func TestClassButtonCancellation(t *testing.T) {
	const source = `
const Inner = ({ children, ...props }) => <button id="forwarded" onClick={props.save}/>;
const Many = props => <button id="many" onClick={props.save}/>;
const Spread = props => <button id="spread" onClick={props.save}/>;
const Rest = ({ save, ...props }) => <button id="rest" onClick={props.save}/>;
const Changed = props => { props = other; return <button id="replaced" onClick={props.save}/> };
export const Public = props => <button id="public" onClick={props.save}/>;
class Panel extends Component {
  save = event => { event.preventDefault(); update() };
  send = async event => { event.preventDefault(); await update() };
  late = async event => { await update(); event.preventDefault() };
  callback = event => { update(() => event.preventDefault()) };
  maybe = event => { if (enabled) event.preventDefault(); update() };
  changed = event => { event.preventDefault(); update() };
  reset() { this.changed = submit; }
  render() {
    return <form>
      <button id="direct" onClick={this.save}/>
      <button id="async" onClick={this.send}/>
      <button id="late" onClick={this.late}/>
      <button id="callback" onClick={this.callback}/>
      <button id="conditional" onClick={this.maybe}/>
      <button id="changed" onClick={this.changed}/>
      <Inner save={this.save}/>
      <Many save={this.save}/><Many save={submit}/>
      <Spread save={this.save} {...other}/>
      <Rest save={this.save}/>
      <Changed save={this.save}/>
      <Public save={this.save}/>
    </form>;
  }
}
class Other {
  save = event => update();
  render() { return <button id="other" onClick={this.save}/> }
}
`
	document := clickDocument(t, "/repo/view.jsx", source)
	count := 0
	for _, element := range template.WalkElements(document.Roots) {
		if element.TagName != "button" {
			continue
		}
		count++
		id, _ := template.StaticAttributeText(element, "id")
		want := id == "direct" || id == "async" || id == "forwarded"
		click := template.AttributeNamed(element, "onclick")
		if click == nil || click.PreventsDefault != want {
			t.Errorf("%s: want cancellation %t, got %+v", id, want, click)
		}
	}
	if count != 13 {
		t.Fatalf("got %d buttons", count)
	}
}
