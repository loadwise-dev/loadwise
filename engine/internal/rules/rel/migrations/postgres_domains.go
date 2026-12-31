package migrations

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// PostgreSQL domains. A column of a domain type carries the domain's constraints, although `ADD COLUMN` does not show
// them.

type domainName struct{ schema, name text }

// domainChange is one change of a domain.
type domainChange struct {
	domain domainName
	// action is create, drop, rename, move, set-not-null, drop-not-null, set-default, drop-default, add-constraint,
	// drop-constraint or other.
	action string
	// base is the type a new domain is made of.
	base *columnType
	// to is the new name or schema.
	to          text
	constraint  text
	constraints domainConstraints
}

type domainConstraints struct {
	notNull bool
	// hasDefault leaves out DEFAULT NULL.
	hasDefault bool
	// checks holds the names; an unnamed CHECK has the null text.
	checks []text
}

func (constraints *domainConstraints) restrict() bool {
	return constraints.notNull || len(constraints.checks) > 0
}

func nameOf(names []any) domainName {
	return domainName{schema: typeSchema(names), name: lastName(names)}
}

// typeSchema is undefined for an unqualified name, and for the pg_catalog the parser adds to built-in types.
func typeSchema(names []any) text {
	if schema := stringValue(last(names, 2)); schema.truthy() && !schema.is("pg_catalog") {
		return schema
	}
	return text{}
}

// add reads a DEFAULT, NOT NULL or CHECK.
func (constraints *domainConstraints) add(constraint any) {
	switch contype(constraint) {
	case "CONSTR_NOTNULL":
		constraints.notNull = true
	case "CONSTR_CHECK":
		constraints.checks = append(constraints.checks, nullableText(field(constraint, "conname")))
	case "CONSTR_DEFAULT":
		expression := field(constraint, "raw_expr")
		constraints.hasDefault = expression != nil && !newDefaultExpression(expression).nullConstant
	}
}

func domainOperation(kind string, body any, base operationBase) *migrationOperation {
	operation := base.operation("other")
	change := &domainChange{}
	operation.domainChange = change
	if kind == "CreateDomainStmt" {
		change.action, change.domain = "create", nameOf(items(field(body, "domainname")))
		change.base = describeType(field(body, "typeName"))
		for _, constraint := range items(field(body, "constraints")) {
			change.constraints.add(field(constraint, "Constraint"))
		}
		return operation
	}
	change.domain = nameOf(items(field(body, "typeName")))
	change.constraint = nullableText(field(body, "name"))
	definition := field(body, "def")
	subtype, _ := stringOf(field(body, "subtype"))
	switch subtype {
	case "T":
		change.action = "set-default"
		change.constraints.hasDefault = definition != nil && !newDefaultExpression(definition).nullConstant
	case "N":
		change.action = "drop-not-null"
	case "O":
		change.action = "set-not-null"
	case "C":
		change.action = "add-constraint"
		change.constraints.add(field(definition, "Constraint"))
	case "X":
		change.action = "drop-constraint"
	}
	return operation
}

func droppedDomains(body any, base operationBase) []unplaced {
	dropped := []unplaced{}
	for _, object := range items(field(body, "objects")) {
		operation := base.operation("other")
		operation.domainChange = &domainChange{action: "drop", domain: nameOf(items(field(object, "TypeName", "names")))}
		dropped = append(dropped, unplaced{operation: operation})
	}
	return dropped
}

func renamedDomain(body any, base operationBase, action string, to string) *migrationOperation {
	operation := base.operation("other")
	operation.domainChange = &domainChange{
		action: action, domain: nameOf(items(field(body, "object", "List", "items"))), to: nullableText(field(body, to)),
	}
	return operation
}

// findDomain returns the key of a recorded domain. An unqualified name and a qualified one may be the same domain, unless
// several have the name.
func (r *postgresRegistry) findDomain(name domainName) (domainName, bool) {
	if _, ok := r.domains[name]; ok {
		return name, true
	}
	var found domainName
	matches := 0
	for recorded := range r.domains {
		if recorded.name == name.name && !(recorded.schema.truthy() && name.schema.truthy()) {
			found = recorded
			matches++
		}
	}
	return found, matches == 1
}

func (r *postgresRegistry) domainOf(described *columnType) *domainConstraints {
	if described == nil || described.Array {
		return nil
	}
	name, ok := r.findDomain(domainName{schema: described.schema, name: described.Name})
	if !ok {
		return nil
	}
	return r.domains[name]
}

func (r *postgresRegistry) recordDomain(change *domainChange) {
	if change.action == "create" {
		created := change.constraints
		// A domain over another domain keeps the constraints and the default of its base.
		if base := r.domainOf(change.base); base != nil {
			created.notNull = created.notNull || base.notNull
			created.hasDefault = created.hasDefault || base.hasDefault
			created.checks = append(created.checks, base.checks...)
		}
		r.domains[change.domain] = &created
		return
	}
	name, ok := r.findDomain(change.domain)
	if !ok {
		return
	}
	domain := r.domains[name]
	switch change.action {
	case "drop":
		delete(r.domains, name)
	case "rename":
		delete(r.domains, name)
		r.domains[domainName{schema: name.schema, name: change.to}] = domain
	case "move":
		delete(r.domains, name)
		r.domains[domainName{schema: change.to, name: name.name}] = domain
	case "set-not-null":
		domain.notNull = true
	case "drop-not-null":
		domain.notNull = false
	case "set-default":
		domain.hasDefault = change.constraints.hasDefault
	case "add-constraint":
		domain.notNull = domain.notNull || change.constraints.notNull
		domain.checks = append(domain.checks, change.constraints.checks...)
	case "drop-constraint":
		domain.dropCheck(change.constraint)
	}
}

// dropCheck removes a named CHECK. PostgreSQL names an unnamed one itself, so an unknown name may be any of those.
func (constraints *domainConstraints) dropCheck(name text) {
	kept := []text{}
	named := false
	for _, check := range constraints.checks {
		named = named || check == name
	}
	for _, check := range constraints.checks {
		if check != name && (named || check.truthy()) {
			kept = append(kept, check)
		}
	}
	constraints.checks = kept
}

// domainColumn checks an added column whose domain type restricts its values: without a value, a NOT NULL domain
// refuses the existing rows, and any constraint makes PostgreSQL check every row.
func domainColumn(operation *migrationOperation, _ *unit, registry *postgresRegistry) *rule.Finding {
	if operation.Kind != "add-column" || !holdsRows(operation) {
		return nil
	}
	domain := registry.domainOf(operation.Type)
	// A generated value already rewrites the table, and NOT NULL without a default is reported as such.
	if domain == nil || !domain.restrict() || operation.generatedVirtual {
		return nil
	}
	if _, rewrites := volatileDefaultReason(operation); rewrites {
		return nil
	}
	filled := hasNonNullDefaultOrComputed(operation) || !operation.HasDefault && domain.hasDefault
	if operation.NotNull && !filled {
		return nil
	}
	typeName := display(operation.Type.Name, "postgres")
	column := display(operation.ColumnName, "postgres")
	table := displayTable(operation, "postgres")
	if domain.notNull && !filled {
		fix := "Give the column a constant `DEFAULT` that the domain accepts, or add it nullable with the domain's base type, backfill in batches, then enforce"
		return createFinding(operation, "migration-not-null-without-default", findingText{
			message: "`ADD COLUMN " + column + " " + typeName + "` has no default and the domain `" + typeName + "` is NOT NULL, so it fails on `" + table +
				"` once the table has rows, and app versions still running that insert without `" + operation.ColumnName.String() + "` fail too. " + fix + ".",
			suggestion: fix + ".",
			before:     displaySQL(operation.SQL),
			after:      "ADD COLUMN " + column + " <base type>; backfill in batches; then CHECK (...) NOT VALID, VALIDATE",
		})
	}
	fix := "Add the column with the domain's base type, add the same `CHECK (...)` with `NOT VALID`, then run `VALIDATE CONSTRAINT` in a later migration"
	return createFinding(operation, "migration-constraint-not-valid", findingText{
		message: "`ADD COLUMN " + column + " " + typeName + "` on existing table `" + table + "` uses the domain `" + typeName +
			"`, which has constraints, so PostgreSQL checks and rewrites every row while holding an ACCESS EXCLUSIVE lock that blocks reads and writes. " + fix + ".",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      "ADD COLUMN " + column + " <base type>; ADD CONSTRAINT ... CHECK (...) NOT VALID; -- later: VALIDATE CONSTRAINT",
	})
}
