package queryloopsrequest

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestServerCodeInAToolFolderIsNotBrowserCode(t *testing.T) {
	const call = `await fetch("https://example.com/a");`
	manifests := map[string]string{
		"package.json":         `{"name":"app","private":true,"dependencies":{"next":"15.0.0","react":"19.0.0","react-dom":"19.0.0"}}`,
		"express/package.json": `{"name":"web","private":true,"dependencies":{"express":"5.0.0","react":"19.0.0","react-dom":"19.0.0"}}`,
	}
	for name, test := range map[string]struct {
		source  string
		reports int
	}{
		"src/tools/actions.ts":          {`"use server"; import { redirect } from "next/navigation"; export async function save() { ` + call + ` redirect("/x") }`, 1},
		"src/tools/queries.ts":          {`import { cache } from "react"; export const load = cache(async () => { ` + call + ` });`, 1},
		"src/tools/guard.ts":            {`import { notFound } from "next/navigation"; export async function load() { ` + call + ` notFound() }`, 1},
		"app/api/tools/search/route.ts": {`import { useId } from "react"; export async function GET() { ` + call + ` }`, 1},
		"express/src/tools/render.ts":   {`import express from "express"; import { createElement } from "react"; export const load = async () => { ` + call + ` };`, 1},
		"src/tools/hook.ts":             {`import { useEffect } from "react"; export const useLoad = () => { useEffect(() => { fetch("https://example.com/a") }) };`, 0},
		"src/tools/params.ts":           {`import { useParams } from "next/navigation"; export const useLoad = () => { useParams(); return fetch("https://example.com/a") };`, 0},
	} {
		files := map[string]string{name: test.source}
		for path, manifest := range manifests {
			files[path] = manifest
		}
		project := testprogram.New(t, files)
		project.Engine.FS = scannedFiles{project.FS, project.Engine.Scan}
		file := project.File(t, name)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		reports := 0
		context.Reporter = func(*rule.Context, rule.Report) { reports++ }
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				HttpTimeoutsCheck(node, context)
			}
		}
		if reports != test.reports {
			t.Errorf("%s: %d reports, want %d", name, reports, test.reports)
		}
	}
}
