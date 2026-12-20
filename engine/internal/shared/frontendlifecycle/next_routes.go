// Port of lib/performance/frontend/seo/next-routes.ts.
package frontendlifecycle

// Where a file sits in a Next.js app: an App Router page, the App Router root layout, a Pages Router
// page or one of the Pages Router document shells. The SEO rules only look at files Next serves as routes.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var appPage = jsre.MustCompile(`^((?:src\/)?app)\/(?:(.*)\/)?page\.[cm]?[jt]sx?$`, "i")
var appRootLayout = jsre.MustCompile(`^(?:src\/)?app\/layout\.[cm]?[jt]sx?$`, "i")
var pagesRoute = jsre.MustCompile(`^(?:src\/)?pages\/(.+)\.[cm]?[jt]sx?$`, "i")
var pagesShell = jsre.MustCompile(`^(?:src\/)?pages\/_(?:app|document)\.[cm]?[jt]sx?$`, "i")

// Private folders (`_components`), parallel slots (`@modal`) and intercepting routes (`(.)photo`)
// are not standalone URLs a crawler lands on.
var nonRouteSegment = jsre.MustCompile(`^(?:_|@|\(\.)`, "")

// Signed-in or transactional areas, where server-rendered content does not matter for search.
var privateSegment = jsre.MustCompile(
	`^(?:admin|dashboard|account|accounts|settings|preferences|profile|me|login|logout|signin|sign-in|signup|sign-up|register|auth|checkout|cart|billing|internal|console|portal|studio|onboarding)$`,
	"i",
)

// routeGroup is the `/^\((.*)\)$/` of hasPrivateSegment.
var routeGroup = jsre.MustCompile(`^\((.*)\)$`, "")

// NextRouteInfo is the TS interface NextRoute (the function nextRoute keeps the exported name NextRoute).
type NextRouteInfo struct {
	// Router is "app" or "pages".
	Router   string
	Segments []string
	// AppDirectory is the absolute `app` directory, for App Router pages (empty is the TS undefined).
	AppDirectory string
}

// NextRoute returns nil where the TS returns undefined.
func NextRoute(fileSystem vfs.FS, sourceFile *ast.SourceFile) *NextRouteInfo {
	scoped := PackagePath(fileSystem, sourceFile.FileName())
	if appMatch := appPage.Exec(scoped); appMatch != nil {
		directory, _ := appMatch.Group(2)
		segments := []string{}
		for segment := range strings.SplitSeq(directory, "/") {
			if segment != "" {
				segments = append(segments, segment)
			}
		}
		for _, segment := range segments {
			if nonRouteSegment.Test(segment) {
				return nil
			}
		}
		if !sharedmisc.PackageUsesNext(fileSystem, sourceFile.FileName()) {
			return nil
		}
		fileName := system.NormalizeSlashes(resolvePath(fileSystem, sourceFile.FileName()))
		appRoot, _ := appMatch.Group(1)
		appDirectory := fileName[:len(fileName)-len(scoped)] + appRoot
		return &NextRouteInfo{Router: "app", Segments: segments, AppDirectory: appDirectory}
	}
	pagesMatch := pagesRoute.Exec(scoped)
	if pagesMatch == nil {
		return nil
	}
	route, _ := pagesMatch.Group(1)
	segments := strings.Split(route, "/")
	if segments[0] == "api" {
		return nil
	}
	for _, segment := range segments {
		if strings.HasPrefix(segment, "_") {
			return nil
		}
	}
	if !sharedmisc.PackageUsesNext(fileSystem, sourceFile.FileName()) {
		return nil
	}
	if segments[len(segments)-1] == "index" {
		segments = segments[:len(segments)-1]
	}
	return &NextRouteInfo{Router: "pages", Segments: segments}
}

// Route groups such as `(dashboard)` count by their inner name.
func HasPrivateSegment(segments []string) bool {
	for _, segment := range segments {
		inner := routeGroup.Replace(segment, func(match *jsre.Match) string {
			group, _ := match.Group(1)
			return group
		})
		if privateSegment.Test(inner) {
			return true
		}
	}
	return false
}

func IsPrivateRoute(route *NextRouteInfo) bool {
	return HasPrivateSegment(route.Segments)
}

// A package folder such as `apps/dashboard` or `packages/admin` is a signed-in app as a whole.
func InPrivatePackage(fileSystem vfs.FS, fileName string) bool {
	root, found := NearestPackageRoot(fileSystem, tspath.GetDirectoryPath(resolvePath(fileSystem, fileName)))
	return found && HasPrivateSegment([]string{tspath.GetBaseFileName(root)})
}

// The root layout and the Pages Router `_app`/`_document` wrap every route of the site.
func IsSiteWideShell(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	scoped := PackagePath(fileSystem, sourceFile.FileName())
	return (appRootLayout.Test(scoped) || pagesShell.Test(scoped)) && sharedmisc.PackageUsesNext(fileSystem, sourceFile.FileName())
}

func functionWithBody(expression *ast.Node) *ast.Node {
	target := sharedmisc.UnwrapExpression(expression)
	if target != nil && (ast.IsArrowFunction(target) || ast.IsFunctionExpression(target)) && target.Body() != nil {
		return target
	}
	return nil
}

// TopLevelFunction returns the FunctionLikeDeclaration or nil.
func TopLevelFunction(sourceFile *ast.SourceFile, name string) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == name && statement.Body() != nil {
			return statement
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name {
				return functionWithBody(declaration.Initializer())
			}
		}
	}
	return nil
}

// The component a route file default-exports: `export default function Page()`, an inline arrow,
// or a top-level function or const arrow named by `export default Page`.
func DefaultExportedComponent(sourceFile *ast.SourceFile) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsFunctionDeclaration(statement) {
			if coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(statement), ast.ModifierFlagsDefault) && statement.Body() != nil {
				return statement
			}
			continue
		}
		if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
			continue
		}
		exported := sharedmisc.UnwrapExpression(statement.Expression())
		if ast.IsIdentifier(exported) {
			return TopLevelFunction(sourceFile, exported.Text())
		}
		return functionWithBody(exported)
	}
	return nil
}
