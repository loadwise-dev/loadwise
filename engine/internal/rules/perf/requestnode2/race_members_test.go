package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRaceOnStaticProductFields(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/mongodb/index.d.ts": `export interface Collection<T> {
	findOne(filter: object): Promise<T>;
	updateOne(filter: object, update: object): Promise<void>;
}`,
		"stock.ts": `import type {Collection} from "mongodb";
interface Product { stock: number; previous: number }
declare const products: Collection<Product>;
async function reserve(id: string, quantity: number, key: keyof Product) {
	const product = await products.findOne({_id: id});
	await products.updateOne({_id: id}, {$set: {stock: product.stock - quantity}});
	await products.updateOne({_id: id}, {$set: {stock: product["stock"] - quantity}});
	await products.updateOne({_id: id}, {$set: {stock: quantity + (product!)["stock"]}});
	await products.updateOne({_id: id}, {$set: {stock: product[key] - quantity}});
	await products.updateOne({_id: id}, {$set: {previous: product["stock"] - quantity}});
	await products.updateOne({_id: id}, {$inc: {stock: -quantity}});
}`,
	})
	source := project.File(t, "stock.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, source, "rel")
	var lines []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		lines = append(lines, tsx.ECMALine(source, context.Start(report.Node))+1)
	}
	for _, node := range tsx.Preorder(source) {
		if ast.IsCallExpression(node) {
			checkCheckThenUpdateRace(node, context)
		}
	}
	if want := []int{6, 7, 8}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
