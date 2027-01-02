package ormcartesian2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestNamedPrismaCountProjection(t *testing.T) {
	const client = `export interface UserDelegate { findMany(options: object): Promise<object[]> }`
	const setup = `import type {UserDelegate} from "@prisma/client";
declare const users: UserDelegate;
declare const fake: {findMany(options: object): void};
declare function inspect(value: unknown): void;
`
	const fields = `const fields = { id: true, _count: { select: { posts: true } } }; `
	const query = `users.findMany({take: 5, select: fields});`
	confirmed := []string{evidence.PagedRelationCount}
	for _, sample := range []struct {
		name, source string
		want         []string
	}{
		{"named select", fields + query, confirmed},
		{"plain options", fields + `users.findMany({where: {}, take: 5, select: fields});`, confirmed},
		{"options getter", fields + `users.findMany({get where() { this.select._count.select.posts = false; return {}; }, take: 5, select: fields});`, nil},
		{"shared with accessor", fields + `users.findMany({get where() { this.include._count.select.posts = false; return {}; }, include: fields});` + query, nil},
		{"options setter", fields + `users.findMany({set where(value: object) { this.select._count.select.posts = false; }, take: 5, select: fields});`, nil},
		{"shorthand include", `const include = {_count: true} as const; users.findMany({take: 3, include});`, confirmed},
		{"local and typed", `function list() { const fields = {_count: true} satisfies object; type Fields = typeof fields; ` + query + "}", confirmed},
		{"two reads", fields + query + `users.findMany({take: -4, select: fields});`, []string{evidence.PagedRelationCount, evidence.PagedRelationCount}},
		{"shadowed mutation", fields + `function change(fields: any) { fields._count = false; }` + query, confirmed},
		{"single row fallback", fields + `users.findMany({take: 1, select: fields});`, []string{""}},
		{"no page", fields + `users.findMany({select: fields});`, nil},
		{"zero page", fields + `users.findMany({take: 0, select: fields});`, nil},
		{"disabled", `const fields = {_count: false};` + query, nil},
		{"export", "export " + fields + query, nil},
		{"separate export", fields + query + `export {fields as view};`, nil},
		{"import", `import {fields} from "./fields";` + query, nil},
		{"mutable", `let fields = {_count: true};` + query, nil},
		{"write", fields + `fields._count.select.posts = false;` + query, nil},
		{"alias", fields + `const alias = fields; alias._count.select.posts = false;` + query, nil},
		{"shallow copy", fields + `const copy = {...fields}; copy._count.select.posts = false;` + query, nil},
		{"other delegate", fields + `fake.findMany({select: fields});` + query, nil},
		{"unknown consumer", fields + `inspect({fields});` + query, nil},
		{"shared nested value", `const posts = {}; const fields = {_count: {select: {posts}}};` + query, nil},
		{"computed", `const fields = {_count: true, [key]: false};` + query, nil},
		{"opaque spread", `const fields = {_count: true, ...other};` + query, nil},
		{"getter", `const fields = {get _count() { return true; }};` + query, nil},
		{"overridden", fields + `users.findMany({take: 5, select: fields, ...other});`, nil},
		{"inline fallback", fields + `inspect(fields); users.findMany({take: 5, include: {_count: true}});`, confirmed},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@prisma/client/index.d.ts": client,
				"main.ts":                                setup + sample.source,
				"fields.ts":                              "export " + fields,
			})
			got := prismaAggregateReasons(project, project.File(t, "main.ts"))
			if !slices.Equal(got, sample.want) {
				t.Errorf("got %q, want %q", got, sample.want)
			}
		})
	}
}
