package evidencefrontendseo

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestFrontendRuleLocationsAndOrder(t *testing.T) {
	const page = "/site/app/page.tsx"
	const routes = "/site/routes.ts"
	fileSystem := vfstest.FromMap(map[string]string{
		"/site/package.json": `{"dependencies":{"next":"1"}}`,
		page: `
			'use client'
			import { useEffect, useState } from 'react'
			export default function Page() {
				const [items, setItems] = useState([])
				const [hidden, setHidden] = useState([])
				useEffect(() => {
					fetch('/hidden').then(setHidden)
					fetch('/cached').then(res => cached).then(setItems)
					fetch('/items').then(res => res.json()).then(setItems)
					fetch('/later').then(setItems)
				}, [])
				return <>
					<button onClick={() => location.assign('/products')}>{items}</button>
					<Tile href="/products" onClick={() => location.assign('/products')}>Products</Tile>
					<UI.Item onClick={() => location.assign('/account')} href={target}>Account</UI.Item>
					<Tile href={null} onClick={() => location.assign('/null')}>Empty</Tile>
					<Tile href="/old" href={undefined} onClick={() => location.assign('/new')}>New</Tile>
					<span href="/span" onClick={() => location.assign('/span')}>Span</span>
					<button onClick={() => location.assign('/obsolete')} onClick={save}>Save</button>
					<button onClick={() => location.assign('/old')} {...{onClick: save}}>Save</button>
					<button {...{onClick: save}} onClick={() => location.assign('/current')}>Current</button>
					<button {...{onClick: () => location.assign('/spread')}}>Spread</button>
					<Tile {...{href: '/linked'}} onClick={() => location.assign('/linked')}>Linked</Tile>
					<Tile href="/removed" {...{href: null}} onClick={() => location.assign('/removed')}>Removed</Tile>
					<Tile href="/nested" {...{...{href: null}}} onClick={() => location.assign('/nested')}>Nested</Tile>
					<Tile {...{href: null, ...{href: '/linked'}}} onClick={() => location.assign('/linked')}>Linked</Tile>
					<button {...{onClick: () => location.assign('/old'), ...{onClick: save}}}>Save</button>
					<button {...{...{onClick: save}, onClick: () => location.assign('/last')}}>Last</button>
				</>
			}
		`,
		routes: `
			import type { Routes } from '@angular/router'
			const children: Routes = [{ path: 'detail', component: Detail }]
			const routes: Routes = [
				{ path: 'home', component: Home, title: 'Home' },
				{ path: 'private', title: 'Covered', children },
				{ path: 'catalog', children },
				{ path: 'products', component: Products },
				{ path: 'dashboard', component: Dashboard }
			]
		`,
	}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue, Jsx: core.JsxEmitPreserve}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{page, routes}, tspath.ComparePathsOptions{CurrentDirectory: "/site"}),
		Host:           compiler.NewCompilerHost("/site", fileSystem, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	scan := &rule.Scan{FS: fileSystem, CurrentDirectory: "/site"}
	job := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, FS: fileSystem, Options: options}
	var got []string
	report := func(context *rule.Context, reported rule.Report) {
		node, id := reported.Node, reported.RuleID
		got = append(got, id+" "+context.NodeText(node))
	}
	pageContext := rule.NewContext(scan, job, program.GetSourceFile(page), "performance")
	pageContext.Reporter = report
	tsx.ForEachDescendant(pageContext.File.AsNode(), func(node *ast.Node) {
		if ast.IsJsxOpeningElement(node) {
			CheckNavigationWithoutLink(node, pageContext)
		}
	})
	CheckClientFetchedContent(pageContext.File, pageContext)
	routeContext := rule.NewContext(scan, job, program.GetSourceFile(routes), "performance")
	routeContext.Reporter = report
	CheckAngularRouteTitles(routeContext.File, routeContext)
	want := []string{
		"frontend-navigation-without-link onClick={() => location.assign('/products')}",
		"frontend-navigation-without-link onClick={() => location.assign('/null')}",
		"frontend-navigation-without-link onClick={() => location.assign('/new')}",
		"frontend-navigation-without-link onClick={() => location.assign('/span')}",
		"frontend-navigation-without-link onClick={() => location.assign('/current')}",
		"frontend-navigation-without-link onClick: () => location.assign('/spread')",
		"frontend-navigation-without-link onClick={() => location.assign('/removed')}",
		"frontend-navigation-without-link onClick={() => location.assign('/nested')}",
		"frontend-navigation-without-link onClick: () => location.assign('/last')",
		"next-client-fetched-page-content fetch('/items')",
		"angular-route-missing-title { path: 'detail', component: Detail }",
		"angular-route-missing-title { path: 'products', component: Products }",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
