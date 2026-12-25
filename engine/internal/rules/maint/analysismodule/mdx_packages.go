package analysismodule

import (
	"path"
	"slices"
	"strings"
)

// mdxCompilers are the packages that compile the MDX pages of a project as modules, so their imports load files.
// Renderers of remote text, such as next-mdx-remote, ignore imports, and @mdx-js/react serves those too.
var mdxCompilers = []string{
	"@astrojs/mdx", "@astrojs/starlight", "@docusaurus/core", "@next/mdx", "@mdx-js/esbuild", "@mdx-js/loader", "@mdx-js/rollup",
	"@rspress/core", "@storybook/addon-docs", "@storybook/addon-essentials", "fumadocs-mdx", "gatsby-plugin-mdx",
	"nextra", "rspress", "vocs",
}

// compiledMDX is whether an MDX page belongs to a package that compiles its pages, or lies below one. The manifests are
// read when the first page asks.
func compiledMDX(project scannedProject, inventory []string) func(file string) bool {
	var compiles map[string]bool
	return func(file string) bool {
		if !strings.HasSuffix(file, ".mdx") {
			return false
		}
		if compiles == nil {
			compiles = mdxPackageFolders(project, inventory)
		}
		for folder := path.Dir(file); ; folder = path.Dir(folder) {
			if compiles[folder] {
				return true
			}
			if folder == "." {
				return false
			}
		}
	}
}

func mdxPackageFolders(project scannedProject, inventory []string) map[string]bool {
	folders := map[string]bool{}
	for _, file := range inventory {
		if path.Base(file) != "package.json" {
			continue
		}
		manifest := project.readConfig(file)
		if slices.ContainsFunc(mdxCompilers, func(name string) bool { return declaresDependency(manifest, name) }) {
			folders[path.Dir(file)] = true
		}
	}
	return folders
}
