// Port of lib/performance/frontend/seo/angular-routes.ts.
package evidencefrontendseo

// angular-route-missing-title: an Angular route that renders a page without a title while other routes in the
// same table set one. The Router's title strategy only writes the document title for routes that define one, so
// navigating to this route keeps the previous page's title, and a server-rendered response carries none of its own.
import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/frontendlifecycle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const ruleID = "angular-route-missing-title"
const routerModule = "@angular/router"

func isRouterImport(name *ast.Node, exported string, typeChecker *checker.Checker) bool {
	binding := securitybindings.ImportedFrom(name, typeChecker)
	return binding != nil && binding.Module == routerModule && binding.Exported != nil && *binding.Exported == exported
}

// Routes or Route[] imported from the Angular router.
func isRoutesType(typeNode *ast.Node, typeChecker *checker.Checker) bool {
	if typeNode == nil {
		return false
	}
	if ast.IsTypeReferenceNode(typeNode) {
		return isRouterImport(typeNode.AsTypeReferenceNode().TypeName, "Routes", typeChecker)
	}
	if !ast.IsArrayTypeNode(typeNode) {
		return false
	}
	element := typeNode.AsArrayTypeNode().ElementType
	return ast.IsTypeReferenceNode(element) && isRouterImport(element.AsTypeReferenceNode().TypeName, "Route", typeChecker)
}

// provideRouter(routes), RouterModule.forRoot(routes) or RouterModule.forChild(routes).
func isRouterConfigCall(call *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		return isRouterImport(callee, "provideRouter", typeChecker)
	}
	return ast.IsPropertyAccessExpression(callee) &&
		(callee.Name().Text() == "forRoot" || callee.Name().Text() == "forChild") &&
		isRouterImport(sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression())), "RouterModule", typeChecker)
}

// An array the Angular router reads as a route table: annotated Routes, checked with satisfies Routes, or
// passed straight to the router's configuration.
func isRouteTable(array *ast.Node, typeChecker *checker.Checker) bool {
	child, parent := array, tsx.Parent(array)
	for ast.IsParenthesizedExpression(parent) {
		child, parent = parent, tsx.Parent(parent)
	}
	if ast.IsVariableDeclaration(parent) {
		return tsx.Unreparse(parent.Initializer()) == child && isRoutesType(tsx.DeclaredType(parent), typeChecker)
	}
	if ast.IsSatisfiesExpression(parent) || ast.IsAsExpression(parent) {
		return isRoutesType(tsx.DeclaredType(parent), typeChecker)
	}
	return ast.IsCallExpression(parent) && len(tsx.Arguments(parent)) > 0 &&
		tsx.Unreparse(tsx.Arguments(parent)[0]) == child && isRouterConfigCall(parent, typeChecker)
}

// The entry's statically named properties, or undefined when a spread, a computed key or a method makes it unclear.
func routeProperties(entry *ast.Node) map[string]*ast.Node {
	properties := make(map[string]*ast.Node)
	for _, property := range entry.Properties() {
		var value *ast.Node
		if ast.IsPropertyAssignment(property) {
			value = sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		} else if ast.IsShorthandPropertyAssignment(property) {
			value = property.Name()
		}
		if value == nil || property.Name() == nil {
			return nil
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok || name == "" {
			return nil
		}
		properties[name] = value
	}
	return properties
}

func setsTitle(title *ast.Node, typeChecker *checker.Checker) bool {
	if title == nil {
		return false
	}
	if ast.IsIdentifier(title) {
		if initializer := sharedmisc.ConstInitializer(title, typeChecker); initializer != nil {
			title = initializer
		}
	}
	value := sharedmisc.UnwrapExpression(title)
	if value == nil || ast.IsVoidExpression(value) || value.Kind == ast.KindNullKeyword {
		return false
	}
	if coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return false
	}
	return !ast.IsStringLiteralLike(value) || jskit.Trim(value.Text()) != ""
}

func pathSegments(properties map[string]*ast.Node) []string {
	value := properties["path"]
	if value == nil {
		return []string{}
	}
	if !ast.IsStringLiteralLike(value) {
		return nil
	}
	// An empty path has no segments but is still a path: nil would stand for "unreadable".
	segments := strings.FieldsFunc(value.Text(), func(character rune) bool { return character == '/' })
	if segments == nil {
		return []string{}
	}
	return segments
}

type routeTree struct {
	titled   int
	untitled *jskit.Set[*ast.Node]
}

func childArray(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	children := value
	if value != nil && ast.IsIdentifier(value) {
		children = sharedmisc.ConstInitializer(value, typeChecker)
	}
	if children != nil && ast.IsArrayLiteralExpression(children) && ast.GetSourceFileOfNode(children) == ast.GetSourceFileOfNode(value) {
		return children
	}
	return nil
}

// Collects the page entries no title reaches: the Router takes the deepest title on the active branch, so a
// parent's title covers its children.
func collectRoutes(array *ast.Node, tree *routeTree, typeChecker *checker.Checker) {
	type conditions struct {
		inheritedTitle, inheritedPrivate bool
	}
	type branch struct {
		entries []*ast.Node
		conditions
	}
	pending := []branch{{entries: array.Elements()}}
	// Multiple routes can reuse the same table. Only the two inherited conditions change its findings.
	visited := map[*ast.Node]map[conditions]bool{array: {{}: true}}
	for len(pending) > 0 {
		current := &pending[len(pending)-1]
		if len(current.entries) == 0 {
			pending = pending[:len(pending)-1]
			continue
		}
		entry := sharedmisc.UnwrapExpression(tsx.Unreparse(current.entries[0]))
		current.entries = current.entries[1:]
		if !ast.IsObjectLiteralExpression(entry) {
			continue
		}
		properties := routeProperties(entry)
		if properties == nil {
			continue
		}
		segments := pathSegments(properties)
		// Secondary outlets have their own router subtree; their title and children are not part of primary-outlet page titles.
		if segments == nil || properties["outlet"] != nil {
			continue
		}
		titled := setsTitle(properties["title"], typeChecker)
		privateRoute := current.inheritedPrivate || frontendlifecycle.HasPrivateSegment(segments)
		children := properties["children"]
		nested := childArray(children, typeChecker)
		if nested != nil {
			// A custom title strategy may read a title from a key under data.
			inheritedTitle := current.inheritedTitle || titled || properties["data"] != nil
			state := conditions{inheritedTitle, privateRoute}
			if !visited[nested][state] {
				if visited[nested] == nil {
					visited[nested] = make(map[conditions]bool)
				}
				visited[nested][state] = true
				pending = append(pending, branch{nested.Elements(), state})
			}
		}
		// A redirect, a lazy child table or a secondary outlet isn't a page of its own.
		publicRoute := !privateRoute && properties["redirectTo"] == nil && properties["loadChildren"] == nil && !slices.Contains(segments, "**")
		isPage := publicRoute && children == nil && (properties["component"] != nil || properties["loadComponent"] != nil)
		if publicRoute && (isPage || nested != nil) && titled {
			tree.titled++
		}
		if isPage && !current.inheritedTitle && !titled && properties["data"] == nil {
			tree.untitled.Add(entry)
		}
	}
}

// Names of tables used as another route's children in this file: the parent's title and path reach them.
func childTableNames(sourceFile *ast.SourceFile) map[string]bool {
	names := make(map[string]bool)
	collections.WalkAll(sourceFile.AsNode(), func(node *ast.Node) {
		if ast.IsShorthandPropertyAssignment(node) && node.Name().Text() == "children" {
			names[node.Name().Text()] = true
		}
		if !ast.IsPropertyAssignment(node) {
			return
		}
		if name, ok := coresyntaxast.StaticPropertyName(node.Name(), nil); !ok || name != "children" {
			return
		}
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Initializer()))
		if ast.IsIdentifier(value) {
			names[value.Text()] = true
		}
	})
	return names
}

// The variable a route table initializes, such as children in const children: Routes = [...].
func tableName(array *ast.Node) string {
	parent := tsx.Parent(array)
	for ast.IsParenthesizedExpression(parent) || ast.IsSatisfiesExpression(parent) || ast.IsAsExpression(parent) {
		parent = tsx.Parent(parent)
	}
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return parent.Name().Text()
	}
	return ""
}

func CheckAngularRouteTitles(sourceFile *ast.SourceFile, context *rule.Context) {
	if !strings.Contains(sourceFile.Text(), routerModule) || frontendlifecycle.InPrivatePackage(context.FS(), sourceFile.FileName()) {
		return
	}
	childTables := childTableNames(sourceFile)
	collections.WalkAll(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsArrayLiteralExpression(node) || !isRouteTable(node, context.Checker) {
			return
		}
		if name := tableName(node); name != "" && childTables[name] {
			return
		}
		tree := routeTree{untitled: jskit.NewSet[*ast.Node]()}
		collectRoutes(node, &tree, context.Checker)
		// A table where no route sets a title names its pages some other way (the Title service in each component).
		if tree.titled == 0 {
			return
		}
		for _, entry := range tree.untitled.Values() {
			context.Report(entry, ruleID,
				"This route renders a page but sets no `title`, while other routes in the table do. The Router only updates the document title for routes that define one, so navigating here keeps the previous page's title and a server-rendered response has none of its own. Add `title: '…'` (or a title resolver) to the route.",
				"", nil)
		}
	})
}
