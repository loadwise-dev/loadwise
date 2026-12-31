package analysis

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var typedDocumentImport = regexp.MustCompile(`^import \{ TypedDocumentNode as DocumentNode \} from ['"]@graphql-typed-document-node/core['"];?$`)

// GeneratedGraphQLTypes identifies specific generated aliases.
// A handwritten export beside the generated operations must remain visible.
func GeneratedGraphQLTypes(source *ast.SourceFile) map[*ast.Node]bool {
	statements := source.Statements.Nodes
	helpers := []string{"Maybe", "InputMaybe", "Exact", "MakeOptional", "MakeMaybe", "MakeEmpty", "Incremental"}
	if !strings.HasSuffix(source.FileName(), ".ts") || source.IsDeclarationFile ||
		len(statements) < len(helpers)+2 || !ast.IsImportDeclaration(statements[0]) {
		return nil
	}
	header := source.Text()[:min(len(source.Text()), generatedHeaderLength)]
	if !strings.Contains(header, "/** All built-in and custom scalars, mapped to their actual values */") ||
		!strings.Contains(header, "export type Scalars = {") || len(source.Diagnostics()) != 0 {
		return nil
	}
	start := 1
	if apolloImports.MatchString(header) {
		start = 2
	} else if !typedDocumentImport.MatchString(tsx.Text(source, statements[0])) {
		return nil
	}
	generated := make(map[*ast.Node]bool)
	for index, name := range helpers {
		statement := statements[start+index]
		if !ast.IsTypeAliasDeclaration(statement) || statement.Name().Text() != name {
			return nil
		}
		generated[statement] = true
	}
	if !collectGraphQLOperations(source, statements[start+len(helpers):], generated) {
		return nil
	}
	return generated
}

// Schema argument and fragment types precede the documents. Apollo result
// aliases follow the corresponding generated hook.
func collectGraphQLOperations(source *ast.SourceFile, statements []*ast.Node, generated map[*ast.Node]bool) bool {
	arguments := make(map[string]bool)
	documents := make(map[string]bool)
	hooks := make(map[string]*ast.Node)
	var fragments []*ast.Node
	for _, statement := range statements {
		switch statement.Kind {
		case ast.KindTypeAliasDeclaration:
			name := statement.Name().Text()
			switch {
			case len(documents) != 0:
				generated[statement] = strings.HasSuffix(name, "Result") && generatedApolloResult(source, statement, documents, hooks)
			case name == "Query" || name == "Mutation" || name == "Subscription":
				recordGraphQLArguments(statement, arguments)
			case arguments[name] && ast.IsTypeLiteralNode(statement.Type()):
				generated[statement] = true
			case strings.HasSuffix(name, "Fragment") && ast.IsTypeLiteralNode(statement.Type()):
				fragments = append(fragments, statement)
			}
		case ast.KindVariableStatement:
			recordGraphQLDocument(source, statement, documents)
		case ast.KindFunctionDeclaration:
			if statement.Name() != nil && statement.Body() != nil {
				hooks[statement.Name().Text()] = statement
			}
		}
	}
	if len(documents) < 2 {
		return false
	}
	for _, fragment := range fragments {
		generated[fragment] = documents[fragment.Name().Text()+"Doc"]
	}
	return true
}

func recordGraphQLArguments(alias *ast.Node, arguments map[string]bool) {
	if !ast.IsTypeLiteralNode(alias.Type()) {
		return
	}
	for _, field := range alias.Type().Members() {
		if !ast.IsPropertySignatureDeclaration(field) || !ast.IsIdentifier(field.Name()) {
			continue
		}
		name := field.Name().Text()
		if name != "" && name[0] < 128 {
			arguments[alias.Name().Text()+strings.ToUpper(name[:1])+name[1:]+"Args"] = true
		}
	}
}

func recordGraphQLDocument(source *ast.SourceFile, statement *ast.Node, documents map[string]bool) {
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) || !tsx.HasModifier(statement, ast.KindExportKeyword) {
		return
	}
	name := declarations[0].Name().Text()
	if !strings.HasSuffix(name, "Document") && !strings.HasSuffix(name, "FragmentDoc") {
		return
	}
	value := declarations[0].Initializer()
	if apolloTemplate(value, documents) {
		documents[name] = true
		return
	}
	if value == nil || !ast.IsAsExpression(value) || !strings.HasPrefix(tsx.Text(source, value.Type()), "DocumentNode<") {
		return
	}
	inner := value.Expression()
	if !ast.IsAsExpression(inner) || inner.Type().Kind != ast.KindUnknownKeyword || !ast.IsObjectLiteralExpression(inner.Expression()) {
		return
	}
	var document, definitions bool
	for _, field := range inner.Expression().Properties() {
		if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) {
			return
		}
		switch field.Name().Text() {
		case "kind":
			document = ast.IsStringLiteral(field.Initializer()) && field.Initializer().Text() == "Document"
		case "definitions":
			definitions = ast.IsArrayLiteralExpression(field.Initializer())
		}
	}
	if document && definitions {
		documents[name] = true
	}
}

func generatedApolloResult(source *ast.SourceFile, alias *ast.Node, documents map[string]bool, hooks map[string]*ast.Node) bool {
	name := strings.TrimSuffix(alias.Name().Text(), "Result")
	operation, hook := strings.CutSuffix(name, "Hook")
	function := hooks["use"+operation]
	if function == nil {
		return false
	}
	body := tsx.Statements(function.Body())
	if len(body) != 2 || !ast.IsReturnStatement(body[1]) {
		return false
	}
	for _, kind := range []string{"SuspenseQuery", "LazyQuery", "Query", "Mutation", "Subscription"} {
		base, match := strings.CutSuffix(operation, kind)
		if !match || !documents[base+"Document"] {
			continue
		}
		dataType := base + strings.TrimPrefix(strings.TrimPrefix(kind, "Lazy"), "Suspense")
		call := strings.Join(strings.Fields(tsx.Text(source, body[1])), "")
		if call != "returnApollo.use"+kind+"<"+dataType+","+dataType+"Variables>("+base+"Document,options);" {
			return false
		}
		value := strings.Join(strings.Fields(tsx.Text(source, alias.Type())), "")
		if hook {
			return value == "ReturnType<typeofuse"+operation+">"
		}
		return value == "Apollo."+kind+"Result<"+operation+","+operation+"Variables>"
	}
	return false
}
