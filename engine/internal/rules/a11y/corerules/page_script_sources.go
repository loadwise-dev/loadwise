package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type pageScriptSourcesKey struct{}

var relativeImport = regexp.MustCompile(`\bimport\s+(?:[\w$\s{},*]+?\s+from\s+)?['"](\.{1,2}/[^'"\n]+)['"]`)

// pageScriptSources is the text of the scripts a page holds inline or loads, and of the modules they import by a
// relative path, read once per document.
func pageScriptSources(context *RuleContext) []string {
	return context.Document.Memo(pageScriptSourcesKey{}, func() any {
		document, fileSystem := context.Document, context.FileSystem
		if fileSystem == nil || !plainHtmlFile.Test(document.File) || !isAbsolutePath(document.File) {
			return []string(nil)
		}
		var sources []string
		var waiting []string
		for _, element := range template.WalkElements(document.Roots) {
			if element.TagName != "script" {
				continue
			}
			if _, linked := template.StaticAttributeText(element, "src"); !linked {
				_, content, _ := strings.Cut(template.TextFrom(document, element.Line, element.Column), ">")
				content, _, _ = strings.Cut(content, "</script")
				sources = append(sources, content)
			} else if path := linkedScript(fileSystem, document.File, element); path != "" {
				waiting = append(waiting, path)
			}
		}
		return append(sources, readWithImports(fileSystem, waiting)...)
	}).([]string)
}

func readWithImports(fileSystem vfs.FS, waiting []string) []string {
	var sources []string
	seen := map[string]bool{}
	for index := 0; index < len(waiting) && len(seen) < maxPageScripts; index++ {
		path := waiting[index]
		if seen[path] {
			continue
		}
		seen[path] = true
		source, err := system.ReadBoundedSource(fileSystem, path, "Page script")
		if err != nil {
			continue
		}
		sources = append(sources, source)
		for _, imported := range relativeImport.FindAllStringSubmatch(source, -1) {
			target := tspath.CombinePaths(tspath.GetDirectoryPath(path), imported[1])
			if found := firstModule(fileSystem, []string{target}); found != "" {
				waiting = append(waiting, found)
			}
		}
	}
	return sources
}

// linkedScript is the file behind a `<script src>` of the page: beside the page, under its package, or, for a script
// a build writes, the source of the same name under `src/`.
func linkedScript(fileSystem vfs.FS, page string, element *template.MarkupElement) string {
	address, _ := template.StaticAttributeText(element, "src")
	address, _, _ = strings.Cut(address, "?")
	if address == "" || strings.Contains(address, "//") || strings.HasSuffix(address, ".min.js") {
		return ""
	}
	directory := tspath.GetDirectoryPath(tspath.NormalizePath(page))
	candidates := []string{tspath.CombinePaths(directory, strings.TrimPrefix(address, "/"))}
	// Without a package the path would stay relative, which the file system rejects.
	root := nearestPackage(fileSystem, page)
	if root != "" && strings.HasPrefix(address, "/") {
		candidates = append(candidates, tspath.CombinePaths(root, address[1:]))
	}
	if path := firstModule(fileSystem, candidates); path != "" || root == "" {
		return path
	}
	built := strings.TrimSuffix(tspath.GetBaseFileName(address), ".js")
	return firstModule(fileSystem, []string{tspath.CombinePaths(root, "src", built+".js"), tspath.CombinePaths(root, "src", built+".ts")})
}

// electronPreload is the preload script that an Electron application keeps beside its pages under the page's name:
// `pages/version.html` and `preload/version.js`.
func electronPreload(context *RuleContext) string {
	if !isDependency(packageManifest(context), "electron") {
		return ""
	}
	page := tspath.NormalizePath(context.Document.File)
	name := strings.TrimSuffix(tspath.GetBaseFileName(page), tspath.GetAnyExtensionFromPath(page, nil, false))
	beside := tspath.CombinePaths(tspath.GetDirectoryPath(tspath.GetDirectoryPath(page)), "preload", name)
	return firstModule(context.FileSystem, []string{beside + ".js", beside + ".ts"})
}
