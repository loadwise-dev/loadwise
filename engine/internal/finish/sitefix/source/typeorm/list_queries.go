package typeorm

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	pageSizeCap     = 100
	capNote         = "The list now returns at most the first 100 rows. Add a stable order and paging parameters (or a cursor) so callers can read the rest, and check callers that expect every row."
	smallJSONReason = "The column's name suggests a small JSON value, so it may not make the rows heavy."
)

var (
	unboundedListMessageRe = jsre.MustCompile(`has no row limit`, "")
	deepRelationsRe        = jsre.MustCompile(`relation levels deep`, "")
	prismaAdviceRe         = jsre.MustCompile(`\(`+"`select`, or `omit` for the large ones"+`\)`, "")
	wideColumnListRe       = jsre.MustCompile(`loads large columns for every row \(((?:[\w$]+ \([\w[\]]+\)(?:, )?)+)\)`, "")
	versionMajorMinorRe    = jsre.MustCompile(`^(\d+)\.(\d+)`, "")

	typeormFindOptions = jskit.NewSet(
		"where", "order", "relations", "select", "skip", "withDeleted",
		"cache", "lock", "loadEagerRelations", "relationLoadStrategy", "transaction", "comment",
	)
	mongooseQuerySteps = jskit.NewSet("sort", "select", "lean", "populate", "skip", "exec")
)

type reportedCall struct {
	call   *ast.Node
	access *ast.Node
}

func findReportedCall(node *ast.Node) *reportedCall {
	if node == nil {
		return nil
	}
	access := tsx.Parent(node)
	if access == nil || !ast.IsPropertyAccessExpression(access) || access.Name() != node {
		return nil
	}
	call := tsx.Parent(access)
	if call != nil && ast.IsCallExpression(call) && call.Expression() == access {
		return &reportedCall{call: call, access: access}
	}
	return nil
}

func importsPackage(sourceFile *ast.SourceFile, name string) bool {
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(stmt) {
			spec := stmt.AsImportDeclaration().ModuleSpecifier
			if spec != nil && ast.IsStringLiteral(spec) && spec.Text() == name {
				return true
			}
		}
	}
	return false
}

func plainObject(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	literal := ast.SkipOuterExpressions(node, ast.OEKAll)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for _, prop := range literal.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsSpreadAssignment(prop) {
			return nil
		}
	}
	return literal
}

func optionEdit(sourceFile *ast.SourceFile, call *ast.Node, property string) (sitefix.Edit, bool) {
	args := call.Arguments()
	if len(args) == 0 {
		at := call.Expression().End()
		if argList := call.ArgumentList(); argList != nil {
			at = argList.Pos()
		}
		return sitefix.Edit{Start: at, End: at, NewText: "{ " + property + " }"}, true
	}
	if len(args) != 1 {
		return sitefix.Edit{}, false
	}
	options := plainObject(args[0])
	if options == nil {
		return sitefix.Edit{}, false
	}
	return fixkit.AddProperty(sourceFile, options, property), true
}

func isTypeormFind(call *ast.Node, sourceFile *ast.SourceFile) bool {
	if !importsPackage(sourceFile, "typeorm") || importsPackage(sourceFile, "mongoose") {
		return false
	}
	args := call.Arguments()
	if len(args) == 0 {
		return true
	}
	if len(args) != 1 {
		return false
	}
	options := plainObject(args[0])
	if options == nil {
		return false
	}
	for _, prop := range options.AsObjectLiteralExpression().Properties.Nodes {
		name := prop.Name()
		if name == nil || !typeormFindOptions.Has(fixkit.TextOf(sourceFile, name)) {
			return false
		}
	}
	return true
}

func isMongooseFind(call *ast.Node, sourceFile *ast.SourceFile) bool {
	if importsPackage(sourceFile, "typeorm") {
		return false
	}
	next := tsx.Parent(call)
	chained := next != nil && ast.IsPropertyAccessExpression(next) && mongooseQuerySteps.Has(next.Name().Text())
	return chained || importsPackage(sourceFile, "mongoose")
}

func rowCapEdit(reported *reportedCall, sourceFile *ast.SourceFile, rowLimitKey string) (sitefix.Edit, bool) {
	method := reported.access.Name().Text()
	capStr := strconv.Itoa(pageSizeCap)
	if method == "findMany" {
		if rowLimitKey != "take" && rowLimitKey != "limit" {
			return sitefix.Edit{}, false
		}
		return optionEdit(sourceFile, reported.call, rowLimitKey+": "+capStr)
	}
	if method == "findAll" || method == "findAndCountAll" {
		return optionEdit(sourceFile, reported.call, "limit: "+capStr)
	}
	if method != "find" {
		return sitefix.Edit{}, false
	}
	if isTypeormFind(reported.call, sourceFile) {
		return optionEdit(sourceFile, reported.call, "take: "+capStr)
	}
	if isMongooseFind(reported.call, sourceFile) {
		return sitefix.Edit{Start: reported.call.End(), End: reported.call.End(), NewText: ".limit(" + capStr + ")"}, true
	}
	return sitefix.Edit{}, false
}

func findingString(obj *jsv.Object, key string) string {
	s, _ := obj.String(key)
	return s
}

func unboundedListFix(input sitefix.Input) *sitefix.Result {
	if !unboundedListMessageRe.Test(findingString(input.Finding, "message")) {
		return nil
	}
	reported := findReportedCall(input.Node)
	if reported == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	rowLimitKey := findingString(input.Finding, "rowLimitKey")
	edit, ok := rowCapEdit(reported, input.File.Source, rowLimitKey)
	if !ok {
		return nil
	}
	return &sitefix.Result{Edits: []sitefix.Edit{edit}}
}

func versionAtLeast(version string, major, minor int) bool {
	m := versionMajorMinorRe.Exec(version)
	if m == nil {
		return false
	}
	foundMajor, err1 := strconv.Atoi(m.Groups[1])
	foundMinor, err2 := strconv.Atoi(m.Groups[2])
	if err1 != nil || err2 != nil {
		return false
	}
	return foundMajor > major || (foundMajor == major && foundMinor >= minor)
}

func prismaClientVersion(fileName string, load sitefix.Loader) string {
	if load == nil {
		return ""
	}
	for folder := filepath.Dir(fileName); ; folder = filepath.Dir(folder) {
		manifest := load.Load(filepath.Join(folder, "node_modules", "@prisma", "client", "package.json"))
		if manifest != nil {
			var parsed struct {
				Version string `json:"version"`
			}
			if err := json.Unmarshal([]byte(manifest.Text), &parsed); err != nil {
				return ""
			}
			return parsed.Version
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return ""
		}
	}
}

func unreadWideColumns(message string) []string {
	m := wideColumnListRe.Exec(message)
	if m == nil {
		return nil
	}
	parts := strings.Split(m.Groups[1], ", ")
	cols := make([]string, 0, len(parts))
	for _, label := range parts {
		cols = append(cols, strings.SplitN(label, " ", 2)[0])
	}
	return cols
}

func overfetchOmitFix(input sitefix.Input) *sitefix.Result {
	message := findingString(input.Finding, "message")
	contextualReason := findingString(input.Finding, "contextualReason")
	if contextualReason != "" && contextualReason != smallJSONReason {
		return nil
	}
	if deepRelationsRe.Test(message) || !prismaAdviceRe.Test(message) {
		return nil
	}
	columns := unreadWideColumns(message)
	reported := findReportedCall(input.Node)
	if len(columns) == 0 || reported == nil || reported.access.Name().Text() != "findMany" || len(reported.call.Arguments()) != 1 {
		return nil
	}
	options := plainObject(reported.call.Arguments()[0])
	if input.File == nil || input.File.Source == nil || options == nil {
		return nil
	}
	source := input.File.Source
	if !versionAtLeast(prismaClientVersion(source.FileName(), input.Load), 6, 2) {
		return nil
	}
	omittedParts := make([]string, len(columns))
	noteParts := make([]string, len(columns))
	for i, col := range columns {
		omittedParts[i] = col + ": true"
		noteParts[i] = "`" + col + "`"
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.AddProperty(source, options, "omit: { "+strings.Join(omittedParts, ", ")+" }")},
		Note:  "The rows no longer load " + strings.Join(noteParts, ", ") + ", which this function never reads.",
	}
}
