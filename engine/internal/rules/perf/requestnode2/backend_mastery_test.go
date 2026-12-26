package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSingleRowLookup(t *testing.T) {
	for _, test := range []struct {
		clause string
		single bool
	}{
		{"orders WHERE\norders.id\u00a0= ?", true},
		{"orders LIMIT\u20281", true},
		{"orders LIMIT 10", false},
		{"orders where customer_id = ?", false},
		{"orders where id <> 1", false},
	} {
		if singleRowRE.Test(test.clause) != test.single {
			t.Errorf("unexpected single-row classification for %q", test.clause)
		}
	}
}

func TestQueryChainBase(t *testing.T) {
	for _, test := range []struct {
		query, method string
	}{
		{"(Account.findById(id).session(session)).lean().exec()", "findById"},
		{"Account.findOne().custom().populate(user)", "custom"},
		{"findById(id).select(fields)", ""},
		{"Account.findOne", ""},
	} {
		base := chainBase(ormReadExpression(test.query))
		if base == nil && test.method == "" {
			continue
		}
		if base == nil || base.Expression().Name().Text() != test.method {
			t.Errorf("unexpected chain base for %s", test.query)
		}
	}
}

func TestTransactionCallbackCall(t *testing.T) {
	for _, test := range []struct {
		method      string
		transaction bool
	}{
		{"db.transaction().execute", true},
		{"db.execute", false},
		{"db.transactional", true},
		{"withTransaction", true},
		{"db.transaction().run", false},
	} {
		call := ormReadExpression(test.method + "((async () => update()) as Callback)")
		callback := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
		if (transactionCallback(callback) != nil) != test.transaction {
			t.Errorf("unexpected transaction callback for %s", test.method)
		}
	}
}
