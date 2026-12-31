package requestnode2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// savedEditRaces lists the calls of the body that check-then-update-race reports, as written, in source order.
func savedEditRaces(t *testing.T, body string) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"node_modules/typeorm/index.d.ts": `export class Repository<Entity> {
	findOne(options: object): Promise<Entity>;
	save(entity: Entity | Entity[]): Promise<Entity>;
}
export class DataSource { transaction(run: () => Promise<void>): Promise<void>; }`,
		"node_modules/@mikro-orm/core/index.d.ts": `export class EntityManager {
	findOne<Entity>(entity: new () => Entity, where: object): Promise<Entity>;
	flush(): Promise<void>;
	persistAndFlush(entity: object): Promise<void>;
}`,
		"wallet.ts": `import { DataSource, Repository } from "typeorm";
import { EntityManager } from "@mikro-orm/core";
class Wallet { balance!: number; label!: string }
declare const wallets: Repository<Wallet>;
declare const source: DataSource;
declare const em: EntityManager;
declare const otherEm: EntityManager;
export async function run(id: string, amount: number) {
` + body + "\n}\n",
	})
	file := project.File(t, "wallet.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	reports := []string{}
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			checkCheckThenUpdateRace(node, context)
		}
	}
	return reports
}

func TestRaceOnSavedEdits(t *testing.T) {
	const read = "const wallet = await wallets.findOne({ id }); "
	const managed = "const wallet = await em.findOne(Wallet, { id }); "
	for _, testCase := range []struct {
		body string
		want []string
	}{
		{read + "wallet.balance += amount; await wallets.save(wallet);", []string{"wallets.save(wallet)"}},
		{read + "wallet.balance = wallet.balance - amount; await wallets.save([wallet]);", []string{"wallets.save([wallet])"}},
		{read + "wallet!.balance--; await wallets.save(wallet!);", []string{"wallets.save(wallet!)"}},
		{read + "wallet.balance = amount; await wallets.save(wallet);", []string{}},
		{read + "wallet.label += 'x'; await wallets.save(wallet);", []string{}},
		{read + "await wallets.save(wallet); wallet.balance += amount;", []string{}},
		{read + "await wallets.save(wallet); wallet.balance += amount; await wallets.save(wallet);", []string{"wallets.save(wallet)"}},
		{read + "const other = await wallets.findOne({ id: 2 }); other.balance += amount; await wallets.save(wallet);", []string{}},
		{read + "const other = await wallets.findOne({ id: 2 }); other.balance += amount; await wallets.save([wallet, other]);", []string{"wallets.save([wallet, other])"}},
		// Edits count in the function that saves, and in the callbacks inside it.
		{read + "[1].forEach(() => { wallet.balance += amount; }); await wallets.save(wallet);", []string{"wallets.save(wallet)"}},
		{read + "wallet.balance += amount; const store = async () => { await wallets.save(wallet); }; await store();", []string{}},
		{"{ " + read + "wallet.balance += amount; } { " + read + "await wallets.save(wallet); }", []string{}},
		{"await source.transaction(async () => { " + read + "wallet.balance += amount; await wallets.save(wallet); });", []string{}},
		{managed + "wallet.balance += amount; await em.flush();", []string{"em.flush()"}},
		{managed + "wallet.balance += amount; await em.persistAndFlush(wallet);", []string{"em.persistAndFlush(wallet)"}},
		{managed + "wallet.balance += amount; await otherEm.flush();", []string{}},
		{managed + "await em.flush(); wallet.balance += amount;", []string{}},
		{read + "wallet.balance += amount; await em.flush();", []string{}},
	} {
		if got := savedEditRaces(t, testCase.body); !slices.Equal(got, testCase.want) {
			t.Errorf("%s\n reported %q, want %q", testCase.body, got, testCase.want)
		}
	}
}

func TestSavedEditsOfOneLongFunction(t *testing.T) {
	const records = 5_000
	unit := "{ const wallet = await wallets.findOne({ id }); wallet.label = 'x'; await wallets.save(wallet); }\n"
	jsretest.FinishesSoon(t, func() {
		if got := savedEditRaces(t, strings.Repeat(unit, records)); len(got) != 0 {
			t.Errorf("%d races reported, want none", len(got))
		}
	})
}
