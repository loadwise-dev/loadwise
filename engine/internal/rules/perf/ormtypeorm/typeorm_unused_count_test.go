package ormtypeorm

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestUnusedCountDestructuring(t *testing.T) {
	const declarations = `
		declare class Repository { findAndCount(): any; findAndCountBy(): any }
		declare class EntityManager {
			findAndCount(target: string, options: object): any;
			findAndCountBy(target: string, where: object): any;
		}
		declare const manager: EntityManager;
		declare class SelectQueryBuilder { getManyAndCount(): any }
		declare const repo: Repository, query: SelectQueryBuilder;`
	const source = `
		declare const local: { findAndCount(): any };
		async function list() {
			const [rows] = (await repo.findAndCount());
			const [items,,] = await repo.findAndCountBy();
			const [[first]] = await query.getManyAndCount();
			const [page] = await manager.findAndCount("User", { take: 10 });
			const [active] = await manager.findAndCountBy("User", { active: true });
			const [users, userCount] = await manager.findAndCount("User", {});
			const [, activeCount] = await manager.findAndCountBy("User", { active: true });
			const [, count] = await repo.findAndCount();
			const [saved, total] = await repo.findAndCount();
			const [...all] = await repo.findAndCount();
			const [optional] = await repo?.findAndCount();
			const [custom] = await local.findAndCount();
			const [promise] = repo.findAndCount();
		}`
	context := typeormTestContext(t, source, declarations)
	var messages []string
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		node, id, message, reason, details := reported.Node, reported.RuleID, reported.Message, reported.ContextualReason, reported.Details
		if id != "typeorm-unused-count" || reason != "" || details != nil {
			t.Errorf("unexpected report at %q for %q", node.Text(), id)
		}
		messages = append(messages, message)
	}
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	const middle = "` may run a count query, but this destructuring only keeps the rows. Use `"
	const end = "` with the same filter and paging to avoid requesting a total."
	want := []string{
		"`findAndCount" + middle + "find" + end,
		"`findAndCountBy" + middle + "findBy" + end,
		"`getManyAndCount" + middle + "getMany" + end,
		"`findAndCount" + middle + "find" + end,
		"`findAndCountBy" + middle + "findBy" + end,
	}
	if !slices.Equal(messages, want) {
		t.Errorf("reports = %q, want %q", messages, want)
	}
}
