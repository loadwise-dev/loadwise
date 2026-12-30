package migrations

import "github.com/loadwise-dev/loadwise/engine/internal/rule"

// nonVolatileFunctions have a value fixed for the statement, so PostgreSQL 11+ stores the default without a rewrite.
var nonVolatileFunctions = map[string]bool{
	"now": true, "transaction_timestamp": true, "statement_timestamp": true, "current_setting": true,
	"to_timestamp": true, "to_date": true, "to_char": true, "make_date": true, "make_time": true,
	"make_timestamp": true, "make_timestamptz": true, "make_interval": true, "date_trunc": true, "date_part": true,
	// PostgreSQL 14+ parses `EXTRACT(field FROM source)` as a call to `pg_catalog.extract`.
	"extract": true, "timezone": true, "lower": true, "upper": true, "btrim": true, "ltrim": true, "rtrim": true,
	"trim": true, "concat": true, "concat_ws": true, "length": true, "abs": true, "round": true, "floor": true,
	"ceil": true, "replace": true, "substring": true, "substr": true, "left": true, "right": true, "lpad": true,
	"rpad": true, "split_part": true, "nullif": true, "format": true, "md5": true, "encode": true, "decode": true,
	"jsonb_build_object": true, "json_build_object": true, "jsonb_build_array": true, "json_build_array": true,
	"to_jsonb": true, "to_json": true, "array_fill": true, "int4range": true, "int8range": true, "numrange": true,
	"tsrange": true, "tstzrange": true, "daterange": true,
}

var nullableFix = map[string]string{
	"typeorm":   "Add it with `isNullable: true` (or a constant `default`)",
	"sequelize": "Add it with `allowNull: true` (or a constant `defaultValue`)",
	"knex":      "Add it with `.nullable()` (or a constant `.defaultTo(...)`)",
	"sql":       "Add it nullable (or with a constant `DEFAULT`, which is instant on PostgreSQL 11+)",
}

func builderFix(fixes map[string]string, framework string, operation *migrationOperation) string {
	if operation.Builder {
		if fix, ok := fixes[framework]; ok {
			return fix
		}
	}
	return fixes["sql"]
}

// volatileFunction is the first volatile call of a default; dynamic when a template hole is involved.
func volatileFunction(expression *defaultExpression) (call functionCall, dynamic bool, found bool) {
	if expression.dynamic {
		return functionCall{}, true, false
	}
	for _, call := range expression.calls {
		if call.name == "" || !nonVolatileFunctions[call.name] {
			if call.name == "" {
				call.name = "unknown"
			}
			return call, false, true
		}
	}
	return functionCall{}, false, false
}

func notNullWithoutDefault(operation *migrationOperation, unit *unit) *rule.Finding {
	if operation.Kind != "add-column" || !operation.NotNull || hasNonNullDefaultOrComputed(operation) {
		return nil
	}
	if operation.Serial || !holdsRows(operation) {
		return nil
	}
	reason := "has no default"
	if operation.HasDefault {
		reason = "uses `DEFAULT NULL`"
	}
	column := display(operation.ColumnName, "postgres")
	fix := builderFix(nullableFix, unit.framework, operation)
	return createFinding(operation, "migration-not-null-without-default", findingText{
		message: "`ADD COLUMN " + column + " ... NOT NULL` " + reason + ", so it fails on `" + displayTable(operation, "postgres") +
			"` once the table has rows, and app versions still running that insert without `" + operation.ColumnName.String() +
			"` fail too. " + fix + ", backfill in batches, then enforce (see `migration-set-not-null-scan`). An empty table accepts it, but production tables rarely stay empty.",
		suggestion: fix + ", backfill in batches, then enforce.",
		before:     displaySQL(operation.SQL),
		after:      "ADD COLUMN " + column + " ... NULL; backfill in batches; then CHECK (" + column + " IS NOT NULL) NOT VALID, VALIDATE, SET NOT NULL",
	})
}

type volatileReason struct {
	reason  string
	call    string
	hasCall bool
}

func volatileDefaultReason(operation *migrationOperation) (volatileReason, bool) {
	if operation.Serial {
		name := "serial"
		if operation.Type != nil && operation.Type.Name.isString() {
			name = operation.Type.Name.value
		}
		return volatileReason{reason: "`" + name + "` adds a `nextval()` default", call: "nextval(...)", hasCall: true}, true
	}
	if operation.Identity {
		return volatileReason{reason: "`GENERATED ... AS IDENTITY` fills every existing row"}, true
	}
	if operation.GeneratedStored {
		return volatileReason{reason: "A stored generated column is computed for every existing row"}, true
	}
	if !operation.HasDefault || operation.DefaultExpression == nil {
		return volatileReason{}, false
	}
	volatile, dynamic, found := volatileFunction(operation.DefaultExpression)
	if dynamic || !found {
		return volatileReason{}, false
	}
	// The suggested SET DEFAULT keeps a placeholder for the arguments rather than dropping them.
	arguments := ""
	if volatile.hasArguments {
		arguments = "..."
	}
	return volatileReason{reason: "`DEFAULT " + volatile.name + "()` is volatile", call: volatile.name + "(" + arguments + ")", hasCall: true}, true
}

func volatileDefault(operation *migrationOperation, _ *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind != "add-column" || !holdsRows(operation) {
		return nil
	}
	volatile, ok := volatileDefaultReason(operation)
	if !ok {
		return nil
	}
	table := displayTable(operation, "postgres")
	column := display(operation.ColumnName, "postgres")
	if operation.Identity {
		suggestion := "Add a nullable column, backfill distinct values in batches and enforce NOT NULL. Then add the original identity mode and start its sequence beyond the backfilled values."
		return createFinding(operation, "migration-volatile-default", findingText{
			message:    volatile.reason + ", so adding " + column + " rewrites " + table + " under an ACCESS EXCLUSIVE lock. " + suggestion,
			suggestion: suggestion,
			before:     displaySQL(operation.SQL),
			after:      "-- " + suggestion,
		})
	}
	setDefault := "then backfill it in batches"
	after := "ADD COLUMN " + column + " <type>; backfill in batches"
	if volatile.hasCall {
		setDefault = "then `ALTER TABLE " + table + " ALTER COLUMN " + column + " SET DEFAULT " + volatile.call + ";` so only new rows get it, and backfill existing rows in batches"
		after = "ADD COLUMN " + column + " <type>; ALTER COLUMN " + column + " SET DEFAULT " + volatile.call + "; backfill in batches"
	}
	return createFinding(operation, "migration-volatile-default", findingText{
		message: volatile.reason + ", so `ADD COLUMN " + column + "` rewrites the whole `" + table +
			"` table under an ACCESS EXCLUSIVE lock, blocking reads and writes until it finishes. Add the column without a default, " +
			setDefault + ". A constant or `now()` default would be instant.",
		suggestion: "Add the column without a default, " + setDefault + ".",
		before:     displaySQL(operation.SQL),
		after:      after,
	})
}
