package polyglot

import (
	"go/ast"
	"slices"
	"strings"
)

// calledWhereStored finds `commands[0].run(1, 2)` after `commands = []command{{run: putBranch}}`: the package calls what
// it stored, so it decides the parameters after all. A call counts when it passes enough arguments for the function,
// because fields of other types often share a name such as `run`.
func calledWhereStored(sources []goSource, name string, isMethod bool) bool {
	places := map[string]bool{}
	for _, source := range sources {
		if strings.Contains(source.text, name) {
			addPlacesOf(places, source, name, isMethod)
		}
	}
	if len(places) == 0 {
		return false
	}
	arguments := requiredArguments(sources, name, isMethod)
	for _, source := range sources {
		if callsStored(source, places, arguments) {
			return true
		}
	}
	return false
}

// addPlacesOf adds the fields and variables that a file puts the function in, alone or in a table.
func addPlacesOf(places map[string]bool, source goSource, name string, isMethod bool) {
	add := func(place, value ast.Expr) {
		if table, isElement := place.(*ast.IndexExpr); isElement {
			place = table.X
		}
		if placeName := goNameOf(place); placeName != "" && holdsFunction(value, name, isMethod) {
			places[placeName] = true
		}
	}
	for _, node := range goNodes[ast.Node](source) {
		switch stored := node.(type) {
		case *ast.KeyValueExpr:
			add(stored.Key, stored.Value)
		case *ast.AssignStmt:
			for index, place := range stored.Lhs[:min(len(stored.Lhs), len(stored.Rhs))] {
				add(place, stored.Rhs[index])
			}
		case *ast.ValueSpec:
			for index, place := range stored.Names[:min(len(stored.Names), len(stored.Values))] {
				add(place, stored.Values[index])
			}
		}
	}
}

// holdsFunction is whether a value is the function or a literal with the function in it.
func holdsFunction(value ast.Expr, name string, isMethod bool) bool {
	switch literal := value.(type) {
	case *ast.UnaryExpr:
		return holdsFunction(literal.X, name, isMethod)
	case *ast.KeyValueExpr:
		return holdsFunction(literal.Value, name, isMethod)
	case *ast.CompositeLit:
		return slices.ContainsFunc(literal.Elts, func(element ast.Expr) bool { return holdsFunction(element, name, isMethod) })
	}
	return goNameOf(value) == name && isGoSelector(value) == isMethod
}

// requiredArguments is how many arguments every call of the function has to pass.
func requiredArguments(sources []goSource, name string, isMethod bool) int {
	for _, source := range sources {
		if !strings.Contains(source.text, name) {
			continue
		}
		for _, declaration := range goNodes[*ast.FuncDecl](source) {
			if declaration.Name.Name != name || (declaration.Recv != nil) != isMethod {
				continue
			}
			required := declaration.Type.Params.NumFields()
			if isVariadic(declaration.Type.Params) {
				required--
			}
			return required
		}
	}
	return 0
}

func isVariadic(parameters *ast.FieldList) bool {
	if len(parameters.List) == 0 {
		return false
	}
	_, variadic := parameters.List[len(parameters.List)-1].Type.(*ast.Ellipsis)
	return variadic
}

func callsStored(source goSource, places map[string]bool, arguments int) bool {
	parsed := source.parse()
	if parsed == nil {
		return false
	}
	return slices.ContainsFunc(parsed.Decls, func(declaration ast.Decl) bool {
		reader := storedReader{places: places, variables: map[string]bool{}}
		called := false
		ast.Inspect(declaration, func(node ast.Node) bool {
			reader.follow(node)
			call, isCall := node.(*ast.CallExpr)
			called = called || isCall && len(call.Args) >= arguments && reader.reads(call.Fun)
			return !called
		})
		return called
	})
}

// storedReader knows which variables of one declaration hold something that was read from the places.
type storedReader struct{ places, variables map[string]bool }

// follow notes the variable of `for _, command := range commands` and of `run, found := commands[name]`.
func (reader storedReader) follow(node ast.Node) {
	switch statement := node.(type) {
	case *ast.RangeStmt:
		if variable, isVariable := statement.Value.(*ast.Ident); isVariable && reader.places[goNameOf(statement.X)] {
			reader.variables[variable.Name] = true
		}
	case *ast.AssignStmt:
		for index, assigned := range statement.Lhs[:min(len(statement.Lhs), len(statement.Rhs))] {
			if variable, isVariable := assigned.(*ast.Ident); isVariable && reader.reads(statement.Rhs[index]) {
				reader.variables[variable.Name] = true
			}
		}
	}
}

// reads is whether an expression is a stored field, an element of a table or a field of such an element.
func (reader storedReader) reads(expression ast.Expr) bool {
	if field, isField := expression.(*ast.SelectorExpr); isField {
		return reader.places[field.Sel.Name] || reader.isElement(field.X)
	}
	return reader.isElement(expression)
}

func (reader storedReader) isElement(expression ast.Expr) bool {
	switch element := expression.(type) {
	case *ast.IndexExpr:
		return reader.places[goNameOf(element.X)]
	case *ast.Ident:
		return reader.variables[element.Name]
	}
	return false
}
