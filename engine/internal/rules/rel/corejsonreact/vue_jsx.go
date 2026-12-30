package corejsonreact

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// Options API components can render JSX without importing Vue. Use local
// component evidence only when no explicit renderer takes precedence.
func vueListOptions(context *rule.Context, project string) *ast.Node {
	file := context.File
	if project != "" || !strings.Contains(context.Text, "render") || !strings.Contains(context.Text, "props") || isClientComponent(file) {
		return nil
	}
	if context.Program != nil && context.Program.Options != nil {
		options := context.Program.Options
		if options.JsxFactory != "" || options.JsxImportSource != "" || options.Jsx != core.JsxEmitNone && options.Jsx != core.JsxEmitPreserve {
			return nil
		}
	}
	if _, keyed := rendererImports(file); keyed || ast.GetPragmaFromSourceFile(file, "jsx") != nil ||
		ast.GetPragmaFromSourceFile(file, "jsximportsource") != nil || ast.GetPragmaFromSourceFile(file, "jsxruntime") != nil {
		return nil
	}
	for _, statement := range file.Statements.Nodes {
		if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
			continue
		}
		options := ast.SkipParentheses(statement.Expression())
		if ast.IsObjectLiteralExpression(options) && vueRenderOptions(options) {
			return options
		}
	}
	return nil
}

func vueRenderOptions(options *ast.Node) bool {
	var render, props, mounted bool
	for _, field := range options.Properties() {
		if field.Name() == nil || !ast.IsIdentifier(field.Name()) {
			continue
		}
		switch field.Name().Text() {
		case "render":
			render = ast.IsMethodDeclaration(field)
		case "props":
			props = ast.IsPropertyAssignment(field) && (ast.IsObjectLiteralExpression(field.Initializer()) || ast.IsArrayLiteralExpression(field.Initializer()))
		case "mounted":
			mounted = ast.IsMethodDeclaration(field)
		}
	}
	if !render || !props {
		return false
	}
	if mounted {
		return true
	}
	instanceCall := false
	relmisc.WalkNodes(options, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
			return false
		}
		callee := node.Expression()
		instanceCall = callee.Expression().Kind == ast.KindThisKeyword && (callee.Name().Text() == "$emit" || callee.Name().Text() == "$createElement")
		return instanceCall
	}, nil)
	return instanceCall
}

// A module may also export React functions. Check the containing method of
// the map call rather than the callback, which can be shared by both runtimes.
func inVueRender(node, options *ast.Node) bool {
	for owner := node.Parent; owner != nil; owner = owner.Parent {
		if !ast.IsFunctionLike(owner) || ast.IsArrowFunction(owner) {
			continue
		}
		if !ast.IsMethodDeclaration(owner) || !ast.IsObjectLiteralExpression(owner.Parent) {
			return false
		}
		if owner.Parent == options {
			return ast.IsIdentifier(owner.Name()) && owner.Name().Text() == "render"
		}
		group := owner.Parent.Parent
		return group != nil && group.Parent == options && ast.IsPropertyAssignment(group) &&
			ast.IsIdentifier(group.Name()) && group.Name().Text() == "methods"
	}
	return false
}

func resolveVueOptions(context *rule.Context, project string) (*ast.Node, *ast.Node) {
	if opts := vueListOptions(context, project); opts != nil {
		return opts, nil
	}
	return nil, vueProjectOptions(context, project)
}

var vueRivalPackages = []string{"react", "react-dom", "preact", "inferno", "solid-js", "@types/react"}

// vueProjectOptions matches a Vue Options API component with a render() method
// inside a project whose manifest declares Vue and no React-like renderer.
func vueProjectOptions(context *rule.Context, project string) *ast.Node {
	file := context.File
	if project != "" || !strings.Contains(context.Text, "render") || isClientComponent(file) {
		return nil
	}
	if context.Program != nil && context.Program.Options != nil {
		options := context.Program.Options
		if options.JsxFactory != "" || options.JsxImportSource != "" || options.Jsx != core.JsxEmitNone && options.Jsx != core.JsxEmitPreserve {
			return nil
		}
	}
	if _, keyed := rendererImports(file); keyed || ast.GetPragmaFromSourceFile(file, "jsx") != nil ||
		ast.GetPragmaFromSourceFile(file, "jsximportsource") != nil || ast.GetPragmaFromSourceFile(file, "jsxruntime") != nil {
		return nil
	}
	if !projectIsVueWithoutReact(context) {
		return nil
	}
	for _, statement := range file.Statements.Nodes {
		if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
			continue
		}
		options := ast.SkipParentheses(statement.Expression())
		if ast.IsObjectLiteralExpression(options) && vueOptionsShape(options) {
			return options
		}
	}
	return nil
}

func projectIsVueWithoutReact(context *rule.Context) bool {
	hasVue := false
	hasRival := secexposure.NearestManifestAnswer(context.FS(), context.File.FileName(), func(manifest secexposure.Manifest, _ string) (bool, bool) {
		for _, rival := range vueRivalPackages {
			if _, ok := secexposure.DeclaredRange(manifest, rival); ok {
				return true, true
			}
		}
		if _, ok := secexposure.DeclaredRange(manifest, "vue"); ok {
			hasVue = true
		}
		return false, false
	})
	return hasVue && !hasRival
}

func vueOptionsShape(options *ast.Node) bool {
	var render, hasVueProp bool
	for _, field := range options.Properties() {
		if field.Name() == nil || !ast.IsIdentifier(field.Name()) {
			continue
		}
		switch field.Name().Text() {
		case "render":
			render = ast.IsMethodDeclaration(field)
		case "props":
			hasVueProp = hasVueProp || ast.IsPropertyAssignment(field) && (ast.IsObjectLiteralExpression(field.Initializer()) || ast.IsArrayLiteralExpression(field.Initializer()))
		case "mixins":
			hasVueProp = hasVueProp || ast.IsPropertyAssignment(field) && ast.IsArrayLiteralExpression(field.Initializer())
		}
	}
	if !render {
		return false
	}
	if hasVueProp {
		return true
	}
	hasDirective := false
	relmisc.WalkNodes(options, func(node *ast.Node) bool {
		if !ast.IsJsxAttribute(node) || node.Name() == nil {
			return false
		}
		name := node.Name().Text()
		switch name {
		case "vModel", "v-model", "vShow", "v-show", "vHtml", "v-html", "vText", "v-text", "scopedSlots", "domProps":
			hasDirective = true
			return true
		}
		return false
	}, nil)
	return hasDirective
}
