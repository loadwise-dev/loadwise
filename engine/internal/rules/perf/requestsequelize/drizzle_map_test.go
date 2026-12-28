package requestsequelize

import (
	"slices"
	"testing"
)

func TestDrizzleMappedConsumption(t *testing.T) {
	const client = `import type {RelationalQueryBuilder} from "./query-builders/query";
		export interface PgDatabase {
			query: {users: RelationalQueryBuilder};
			select(): {from(table: object): {where(condition: unknown): Promise<unknown[]>}};
			$count(table: object, condition: unknown): Promise<number>;
		}`
	const queries = `export interface RelationalQueryBuilder {findFirst(config: object): Promise<unknown>}`
	const before = `import type {PgDatabase} from "drizzle-orm/pg-core/db";
		async function load(db: PgDatabase, ids: number[], users: object) {`
	const after = "}"
	check := func(source string, want ...string) {
		t.Helper()
		got := drizzleReports(t, map[string]string{
			"main.ts": before + source + after,
			"node_modules/drizzle-orm/pg-core/db.d.ts":                   client,
			"node_modules/drizzle-orm/pg-core/query-builders/query.d.ts": queries,
		})
		if !slices.Equal(got, want) {
			t.Fatalf("reports = %v, want %v", got, want)
		}
	}
	check(`
		ids.map(id => db.query.users.findFirst({id}));
		ids.map(id => db.select().from(users).where(id));
		ids.map(id => db.$count(users, id));
		{ const Promise = {all: (items: unknown[]) => items};
		  Promise.all(ids.map(id => db.query.users.findFirst({id}))); }
	`)
	check(`
		await Promise.all(ids.map(id => db.query.users.findFirst({id})));
		await Promise.all(ids.map(id => db.select().from(users).where(id)));
		await Promise.all(ids.map(async id => db.query.users.findFirst({id})));
		await Promise.all(ids.map(async id => await db.query.users.findFirst({id})));
		for (const id of ids) await db.$count(users, id);
	`, "drizzle-query-in-loop findFirst", "drizzle-query-in-loop select",
		"drizzle-query-in-loop findFirst", "drizzle-query-in-loop findFirst", "drizzle-query-in-loop $count")
}
