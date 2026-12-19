// Port of lib/performance/orm/instance-load-then-save.ts.
package orminstance

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormtypeorm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// A Sequelize or Mongoose record loaded by key only to change a few scalar fields
// and `save()` it, which costs a read and a write where one UPDATE would do. Instance hooks, save
// middleware, custom validators, optimistic versioning and virtual fields make `save()` do more than
// the write, so any of them in the project keeps the rule quiet.
const instanceRuleID = "orm-load-then-save"

type ormFlavor struct {
	packages []string
	loads    []string
	// Anything in the project that makes `save()` differ from a plain update.
	saveExtras *jsre.Regexp
	skipped    string
}

var sequelize = &ormFlavor{
	packages:   sequelizePackages,
	loads:      []string{"findByPk", "findOne"},
	saveExtras: jsre.MustCompile(`\b(?:before|after)(?:Save|Update|BulkUpdate|Upsert|Validate|Find(?:AfterExpandIncludeAll|AfterOptions)?)\b|\b(?:addHook|addScope)(?:['"]\s*\])?\s*(?:\(|\.\s*(?:bind|call|apply)\s*\()|\bhooks['"]?\s*:|\bversion['"]?\s*:\s*(?:true\b|['"])`, "i"),
	skipped:    "Instance hooks such as beforeUpdate and beforeSave will not run.",
}

var mongoose = &ormFlavor{
	packages:   []string{"mongoose"},
	loads:      []string{"findById", "findOne"},
	saveExtras: jsre.MustCompile(`\.(?:pre|post)\s*\(\s*(?:\[[^\]]*?)?['"](?:init|save|validate|find(?:One)?|update(?:One|Many))['"]|\.path\s*\([^)]*\)\s*\.validate\s*\(|\bvalidate\s*:|\brequired\s*:\s*(?:function\b|\()|\boptimisticConcurrency['"]?\s*:\s*(?:true\b|\[)`, ""),
	skipped:    "save() middleware will not run.",
}

type recordLoad struct {
	flavor          *ormFlavor
	model, argument *ast.Node
	method          string
}

func onlyWhere(options *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(options)
	if !ast.IsObjectLiteralExpression(value) || len(value.Properties()) != 1 {
		return false
	}
	property := value.Properties()[0]
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return false
	}
	name, _ := perfanalysis.PropertyName(property)
	return name == "where"
}

// `const x = await Model.findByPk(id)` / `Model.findOne(filter)` / `Model.findById(id)`.
func loadOf(statement *ast.Node, name string, context *rule.Context) *recordLoad {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if list.Flags&ast.NodeFlagsConst == 0 || len(declarations) != 1 {
		return nil
	}
	declaration := declarations[0]
	if tsx.DeclaredType(declaration) != nil || declaration.Initializer() == nil ||
		!ast.IsIdentifier(declaration.Name()) || declaration.Name().Text() != name {
		return nil
	}
	awaited := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := sharedmisc.UnwrapExpression(awaited.Expression())
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(tsx.Unreparse(callee.Expression())) {
		return nil
	}
	method := callee.Name().Text()
	argument := tsx.Unreparse(tsx.Arguments(call)[0])
	for _, flavor := range []*ormFlavor{sequelize, mongoose} {
		if !slices.Contains(flavor.loads, method) || !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, flavor.packages) {
			continue
		}
		// A Sequelize findOne with options beyond `where` (a lock, a transaction) loads on purpose.
		if flavor == sequelize && method == "findOne" && !onlyWhere(argument) {
			return nil
		}
		return &recordLoad{flavor: flavor, model: tsx.Unreparse(callee.Expression()), argument: argument, method: method}
	}
	return nil
}

func isRecordGuard(statement *ast.Node, record string) bool {
	if ormtypeorm.NullGuardOf(statement, record) != nil {
		return true
	}
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	condition := sharedmisc.UnwrapExpression(statement.Expression())
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsEqualsToken && binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	identifier, other := sharedmisc.UnwrapExpression(binary.Left), sharedmisc.UnwrapExpression(binary.Right)
	if identifier.Kind == ast.KindNullKeyword {
		identifier, other = other, identifier
	}
	if !ast.IsIdentifier(identifier) || identifier.Text() != record || other.Kind != ast.KindNullKeyword {
		return false
	}
	exit := statement.AsIfStatement().ThenStatement
	if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
		exit = tsx.Statements(exit)[0]
	}
	return ast.IsThrowStatement(exit) || ast.IsReturnStatement(exit)
}

type saveShape struct {
	*recordLoad
	record               string
	recordNode, saveName *ast.Node
	steps                []*model.UpdateStep
}

// `const x = await Model.load(..); guards and field writes; await x.save();`, with `x` used nowhere else.
func loadThenSave(call *ast.Node, context *rule.Context) *saveShape {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "save" || len(tsx.Arguments(call)) != 0 {
		return nil
	}
	record := tsx.Unreparse(callee.Expression())
	awaited := tsx.Parent(call)
	if !ast.IsIdentifier(record) || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	saveStatement := tsx.Parent(awaited)
	if !ast.IsExpressionStatement(saveStatement) || !ast.IsBlock(tsx.Parent(saveStatement)) {
		return nil
	}
	statements := tsx.Statements(tsx.Parent(saveStatement))
	var steps []*model.UpdateStep
	guards := 0
	guardedBeforeFirstWrite := false
	for index := slices.Index(statements, saveStatement) - 1; index >= 0; index-- {
		statement := statements[index]
		if load := loadOf(statement, record.Text(), context); load != nil {
			used := len(steps) + guards + 2
			if (guards > 0 && !guardedBeforeFirstWrite) || ormtypeorm.Mentions(ormtypeorm.ContainerOf(statement), record.Text()) != used {
				return nil
			}
			slices.Reverse(steps)
			return &saveShape{recordLoad: load, record: record.Text(), recordNode: record, steps: steps, saveName: callee.Name()}
		}
		step := ormtypeorm.StepOf(statement, record.Text())
		if ormtypeorm.Mentions(statement, record.Text()) != 1 {
			return nil
		}
		if step != nil {
			steps = append(steps, step)
			guardedBeforeFirstWrite = false
		} else if isRecordGuard(statement, record.Text()) {
			guards++
			guardedBeforeFirstWrite = true
		} else {
			return nil
		}
	}
	return nil
}

// A value that Mongoose can omit from an update must not be rendered as a $set.
func mayHaveType(valueType *checker.Type, flags checker.TypeFlags) bool {
	if valueType.IsUnion() {
		for _, member := range valueType.Types() {
			if mayHaveType(member, flags) {
				return true
			}
		}
		return false
	}
	return valueType.Flags()&flags != 0
}

func stepAllowed(step *model.UpdateStep, flavor *ormFlavor, attributes *ast.Node, virtuals map[string]bool, context *rule.Context) bool {
	typeChecker := context.Checker
	var declarations []*ast.Node
	if symbol := perfanalysis.ResolvedSymbol(step.Access.Name(), typeChecker); symbol != nil {
		declarations = symbol.Declarations
	}
	typed := false
	for _, declaration := range declarations {
		if flavor == sequelize && ast.IsPropertyDeclaration(declaration) &&
			ast.GetCombinedModifierFlags(declaration)&(ast.ModifierFlagsAmbient|ast.ModifierFlagsAbstract) == 0 {
			return false
		}
		typed = typed || ast.IsPropertyDeclaration(declaration) || ast.IsPropertySignatureDeclaration(declaration)
	}
	counter := step.Kind != model.UpdateStepKindSet
	property, unknown := coresyntaxast.EffectiveProperty(attributes, step.Field, nil, 0)
	if property == nil || unknown || !ast.IsPropertyAssignment(property) {
		return false
	}
	attribute := sharedmisc.UnwrapExpression(property.Initializer())
	if ast.IsObjectLiteralExpression(attribute) {
		for _, key := range []string{"get", "set", "validate"} {
			if hasEffectiveProperty(attribute, key) {
				return false
			}
		}
	}
	if flavor == mongoose {
		if !typed || counter || virtuals[step.Field] || !mongooseFieldAllowed(attribute, typeChecker) {
			return false
		}
	} else {
		if !sequelizeFieldAllowed(attribute, step, typeChecker) {
			return false
		}
		for _, declaration := range declarations {
			if ast.IsGetAccessorDeclaration(declaration) || ast.IsSetAccessorDeclaration(declaration) || len(perfanalysis.DecoratorsOf(declaration)) > 0 {
				return false
			}
		}
	}
	if counter && typed && !ormtypeorm.IsNumeric(typeChecker.GetTypeAtLocation(step.Access)) {
		return false
	}
	var value *checker.Type
	if step.Value != nil {
		value = typeChecker.GetTypeAtLocation(step.Value)
	}
	if counter {
		return value == nil || ormtypeorm.IsNumeric(value)
	}
	prohibitUndefined := flavor == mongoose
	if !prohibitUndefined && ast.IsObjectLiteralExpression(attribute) {
		_, unknown := coresyntaxast.EffectiveProperty(attribute, "allowNull", nil, 0)
		prohibitUndefined = !unknown && changesOption(attribute, "allowNull", ast.KindTrueKeyword)
	}
	return value != nil && ormtypeorm.IsScalarValue(value) &&
		(!prohibitUndefined || !mayHaveType(value, checker.TypeFlagsUndefined|checker.TypeFlagsVoid))
}

func mongooseFieldAllowed(attribute *ast.Node, typeChecker *checker.Checker) bool {
	return isPlainMongooseAttribute(attribute, typeChecker) &&
		(!ast.IsObjectLiteralExpression(attribute) || !changesOption(attribute, "required", ast.KindFalseKeyword))
}

func isPrimaryKeyAttribute(attribute *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(attribute) {
		return false
	}
	primaryKey, unknown := coresyntaxast.EffectiveProperty(attribute, "primaryKey", nil, 0)
	return unknown || primaryKey != nil && (!ast.IsPropertyAssignment(primaryKey) ||
		sharedmisc.UnwrapExpression(primaryKey.Initializer()).Kind != ast.KindFalseKeyword)
}

func sequelizeFieldAllowed(attribute *ast.Node, step *model.UpdateStep, typeChecker *checker.Checker) bool {
	counter := step.Kind != model.UpdateStepKindSet
	if isPrimaryKeyAttribute(attribute) || !isScalarAttribute(attribute, counter, typeChecker) {
		return false
	}
	if !counter {
		return true
	}
	if !ast.IsObjectLiteralExpression(attribute) {
		return false
	}
	nullable, unknown := coresyntaxast.EffectiveProperty(attribute, "allowNull", nil, 0)
	return nullable != nil && !unknown && ast.IsPropertyAssignment(nullable) &&
		sharedmisc.UnwrapExpression(nullable.Initializer()).Kind == ast.KindFalseKeyword
}

func parameterIsStable(parameter *ast.Node, typeChecker *checker.Checker) bool {
	name := parameter.Name()
	if !ast.IsIdentifier(name) {
		return false
	}
	symbol := perfanalysis.ResolvedSymbol(name, typeChecker)
	if symbol == nil {
		return false
	}
	var writes func(*ast.Node) bool
	writes = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != name && node.Text() == name.Text() && ast.IsAssignmentTarget(node) {
			var target *ast.Symbol
			if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
				target = typeChecker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				target = perfanalysis.ResolvedSymbol(node, typeChecker)
			}
			if target == symbol {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, writes)
	}
	return !writes(tsx.Parent(parameter))
}

// Keep snippets on one line and omit literals other than ordinary unit counter steps.
func displayValue(expression *ast.Node, typeChecker *checker.Checker, numeric bool) string {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		if symbol := perfanalysis.ResolvedSymbol(value, typeChecker); symbol != nil {
			declaration := symbol.ValueDeclaration
			if declaration != nil && ((ast.IsParameterDeclaration(declaration) && parameterIsStable(declaration, typeChecker)) ||
				(ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration))) {
				return value.Text()
			}
		}
	}
	if numeric && ast.IsNumericLiteral(value) && value.Text() == "1" {
		return value.Text()
	}
	return ""
}

type updateEntryList struct {
	sets, counters []string
	exactValues    bool
}

func updateEntries(steps []*model.UpdateStep, typeChecker *checker.Checker) *updateEntryList {
	fields := make(map[string]bool)
	entries := &updateEntryList{exactValues: true}
	for _, step := range steps {
		if fields[step.Field] {
			return nil
		}
		fields[step.Field] = true
		counter := step.Kind != model.UpdateStepKindSet
		value := "1"
		if step.Value != nil {
			value = displayValue(step.Value, typeChecker, counter)
		}
		if value == "" {
			entries.exactValues = false
		}
		entry := step.Field
		if !counter {
			if value != "" && value != step.Field {
				entry += ": " + value
			}
			entries.sets = append(entries.sets, entry)
		} else {
			signed := value
			if step.Kind == model.UpdateStepKindDecrement {
				if value == "1" {
					signed = "-1"
				} else {
					signed = "-(" + value + ")"
				}
			}
			if value != "" {
				entry += ": " + signed
			}
			entries.counters = append(entries.counters, entry)
		}
	}
	return entries
}

func reusableKey(valueType *checker.Type) bool {
	if valueType.IsUnion() {
		for _, member := range valueType.Types() {
			if !reusableKey(member) {
				return false
			}
		}
		return true
	}
	const primitive = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsBooleanLike
	return valueType.Flags()&primitive != 0
}

const writeConditions = "Use a changed-value predicate only when no-op behavior may be decided at write time. Retain the lookup and save when a no-op must preserve concurrent changes after the row was loaded"

const preserveFinderPredicates = "If replacing the save, scope the write to the complete primary key of the selected row and retain its original finder predicates, including authorization conditions."

func rewrite(load *saveShape, entries *updateEntryList, context *rule.Context, singlePrimaryKey, timestampsDisabled bool) string {
	modelName := context.NodeText(load.model)
	input := ""
	if reusableKey(context.Checker.GetTypeAtLocation(load.argument)) {
		input = displayValue(load.argument, context.Checker, false)
	}
	if load.flavor == mongoose {
		if !timestampsDisabled {
			return "retain the lookup and save to preserve the timestamp behavior of unchanged and concurrently modified documents"
		}
		const missingRow = "Check matchedCount when the document is missing. Retain the lookup and save if a no-op must preserve a concurrent change from the loaded value. " + writeConditions
		if load.method == "findOne" {
			return "retain the lookup and save. " + preserveFinderPredicates
		}
		keepLookup := input == "" || !entries.exactValues
		id := input
		if keepLookup {
			id = load.record + "._id"
		}
		if !entries.exactValues {
			return "retain the lookup and use updateOne scoped to " + id + " with the existing assignment values and runValidators enabled. " + missingRow
		}
		update := "`" + modelName + ".updateOne({ _id: " + id + " }, { $set: { " + strings.Join(entries.sets, ", ") + " } }, { runValidators: true })`"
		if keepLookup {
			return "keep the lookup and target its document with " + update + ". " + missingRow
		}
		return update + " is one write. " + missingRow
	}
	return sequelizeRewrite(load.method, entries, modelName, input, singlePrimaryKey, timestampsDisabled)
}

func sequelizeRewrite(method string, entries *updateEntryList, modelName, input string, singlePrimaryKey, timestampsDisabled bool) string {
	if method == "findOne" {
		return "retain the lookup and save. " + preserveFinderPredicates
	}
	if input == "" || !singlePrimaryKey {
		return "retain the lookup and scope any replacement write to the primary key of the selected row. Use its complete primary key"
	}
	const missingRow = "Check missing rows using a reliable matched-row count"
	if !entries.exactValues {
		return "review a single primary-key write using the existing values and preserving their evaluation order. " + missingRow
	}
	where := "{ where: { [" + modelName + ".primaryKeyAttribute]: " + input + " } }"
	if !timestampsDisabled {
		advice := "consider a write using " + where + ". To preserve load-time timestamp behavior, retain the lookup and save. " + missingRow
		if len(entries.sets) > 0 {
			advice += ". " + writeConditions
		}
		return advice
	}
	if len(entries.counters) > 0 {
		return sequelizeCounterAdvice(entries.sets, entries.counters, modelName, where) + " " + missingRow
	}
	guardedWhere := "{ where: { [Op.and]: [{ [" + modelName + ".primaryKeyAttribute]: " + input + " }, changedValuePredicate] } }"
	return "`" + modelName + ".update({ " + strings.Join(entries.sets, ", ") + " }, " + guardedWhere + ")` writes without the read when you import Op and supply a changed-value predicate. Zero matched rows can mean either missing or unchanged. Retain the lookup and save when you must distinguish these cases. " + writeConditions
}

func sequelizeCounterAdvice(sets, counters []string, modelName, where string) string {
	if len(sets) > 0 {
		return "review one database update with the assignments { " + strings.Join(sets, ", ") + " } and signed adjustments { " + strings.Join(counters, ", ") + " } using " + where + ". Apply adjustments independently of the assignment comparison. Retain the lookup and save when an unchanged assignment must preserve concurrent changes."
	}
	return "`" + modelName + ".increment({ " + strings.Join(counters, ", ") + " }, " + where + ")` writes without the read."
}

type writeSupport struct {
	singlePrimaryKey, timestampsDisabled bool
}

func supportedSequelizeWrite(shape *saveShape, context *rule.Context) *writeSupport {
	definition := sequelizeDefinition(shape.model, context)
	if definition == nil {
		return nil
	}
	attributes, options := definition.attributes, definition.options
	if changesOption(options, "version", ast.KindFalseKeyword) || changesOption(options, "paranoid", ast.KindFalseKeyword) {
		return nil
	}
	if options != nil && ast.IsObjectLiteralExpression(options) {
		for _, key := range []string{"validate", "defaultScope", "hooks", "getterMethods", "setterMethods"} {
			if hasEffectiveProperty(options, key) {
				return nil
			}
		}
	}
	typeChecker := context.Checker
	validate := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(shape.recordNode), "validate")
	if validate != nil {
		for _, declaration := range validate.Declarations {
			name, _ := perfanalysis.PackageOf(declaration)
			if !slices.Contains(sequelizePackages, name) {
				return nil
			}
		}
	}
	timestampsDisabled := false
	if options != nil && ast.IsObjectLiteralExpression(options) {
		timestamps, unknown := coresyntaxast.EffectiveProperty(options, "timestamps", nil, 0)
		timestampsDisabled = timestamps != nil && !unknown && ast.IsPropertyAssignment(timestamps) &&
			sharedmisc.UnwrapExpression(timestamps.Initializer()).Kind == ast.KindFalseKeyword
	}
	singlePrimaryKey := hasSinglePrimaryKey(attributes, typeChecker)
	if hasOpaqueSequelizeValidation(attributes, typeChecker, nil) {
		return nil
	}
	for _, step := range shape.steps {
		if !stepAllowed(step, shape.flavor, attributes, nil, context) {
			return nil
		}
	}
	return &writeSupport{singlePrimaryKey: singlePrimaryKey, timestampsDisabled: timestampsDisabled}
}

func supportedMongooseWrite(shape *saveShape, context *rule.Context) *writeSupport {
	definition := mongooseDefinition(shape.model, context)
	if definition == nil {
		return nil
	}
	for _, step := range shape.steps {
		if step.Field == "_id" || !stepAllowed(step, shape.flavor, definition.fields, definition.virtuals, context) {
			return nil
		}
	}
	return &writeSupport{timestampsDisabled: !definition.timestampsEnabled}
}

// Check is check of instance-load-then-save.ts (orm-load-then-save).
func Check(call *ast.Node, context *rule.Context) {
	shape := loadThenSave(call, context)
	if shape == nil || len(shape.steps) == 0 || enclosingIteration(call) {
		return
	}
	flavor := shape.flavor
	if !perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(call.Expression()), context.Checker, flavor.packages) {
		return
	}
	if programSourceMatches(context.Program, flavor.saveExtras) {
		return
	}
	involvedMethods := jskit.NewSet(shape.method)
	if flavor == mongoose {
		involvedMethods.Add("updateOne")
	} else {
		for _, step := range shape.steps {
			if step.Kind == model.UpdateStepKindSet {
				involvedMethods.Add("update")
			} else {
				involvedMethods.Add("increment")
			}
		}
	}
	if shape.method == "findByPk" || shape.method == "findById" {
		involvedMethods.Add("findOne")
	}
	if flavor == sequelize {
		involvedMethods.Add("findAll")
	}
	modelType := context.Checker.GetTypeAtLocation(shape.model)
	for _, method := range involvedMethods.Values() {
		property := context.Checker.GetPropertyOfType(modelType, method)
		if property == nil {
			continue
		}
		for _, declaration := range property.Declarations {
			name, _ := perfanalysis.PackageOf(declaration)
			if !slices.Contains(flavor.packages, name) {
				return
			}
		}
	}
	if hasRuntimeModelOverrides(shape.model, context, flavor.packages, involvedMethods) {
		return
	}
	var storage *writeSupport
	if flavor == sequelize {
		storage = supportedSequelizeWrite(shape, context)
	} else {
		storage = supportedMongooseWrite(shape, context)
	}
	if storage == nil {
		return
	}
	entries := updateEntries(shape.steps, context.Checker)
	if entries == nil {
		return
	}
	replacement := rewrite(shape, entries, context, storage.singlePrimaryKey, storage.timestampsDisabled)
	if replacement == "" {
		return
	}
	// updateEntries has already rejected duplicate fields.
	fields := make([]string, len(shape.steps))
	for index, step := range shape.steps {
		fields[index] = step.Field
	}
	raceNote := ""
	if len(entries.counters) > 0 {
		raceNote = " The counter change on a loaded value can lose concurrent updates. Replaying a direct increment can apply it again after an ambiguous failure. Use an idempotent operation or keep the original save when retries reuse the loaded instance."
	}
	context.Report(shape.saveName, instanceRuleID,
		"This record is loaded only to change "+strings.Join(fields, ", ")+" and saved, which costs a read and a write; "+replacement+". "+flavor.skipped+" Preserve no-op saves and timestamps for unchanged values."+raceNote,
		"", nil)
}

// Only the presence of an iteration from site-fixes/helpers.ts matters here.
// The fix itself stays in Node.
func enclosingIteration(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		switch current.Kind {
		case ast.KindForOfStatement, ast.KindForInStatement, ast.KindForStatement, ast.KindWhileStatement, ast.KindDoStatement:
			return true
		}
		if ast.IsFunctionLike(current) {
			call := tsx.Parent(current)
			if call == nil || !ast.IsCallExpression(call) || len(tsx.Arguments(call)) == 0 || tsx.Unreparse(tsx.Arguments(call)[0]) != current {
				return false
			}
			callee := tsx.Unreparse(call.Expression())
			if !ast.IsPropertyAccessExpression(callee) {
				return false
			}
			switch callee.Name().Text() {
			case "map", "forEach", "filter", "some", "every", "find", "findIndex", "flatMap", "reduce":
				return true
			}
			return false
		}
	}
	return false
}

var (
	drizzlePrograms  = rule.NewKey[bool]("orminstance.drizzlePrograms")
	drizzleImport    = jsre.MustCompile(`['"]drizzle-orm(?:\/[^'"]*)?['"]`, "")
	lastInsertIDText = jsre.MustCompile(`last_insert_id`, "i")
)

// includesDrizzle is the analyze.ts guard. Accept package signatures or a project import
// when its types are not installed. Cache per compiler snapshot.
func includesDrizzle(context *rule.Context) bool {
	return drizzlePrograms.InProgram(context.Program, func() bool {
		for _, source := range context.Program.TS.GetSourceFiles() {
			if strings.Contains(system.NormalizeSlashes(source.FileName()), "/node_modules/drizzle-orm/") ||
				(!source.IsDeclarationFile && drizzleImport.Test(source.Text())) {
				return true
			}
		}
		return false
	})
}

func init() {
	const unit = "R-perf-orm-instance"
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/last-insert-id#checkLastInsertId", Unit: unit,
		Rules: []string{lastInsertIDRule},
		Node:  func(context *rule.Context, call *ast.Node) { CheckLastInsertId(call, context) },
		Guard: func(context *rule.Context) bool {
			return includesDrizzle(context) && lastInsertIDText.Test(context.Text)
		},
	})
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/offset-pagination#check", Unit: unit,
		Rules: []string{offsetRuleID},
		Node:  func(context *rule.Context, call *ast.Node) { OffsetPaginationCheck(call, context) },
	})
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/mongoose-patterns#check", Unit: unit,
		Rules: []string{uncastIDRule, hydrateRule},
		Node:  func(context *rule.Context, call *ast.Node) { MongoosePatternsCheck(call, context) },
	})
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/instance-load-then-save#check", Unit: unit,
		Rules: []string{instanceRuleID},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	})
}
