package corerules

import (
	"io/fs"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const fragmentLabelReason = "Every template that includes this fragment passes the id of a label of its own, which names this field. Check any use outside the project."

// The folder in which Thymeleaf looks for templates, as Spring sets it up.
const templatesFolder = "/templates/"

var (
	fragmentHeader = regexp.MustCompile(`^\s*([\w-]+)\s*\(([^()]*)\)\s*$`)
	parameterValue = regexp.MustCompile(`^\$\{\s*(\w+)\s*\}$`)
	// The path of a template without anything computed. An include without one means its own template.
	writtenTemplate = regexp.MustCompile(`^[\w./-]+$`)
	quotedArgument  = regexp.MustCompile(`^'([^'$#*]+)'$`)
)

// fragmentParameter names the fragment around a field and the place of the parameter that supplies the field's id.
type fragmentParameter struct {
	fragment, name string
	position       int
}

type fragmentLabelKey struct{ parameter fragmentParameter }

// labelledByIncluders is true for a Thymeleaf field whose id is a parameter of its fragment, when every include found
// passes a written id that a `<label for>` of the including template points at.
func labelledByIncluders(field *template.MarkupElement, context *RuleContext) bool {
	parameter, found := idParameter(field, context)
	file := tspath.NormalizePath(context.Document.File)
	root := strings.LastIndex(file, templatesFolder)
	if !found || root < 0 || context.FileSystem == nil || !isAbsolutePath(context.Document.File) {
		return false
	}
	return context.Document.Memo(fragmentLabelKey{parameter}, func() any {
		folder := file[:root+len(templatesFolder)]
		return everyIncludeIsLabelled(context.FileSystem, folder, strings.TrimSuffix(file[len(folder):], ".html"), parameter)
	}).(bool)
}

func idParameter(field *template.MarkupElement, context *RuleContext) (fragmentParameter, bool) {
	written, _ := template.StaticAttributeText(field, "th:id")
	value := parameterValue.FindStringSubmatch(strings.TrimSpace(written))
	if value == nil {
		return fragmentParameter{}, false
	}
	for _, holder := range slices.Backward(context.Ancestors) {
		declared, _ := template.StaticAttributeText(holder, "th:fragment")
		header := fragmentHeader.FindStringSubmatch(declared)
		if header == nil {
			continue
		}
		position := slices.IndexFunc(strings.Split(header[2], ","), func(name string) bool { return strings.TrimSpace(name) == value[1] })
		return fragmentParameter{header[1], value[1], position}, position >= 0
	}
	return fragmentParameter{}, false
}

// everyIncludeIsLabelled reads the templates below root. Thymeleaf names a template by its path from there.
func everyIncludeIsLabelled(fileSystem vfs.FS, root, file string, parameter fragmentParameter) bool {
	include := regexp.MustCompile(`([^\s"~{(=]*)\s*::\s*` + regexp.QuoteMeta(parameter.fragment) + `(?:[^\w-]|$)`)
	labelled, read := 0, 0
	err := fileSystem.WalkDir(root, func(page string, entry vfs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !plainHtmlFile.Test(page) {
			return err
		}
		if read++; read > maxReferenceSources {
			return errUnreadPackage
		}
		source, err := system.ReadBoundedSource(fileSystem, page, "Including template")
		if err != nil {
			return err
		}
		if !strings.Contains(source, "::") {
			return nil
		}
		source = markupComment.ReplaceAllString(source, " ")
		for _, call := range include.FindAllStringSubmatchIndex(source, -1) {
			named := source[call[2]:call[3]]
			if writtenTemplate.MatchString(named) && strings.Trim(strings.TrimSuffix(named, ".html"), "/") != file {
				continue
			}
			// A computed template may be this one. The match can end on the bracket that opens the arguments.
			if !writtenTemplate.MatchString(named) || !passesLabelledID(source, source[call[1]-1:], parameter) {
				return fs.ErrInvalid
			}
			labelled++
		}
		return nil
	})
	return err == nil && labelled > 0
}

// passesLabelledID reads `(id = 'password', …)` and `('password', …)`.
func passesLabelledID(page, call string, parameter fragmentParameter) bool {
	opened, isCall := strings.CutPrefix(strings.TrimSpace(call), "(")
	arguments, _, closed := strings.Cut(opened, ")")
	if !isCall || !closed {
		return false
	}
	for position, argument := range strings.Split(arguments, ",") {
		name, value, named := strings.Cut(argument, "=")
		if !named {
			name, value = "", argument
		}
		if named && strings.TrimSpace(name) != parameter.name || !named && position != parameter.position {
			continue
		}
		id := quotedArgument.FindStringSubmatch(strings.TrimSpace(value))
		return id != nil && regexp.MustCompile(`<label\b[^<>]*\sfor\s*=\s*["']`+regexp.QuoteMeta(id[1])+`["']`).MatchString(page)
	}
	return false
}
