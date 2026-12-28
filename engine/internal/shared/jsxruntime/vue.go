package jsxruntime

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Packages that compile JSX to Vue 2 render functions, where a function component runs inside its parent's render.
var vue2JSXCompilers = []string{
	"@vue/babel-preset-jsx", "@vue/babel-plugin-transform-vue-jsx", "babel-plugin-transform-vue-jsx", "@vitejs/plugin-vue2-jsx",
}

var vue3JSXCompilers = []string{"@vue/babel-plugin-jsx", "@vitejs/plugin-vue-jsx"}

// Any of these in the same project may own the JSX instead of Vue.
var vueRivals = append(slices.DeleteFunc(slices.Clone(reactLikePackages), isVue), "@types/react", "solid-js")

func isVue(packageName string) bool { return packageName == "vue" }

// CompilesForVue reports positive proof that this file's JSX is Vue's: a manifest above the file declares Vue with a
// compiler for its JSX while none declares React or another JSX renderer. Vue matches items without a key by position
// too, so only the wording of a claim about list keys depends on it.
func CompilesForVue(context *rule.Context, project string) bool {
	return vueCompiler(context, project, slices.Concat(vue2JSXCompilers, vue3JSXCompilers)) != ""
}

// Vue2Reason explains why React's claims about component identity do not hold for this file, or returns "" without
// proof. Vue 3 also mounts a new component type again, so only Vue 2 settles them.
func Vue2Reason(context *rule.Context, project string) string {
	compiler := vueCompiler(context, project, vue2JSXCompilers)
	if compiler == "" {
		return ""
	}
	return "This project compiles its JSX for Vue 2 with `" + compiler + "` and does not depend on React, so React's remounting does not apply."
}

func vueCompiler(context *rule.Context, project string, compilers []string) string {
	file := context.File
	if project != "" || ast.GetPragmaFromSourceFile(file, "jsx") != nil || ast.GetPragmaFromSourceFile(file, "jsximportsource") != nil {
		return ""
	}
	if options := Options(context); options.JsxFactory != "" || options.JsxImportSource != "" {
		return ""
	}
	if importsByPath(file, vueRivals) {
		return ""
	}
	vue, compiler := false, ""
	rival := secexposure.NearestManifestAnswer(context.FS(), file.FileName(), func(manifest secexposure.Manifest, _ string) (bool, bool) {
		if declaredOf(manifest, vueRivals) != "" {
			return true, true
		}
		vue = vue || declaredOf(manifest, []string{"vue"}) != ""
		if compiler == "" {
			compiler = declaredOf(manifest, compilers)
		}
		return false, false
	})
	if rival || !vue {
		return ""
	}
	return compiler
}

func declaredOf(manifest secexposure.Manifest, packages []string) string {
	for _, name := range packages {
		if _, declared := secexposure.DeclaredRange(manifest, name); declared {
			return name
		}
	}
	return ""
}
