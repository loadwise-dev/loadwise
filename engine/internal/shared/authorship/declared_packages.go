package authorship

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
)

// inDeclaredExamples recognises the example pages of another project's package that .gitattributes marks as vendored as
// a whole. A pattern for a folder alone says little, because projects mark their own folders to correct language
// statistics, so the manifest of that folder has to name a repository of somebody else too. A team often goes on to fix
// the sources of such a package, but not the examples, which it does not run.
func (copies *Judge) inDeclaredExamples(file string) bool {
	return slices.ContainsFunc(copies.declaredPackageFolders(), func(folder string) bool {
		return strings.HasPrefix(file, folder+"/examples/")
	})
}

func (copies *Judge) declaredPackageFolders() []string {
	if copies.declared != nil {
		return copies.declared
	}
	copies.declared = []string{}
	text := copies.text(".gitattributes")
	if !strings.Contains(text, "linguist-vendored") {
		return copies.declared
	}
	for line := range strings.Lines(text) {
		fields := strings.Fields(line)
		if len(fields) > 1 && slices.ContainsFunc(fields[1:], func(field string) bool { return field == "-linguist-vendored" || field == "linguist-vendored=false" }) {
			// A later line takes the package, or a part of it, back.
			copies.declared = slices.DeleteFunc(copies.declared, func(folder string) bool { return strings.HasPrefix(strings.TrimPrefix(fields[0], "/"), folder+"/") })
			continue
		}
		if len(fields) < 2 || !slices.ContainsFunc(fields[1:], func(field string) bool { return field == "linguist-vendored" || field == "linguist-vendored=true" }) {
			continue
		}
		folder, whole := strings.CutSuffix(strings.TrimPrefix(fields[0], "/"), "/**")
		if !whole {
			folder, whole = strings.CutSuffix(strings.TrimPrefix(fields[0], "/"), "/*")
		}
		if whole && !strings.ContainsAny(folder, "*?[") && copies.namesOtherRepository(path.Join(folder, "package.json")) {
			copies.declared = append(copies.declared, folder)
		}
	}
	return copies.declared
}

func (copies *Judge) namesOtherRepository(manifestFile string) bool {
	var manifest struct{ Repository json.RawMessage }
	if !copies.readJSON(manifestFile, &manifest) {
		return false
	}
	match := hostedSource.FindStringSubmatch(stringOrField(manifest.Repository, "url"))
	return match != nil && !copies.identity().owns(strings.ToLower(match[1])) && copies.namesLibrary(strings.TrimSuffix(match[2], ".git"))
}
