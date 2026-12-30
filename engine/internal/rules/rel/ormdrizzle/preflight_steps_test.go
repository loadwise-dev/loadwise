package ormdrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestSingleRowReadStepOrder(t *testing.T) {
	write := &model.DrizzleQuery{Root: expressionOf("db.delete(posts)").Expression().Name()}
	for _, sample := range []struct {
		query string
		want  bool
	}{
		{"db.select().from(posts).where(predicate).limit(1)", true},
		{"db.select().from(posts).where(predicate).limit(2)", false},
		{"db.select().from(posts).limit(1)", false},
		{"db.select().from(posts).limit(1).where(predicate)", false},
		{"db.select().from(posts).where(predicate).orderBy(name).limit(1)", false},
		{"other.select().from(posts).where(predicate).limit(1)", false},
	} {
		source := parseSource(sample.query)
		context := rule.NewContext(nil, nil, source, "rel")
		read := &model.DrizzleQuery{}
		call := source.Statements.Nodes[0].Expression()
		for call.Expression().Name().Text() != "select" {
			read.Steps = append(read.Steps, model.DrizzleStep{Name: call.Expression().Name().Text(), Call: call})
			call = call.Expression().Expression()
		}
		read.Root = call.Expression().Name()
		if got := isSingleRowRead(read, write, context); got != sample.want {
			t.Errorf("isSingleRowRead(%q) = %t, want %t", sample.query, got, sample.want)
		}
	}
}
