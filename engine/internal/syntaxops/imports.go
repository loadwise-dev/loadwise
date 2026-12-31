package syntaxops

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

type importEdit struct {
	ModuleSpecifier string   `json:"moduleSpecifier"`
	Named           []string `json:"named"`
	DefaultName     string   `json:"defaultName,omitempty"`
	NamespaceName   string   `json:"namespaceName,omitempty"`
	IsTypeOnly      bool     `json:"isTypeOnly"`
}

var (
	statementComment = jsre.MustCompile(`\/[/*]`, "")
	plainSpecifier   = jsre.MustCompile(`^[\w@./#:-]+$`, "")
)

func nodeText(source *ast.SourceFile, node *ast.Node) string {
	return source.Text()[scanner.GetTokenPosOfNode(node, source, false):node.End()]
}

func stringSpecifier(declaration *ast.Node) (string, bool) {
	specifier := declaration.AsImportDeclaration().ModuleSpecifier
	if specifier == nil || specifier.Kind != ast.KindStringLiteral {
		return "", false
	}
	return specifier.Text(), true
}

// parseImportStatement describes a declaration that can be formatted again without loss.
func parseImportStatement(source *ast.SourceFile, statement *ast.Node) (*importEdit, bool) {
	specifier, ok := stringSpecifier(statement)
	if !ok {
		return nil, false
	}
	declaration := statement.AsImportDeclaration()
	if declaration.ImportClause == nil || declaration.Attributes != nil || statement.Modifiers() != nil ||
		statementComment.Test(nodeText(source, statement)) {
		return nil, false
	}
	clause := declaration.ImportClause.AsImportClause()
	if clause.PhaseModifier != ast.KindUnknown && clause.PhaseModifier != ast.KindTypeKeyword {
		return nil, false
	}
	parsed := &importEdit{ModuleSpecifier: specifier, Named: []string{}, IsTypeOnly: declaration.ImportClause.IsTypeOnly()}
	if name := declaration.ImportClause.Name(); name != nil {
		parsed.DefaultName = name.Text()
	}
	switch bindings := clause.NamedBindings; {
	case bindings == nil:
	case bindings.Kind == ast.KindNamespaceImport:
		parsed.NamespaceName = bindings.Name().Text()
	case bindings.Kind == ast.KindNamedImports:
		for _, element := range bindings.Elements() {
			imported := element.Name().Text()
			if property := element.AsImportSpecifier().PropertyName; property != nil {
				imported = nodeText(source, property) + " as " + imported
			}
			if element.IsTypeOnly() {
				imported = "type " + imported
			}
			parsed.Named = append(parsed.Named, imported)
		}
	}
	return parsed, true
}

func formatImport(entry *importEdit) string {
	prefix := "import "
	if entry.IsTypeOnly {
		prefix = "import type "
	}
	literal := "'" + entry.ModuleSpecifier + "'"
	if !plainSpecifier.Test(entry.ModuleSpecifier) {
		literal = jskit.JSONStringify(entry.ModuleSpecifier)
	}
	var parts []string
	if entry.DefaultName != "" {
		parts = append(parts, entry.DefaultName)
	}
	if entry.NamespaceName != "" {
		parts = append(parts, "* as "+entry.NamespaceName)
	}
	if len(entry.Named) > 0 {
		var unique []string
		for _, name := range entry.Named {
			if !slices.Contains(unique, name) {
				unique = append(unique, name)
			}
		}
		parts = append(parts, "{ "+strings.Join(unique, ", ")+" }")
	}
	if len(parts) == 0 {
		return prefix + literal + ";"
	}
	return prefix + strings.Join(parts, ", ") + " from " + literal + ";"
}

func acceptsImportEdit(target *importEdit, edit *importEdit) bool {
	if target.ModuleSpecifier != edit.ModuleSpecifier || target.IsTypeOnly != edit.IsTypeOnly {
		return false
	}
	differ := func(left, right string) bool { return left != "" && right != "" && left != right }
	if differ(target.DefaultName, edit.DefaultName) || differ(target.NamespaceName, edit.NamespaceName) {
		return false
	}
	hasNamed := len(target.Named) > 0 || len(edit.Named) > 0
	hasNamespace := target.NamespaceName != "" || edit.NamespaceName != ""
	if hasNamed && hasNamespace {
		return false
	}
	hasDefault := target.DefaultName != "" || edit.DefaultName != ""
	return !(target.IsTypeOnly && hasDefault && (hasNamed || hasNamespace))
}

func mergeEditIntoParsed(target *importEdit, edit *importEdit) {
	if target.DefaultName == "" {
		target.DefaultName = edit.DefaultName
	}
	if target.NamespaceName == "" {
		target.NamespaceName = edit.NamespaceName
	}
	target.Named = append(target.Named, edit.Named...)
}

type textEdit struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

func importTextEdits(source *ast.SourceFile, edits []importEdit) ([]sitefix.Edit, error) {
	text := source.Text()
	var existing []*ast.Node
	var parsed []*importEdit
	for _, statement := range source.Statements.Nodes {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		entry, _ := parseImportStatement(source, statement)
		existing = append(existing, statement)
		parsed = append(parsed, entry)
	}
	matched := map[int]bool{}
	var matchOrder []int
	var added []*importEdit
	for index := range edits {
		edit := &edits[index]
		match := slices.IndexFunc(parsed, func(entry *importEdit) bool { return entry != nil && acceptsImportEdit(entry, edit) })
		if match >= 0 {
			mergeEditIntoParsed(parsed[match], edit)
			if !matched[match] {
				matched[match] = true
				matchOrder = append(matchOrder, match)
			}
			continue
		}
		// Import attributes affect module loading. A plain requested import cannot safely inherit or omit them.
		if slices.ContainsFunc(existing, func(declaration *ast.Node) bool {
			specifier, ok := stringSpecifier(declaration)
			return ok && declaration.AsImportDeclaration().Attributes != nil && specifier == edit.ModuleSpecifier
		}) {
			return nil, fmt.Errorf("Cannot combine a generated import with import attributes for %s. No fixes applied.", edit.ModuleSpecifier)
		}
		current := slices.IndexFunc(added, func(entry *importEdit) bool { return acceptsImportEdit(entry, edit) })
		if current < 0 {
			added = append(added, &importEdit{ModuleSpecifier: edit.ModuleSpecifier, IsTypeOnly: edit.IsTypeOnly})
			current = len(added) - 1
		}
		mergeEditIntoParsed(added[current], edit)
	}
	var result []sitefix.Edit
	for _, index := range matchOrder {
		declaration := existing[index]
		result = append(result, sitefix.Edit{
			Start: scanner.GetTokenPosOfNode(declaration, source, false), End: declaration.End(), NewText: formatImport(parsed[index]),
		})
	}
	if len(added) > 0 {
		lines := make([]string, len(added))
		for index, entry := range added {
			lines[index] = formatImport(entry)
		}
		result = append(result, fixkit.NewImportInsertion(text, source, existing, lines))
	}
	return slices.DeleteFunc(result, func(edit sitefix.Edit) bool { return text[edit.Start:edit.End] == edit.NewText }), nil
}

// parsePureImportBlock is nil unless the text holds only import declarations that can be formatted again.
func parsePureImportBlock(text string) []importEdit {
	trimmed := jskit.Trim(text)
	if trimmed == "" {
		return nil
	}
	source := parse("import-edit.ts", trimmed)
	if len(source.Diagnostics()) > 0 || len(source.Statements.Nodes) == 0 {
		return nil
	}
	var edits []importEdit
	for _, statement := range source.Statements.Nodes {
		if statement.Kind != ast.KindImportDeclaration {
			return nil
		}
		parsed, ok := parseImportStatement(source, statement)
		if !ok {
			return nil
		}
		edits = append(edits, *parsed)
	}
	return edits
}

type importBlockInput struct {
	Text string `json:"text"`
}

func importBlock(input importBlockInput) (any, error) {
	return map[string]any{"edits": parsePureImportBlock(input.Text)}, nil
}

type mergeImportsInput struct {
	File  string       `json:"file"`
	Text  string       `json:"text"`
	Edits []importEdit `json:"edits"`
}

// mergeImports answers importTextEdits, and what coalesceImportChanges asks about the file before it uses them.
// importMerge is what adding imports to a file takes, its offsets in bytes.
type importMerge struct {
	edits []sitefix.Edit
	// matchesImport is true when the file already imports from one of the modules.
	matchesImport bool
	// leadingHeader is true when the file starts with a shebang or a directive the imports have to follow.
	leadingHeader bool
}

func mergeImports(input mergeImportsInput) (any, error) {
	merge, err := importMergeOf(input)
	if err != nil {
		return nil, err
	}
	// Import edits usually stop near the file header. The body cannot affect their offsets.
	lastEditEnd := 0
	for _, edit := range merge.edits {
		lastEditEnd = max(lastEditEnd, edit.End)
	}
	offsets := utf16OffsetsOf(input.Text[:lastEditEnd])
	result := []textEdit{}
	for _, edit := range merge.edits {
		result = append(result, textEdit{offsets.at(edit.Start), offsets.at(edit.End), edit.NewText})
	}
	return map[string]any{"textEdits": result, "matchesImport": merge.matchesImport, "leadingHeader": merge.leadingHeader}, nil
}

func importMergeOf(input mergeImportsInput) (importMerge, error) {
	source := parse(input.File, input.Text)
	matchesImport := false
	for _, statement := range source.Statements.Nodes {
		if statement.Kind == ast.KindImportDeclaration {
			specifier, ok := stringSpecifier(statement)
			matchesImport = matchesImport || ok && slices.ContainsFunc(input.Edits, func(edit importEdit) bool {
				return edit.ModuleSpecifier == specifier
			})
		}
	}
	leadingHeader := strings.HasPrefix(input.Text, "#!")
	if statements := source.Statements.Nodes; len(statements) > 0 && ast.IsExpressionStatement(statements[0]) {
		leadingHeader = leadingHeader || ast.IsStringLiteralLike(statements[0].AsExpressionStatement().Expression)
	}
	merge := importMerge{matchesImport: matchesImport, leadingHeader: leadingHeader}
	if len(input.Edits) == 0 {
		return merge, nil
	}
	var err error
	merge.edits, err = importTextEdits(source, input.Edits)
	return merge, err
}
