package fix

import (
	"runtime"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

// importBlock is a parsed change text; a text that holds anything but imports has no edits.
type importBlock struct {
	edits []syntaxops.ImportEdit
	err   error
}

// startsExistingFile is true where imports are added: at the top of a file that exists.
func startsExistingFile(change edit.Change) bool { return !change.Create && change.Line == 1 }

// parseImports parses the import blocks of the changes at once, so that asking about them afterwards costs nothing.
func (r *run) parseImports(changes []edit.Change) {
	var pending []string
	asked := map[string]bool{}
	for _, change := range changes {
		if !startsExistingFile(change) {
			continue
		}
		for _, text := range []string{change.Before, change.After} {
			if _, known := r.imports[text]; !known && !asked[text] {
				asked[text] = true
				pending = append(pending, text)
			}
		}
	}
	blocks := make([]importBlock, len(pending))
	parallel.For(len(pending), runtime.GOMAXPROCS(0), func(index int) {
		blocks[index].edits, blocks[index].err = syntaxops.ImportBlock(pending[index])
	})
	for index, text := range pending {
		r.imports[text] = blocks[index]
	}
}

func (r *run) importsOf(change edit.Change, text string) ([]syntaxops.ImportEdit, error) {
	if _, known := r.imports[text]; !known {
		r.parseImports([]edit.Change{change})
	}
	block := r.imports[text]
	return block.edits, block.err
}

func importBindings(edits []syntaxops.ImportEdit) map[string]bool {
	bindings := map[string]bool{}
	for _, declaration := range edits {
		scope := declaration.ModuleSpecifier
		if declaration.IsTypeOnly {
			scope = "type:" + scope
		}
		bindings[scope+"|module"] = true
		if declaration.DefaultName != "" {
			bindings[scope+"|default:"+declaration.DefaultName] = true
		}
		if declaration.NamespaceName != "" {
			bindings[scope+"|namespace:"+declaration.NamespaceName] = true
		}
		for _, name := range declaration.Named {
			bindings[scope+"|named:"+name] = true
		}
	}
	return bindings
}

// isPureImportChange is true for a change that keeps every binding of its imports and adds more. One that drops or
// narrows an import must not be merged back into the existing import, which would undo it.
func (r *run) isPureImportChange(change edit.Change) (bool, error) {
	if !startsExistingFile(change) {
		return false, nil
	}
	after, err := r.importsOf(change, change.After)
	if err != nil || after == nil {
		return false, err
	}
	if change.Before == "" {
		return true, nil
	}
	before, err := r.importsOf(change, change.Before)
	if err != nil || before == nil {
		return false, err
	}
	kept, original := importBindings(after), importBindings(before)
	for binding := range original {
		if !kept[binding] {
			return false, nil
		}
	}
	return len(kept) > len(original), nil
}

// mergedImports joins the changes that only add imports to one file into changes that do not collide. readText gives
// the text of a group's file and may refuse the file, which stops the merge.
func (r *run) mergedImports(changes []edit.Change, readText func(file string, imports []edit.Change) (string, error)) ([]edit.Change, error) {
	r.parseImports(changes)
	groups := jskit.NewMap[string, []edit.Change]()
	var merged []edit.Change
	for _, change := range changes {
		pure, err := r.isPureImportChange(change)
		if err != nil {
			return nil, err
		}
		if !pure {
			merged = append(merged, change)
			continue
		}
		key := system.FileKey(change.File)
		group, _ := groups.Get(key)
		groups.Set(key, append(group, change))
	}
	for _, group := range groups.Values() {
		text, err := readText(group[0].File, group)
		if err != nil {
			return nil, err
		}
		joined, err := r.mergeGroup(group, text)
		if err != nil {
			return nil, err
		}
		merged = append(merged, joined...)
	}
	return merged, nil
}

func (r *run) mergeGroup(group []edit.Change, text string) ([]edit.Change, error) {
	var additions []syntaxops.ImportEdit
	for _, change := range group {
		edits, err := r.importsOf(change, change.After)
		if err != nil {
			return nil, err
		}
		additions = append(additions, edits...)
	}
	merge, err := syntaxops.MergeImports(group[0].File, text, additions)
	if err != nil {
		return nil, err
	}
	// A lone block is written as it is, unless the file already imports from one of its modules or starts with a
	// header the block has to follow.
	if len(group) == 1 && !merge.MatchesImport && !merge.LeadingHeader {
		return group, nil
	}
	file := &sitefix.File{Name: group[0].File, Text: text, LineStarts: sitefix.LineStartsOf(text)}
	return sitefix.Hunks(file, sitefix.HunkEdits(merge.Edits), 0), nil
}
