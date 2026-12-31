// The DTO half of the contract check: which classes the controllers use and how to read them.
package contracts

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const forbidNonWhitelisted = "forbidNonWhitelisted"

var relativeImport = jsre.MustCompile(`\bfrom\s+(['"])(\.[^'"\r\n]*)\1`, "g")

func (run *comparisonRun) readDtoSource(file string) (string, bool) {
	text, ok := run.readProjectFile(file)
	if !ok {
		run.skip("Skipped " + file + ": TypeScript source is unavailable for DTO comparison.")
	}
	return text, ok
}

// readModule is the module a relative import names, from the working tree or from the base commit.
func (run *comparisonRun) readModule(side string, fromFile string, specifier string) (moduleSource, bool) {
	if !strings.HasPrefix(specifier, ".") {
		return moduleSource{}, false
	}
	base := posixJoin(path.Dir(fromFile), specifier)
	for _, file := range []string{base + ".ts", base + "/index.ts"} {
		if text, ok := run.readSide(side, file); ok {
			return moduleSource{file: file, text: text}, true
		}
	}
	return moduleSource{}, false
}

// projectForbidsUnknownInput: a ValidationPipe with `forbidNonWhitelisted: true` anywhere makes a removed request
// property fail the requests that still send it.
func (run *comparisonRun) projectForbidsUnknownInput(files []string) bool {
	for _, file := range files {
		if !strings.HasSuffix(file, ".ts") || strings.HasSuffix(file, ".spec.ts") {
			continue
		}
		text, ok := run.readDtoSource(file)
		if !ok || !strings.Contains(text, forbidNonWhitelisted) || !strings.Contains(text, "ValidationPipe") {
			continue
		}
		var strict bool
		if err := contractPanic(func() { strict = hasStrictValidationPipe(parseTypeScript(file, text).AsNode()) }); err != nil {
			run.skip("Skipped " + file + ": " + err.Error())
			continue
		}
		if strict {
			return true
		}
	}
	return false
}

func hasStrictValidationPipe(node *ast.Node) bool {
	if node.Kind == ast.KindNewExpression {
		constructor := tsx.SkipParentheses(node.Expression())
		args := tsx.Arguments(node)
		if constructor.Kind == ast.KindIdentifier && constructor.Text() == "ValidationPipe" && len(args) > 0 && rejectsUnknownFields(args[0]) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, hasStrictValidationPipe)
}

// optionEffect is what an expression spread into the pipe options does to forbidNonWhitelisted.
type optionEffect uint8

const (
	optionUntouched optionEffect = iota
	optionOn
	// optionMaybeOff also covers every expression whose value is not visible here.
	optionMaybeOff
)

func rejectsUnknownFields(options *ast.Node) bool {
	return forbidEffect(options) == optionOn
}

func forbidEffect(expression *ast.Node) optionEffect {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	switch value.Kind {
	case ast.KindObjectLiteralExpression:
		return objectForbidEffect(value)
	case ast.KindNullKeyword, ast.KindFalseKeyword:
		return optionUntouched
	case ast.KindIdentifier:
		if value.Text() == "undefined" {
			return optionUntouched
		}
	case ast.KindConditionalExpression:
		conditional := value.AsConditionalExpression()
		return eitherEffect(forbidEffect(conditional.WhenTrue), forbidEffect(conditional.WhenFalse))
	case ast.KindBinaryExpression:
		binary := value.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken:
			// A falsy left side spreads nothing.
			return forbidEffect(binary.Right)
		case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
			return eitherEffect(forbidEffect(binary.Left), forbidEffect(binary.Right))
		}
	}
	return optionMaybeOff
}

// eitherEffect joins two paths. One that turns the option on is enough, unless the other may turn it off.
func eitherEffect(left optionEffect, right optionEffect) optionEffect {
	return max(left, right)
}

func objectForbidEffect(options *ast.Node) optionEffect {
	// The last member that sets the option decides, so read backwards.
	for _, member := range slices.Backward(options.AsObjectLiteralExpression().Properties.Nodes) {
		if member.Kind == ast.KindSpreadAssignment {
			if effect := forbidEffect(member.Expression()); effect != optionUntouched {
				return effect
			}
			continue
		}
		name := member.Name()
		if name == nil || name.Kind == ast.KindComputedPropertyName {
			return optionMaybeOff
		}
		if (name.Kind != ast.KindIdentifier && name.Kind != ast.KindStringLiteral) || name.Text() != forbidNonWhitelisted {
			continue
		}
		if member.Kind == ast.KindPropertyAssignment {
			value := member.AsPropertyAssignment().Initializer
			if value != nil && ast.SkipOuterExpressions(value, ast.OEKAll).Kind == ast.KindTrueKeyword {
				return optionOn
			}
		}
		return optionMaybeOff
	}
	return optionUntouched
}

// isOrImportsChanged: a DTO file is worth comparing when it, or a relative module it imports, changed.
func (run *comparisonRun) isOrImportsChanged(source moduleSource) bool {
	if run.changed[source.file] {
		return true
	}
	for _, match := range relativeImport.All(source.text) {
		specifier, _ := match.Group(2)
		if imported, ok := run.readModule("new", source.file, specifier); ok && run.changed[imported.file] {
			return true
		}
	}
	return false
}

type controllerImport struct {
	specifier string
	imported  bool
}

type dtoUsage struct {
	file  string
	name  string
	roles map[string]bool
}

type dtoUsages struct {
	ordered []*dtoUsage
	byKey   map[string]*dtoUsage
}

func (usages *dtoUsages) add(file string, name string, role string) {
	key := file + "\x00" + name
	usage := usages.byKey[key]
	if usage == nil {
		usage = &dtoUsage{file: file, name: name, roles: map[string]bool{}}
		usages.byKey[key] = usage
		usages.ordered = append(usages.ordered, usage)
	}
	usage.roles[role] = true
}

func (run *comparisonRun) addClassUsages(usages *dtoUsages, controllerFile string) {
	text, ok := run.readDtoSource(controllerFile)
	if !ok {
		return
	}
	var found []controllerUsage
	if err := contractPanic(func() { found = controllerTypeUsages(text) }); err != nil {
		run.skip("Skipped " + controllerFile + ": " + err.Error())
		return
	}
	// Each module and whether it changed is looked up once per controller.
	modules := map[controllerImport]*moduleSource{}
	affected := map[string]bool{}
	for _, usage := range found {
		imports := controllerImport{specifier: usage.specifier, imported: usage.imported}
		source, seen := modules[imports]
		if !seen {
			if !usage.imported {
				source = &moduleSource{file: controllerFile, text: text}
			} else if imported, ok := run.readModule("new", controllerFile, usage.specifier); ok {
				source = &imported
			}
			modules[imports] = source
		}
		if source == nil || !run.includes(source.file) {
			continue
		}
		changed, known := affected[source.file]
		if !known {
			changed = run.changed[controllerFile] || run.isOrImportsChanged(*source)
			affected[source.file] = changed
		}
		if changed {
			usages.add(source.file, usage.name, usage.role)
		}
	}
}

func (run *comparisonRun) controllerFindings(controllerFiles []string, forbidsUnknownInput bool) []*rule.Finding {
	usages := &dtoUsages{byKey: map[string]*dtoUsage{}}
	for _, controllerFile := range controllerFiles {
		run.addClassUsages(usages, controllerFile)
	}
	var findings []*rule.Finding
	for _, usage := range usages.ordered {
		findings = append(findings, run.comparison(usage.file, func(oldText, newText string) ([]*rule.Finding, error) {
			return compareDto(oldText, newText, usage.name, usage.roles, dtoOptions{
				file: usage.file, forbidsUnknownInput: forbidsUnknownInput, readModule: run.readModule,
			})
		})...)
	}
	return findings
}
