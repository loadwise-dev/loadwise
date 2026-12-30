package queryloops

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestPrismaFirstRequiresNullableReads(t *testing.T) {
	const ruleID = "prisma-first-materialization"
	const lookup = "(await db.team.findMany())[0]"
	const first = "await db.team.findFirst()"
	for _, example := range []struct {
		name, before, after string
	}{
		{"optional direct", "return " + lookup + "?.id;", "return (" + first + ")?.id;"},
		{"optional element", "return " + lookup + "?.['id'];", "return (" + first + ")?.['id'];"},
		{"guarded binding", "const team = " + lookup + "; if (!team) return; return team.id;", "const team = " + first + "; if (!team) return; return team.id;"},
		{"optional binding", "const team = " + lookup + "; return team?.id;", "const team = " + first + "; return team?.id;"},
		{"plain access", "return " + lookup + ".id;", ""},
		{"plain element", "return " + lookup + "['id'];", ""},
		{"typed binding excludes null", "const team: Team | undefined = " + lookup + "; return team?.id;", ""},
		{"unguarded binding", "const team = " + lookup + "; return team.id;", ""},
		{"non-exiting check", "const team = " + lookup + "; if (!team) warn(); return team.id;", ""},
		{"stale second result", "return (await db.team.findMany())[1]?.id;", ""},
	} {
		sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{{
			Name:   example.name,
			File:   "teams.ts",
			Target: "findMany(",
			Code:   example.before,
			Want:   example.after,
		}})
	}
	sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{
		{
			Name:   "JSDoc result must satisfy object",
			File:   "teams.js",
			Target: "findMany(",
			Code:   "/** @satisfies {object} */\nconst team = " + lookup + "; return team?.id;",
		},
		{
			Name:   "JSDoc binding excludes null",
			File:   "teams.js",
			Target: "findMany(",
			Code:   "/** @type {Team | undefined} */\nconst team = " + lookup + "; return team?.id;",
		},
	})
}

func TestPrismaTopKPreservesExistingOrder(t *testing.T) {
	const ruleID = "prisma-top-k-materialization"
	const ranking = ").sort((left, right) => right.score - left.score).slice(0, 5);"
	sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{
		{
			Name:   "literal array keeps secondary ordering",
			File:   "scores.ts",
			Target: "sort(",
			Code:   "return (await db.team.findMany({ orderBy: [{ name: 'asc' }, { id: 'desc' }] })" + ranking,
			Want:   "return await db.team.findMany({ orderBy: [{ score: 'desc' }, { name: 'asc' }, { id: 'desc' }], take: 5 });",
		},
		{
			Name:   "literal object keeps secondary ordering",
			File:   "scores.ts",
			Target: "sort(",
			Code:   "return (await db.team.findMany({ orderBy: { id: 'asc' } })" + ranking,
			Want:   "return await db.team.findMany({ orderBy: [{ score: 'desc' }, { id: 'asc' }], take: 5 });",
		},
		{
			Name:   "shorthand array must not become a nested array",
			File:   "scores.ts",
			Target: "sort(",
			Code:   "const orderBy = [{ id: 'asc' }]; return (await db.team.findMany({ orderBy })" + ranking,
		},
		{
			Name:   "dynamic order may return an array",
			File:   "scores.ts",
			Target: "sort(",
			Code:   "return (await db.team.findMany({ orderBy: getOrder() })" + ranking,
		},
		{
			Name:   "commented arguments cannot drop ordering and limit",
			File:   "scores.ts",
			Target: "sort(",
			Code:   "return (await db.team.findMany(/* existing defaults */)" + ranking,
		},
	})
}

func TestPrismaFilterPreservesQuery(t *testing.T) {
	const ruleID = "prisma-filter-materialization"
	const predicate = ").filter(team => team.active === true);"
	sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{
		{
			Name:   "adds options to empty call",
			File:   "teams.ts",
			Target: "filter(",
			Code:   "return (await db.team.findMany()" + predicate,
			Want:   "return await db.team.findMany({ where: { active: true } });",
		},
		{
			Name:   "preserves existing condition",
			File:   "teams.ts",
			Target: "filter(",
			Code:   "return (await db.team.findMany({ where: { region: 'west' } })" + predicate,
			Want:   "return await db.team.findMany({ where: { AND: [{ region: 'west' }, { active: true }] } });",
		},
		{
			Name:   "commented arguments cannot drop a filter",
			File:   "teams.ts",
			Target: "filter(",
			Code:   "return (await db.team.findMany(/* include every region */)" + predicate,
		},
		{
			Name:   "an omitted condition cannot become an undefined AND element",
			File:   "teams.ts",
			Target: "filter(",
			Code:   "return (await db.team.findMany({ where: undefined })" + predicate,
		},
	})
}

func TestPGCountPreservesResultTypeAndNumberBinding(t *testing.T) {
	const ruleID = "pg-count-materialization"
	const count = "const count = (await pool.query('SELECT id FROM teams')).rows.length;"
	const fixed = "const count = Number((await pool.query('SELECT COUNT(*) AS total FROM teams')).rows[0].total);"
	for _, example := range []struct {
		name, before, after string
	}{
		{"plain query", count, fixed},
		{"global Number use", "Number('1'); " + count, "Number('1'); " + fixed},
		{"unrelated parameter", "function render(Number) {} " + count, "function render(Number) {} " + fixed},
		{"result type omits total", "const count = (await pool.query<{ id: number }>('SELECT id FROM teams')).rows.length;", ""},
		{"parameter shadows Number", "async function load(Number) { " + count + " }", ""},
		{"import shadows Number", "import { toInt as Number } from './format'; " + count, ""},
		{"destructured binding", "const { parse: Number } = converters; " + count, ""},
		{"hoisted variable", "async function load() { if (flag) { var Number = parse; } " + count + " }", ""},
	} {
		sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{{
			Name:   example.name,
			File:   "teams.ts",
			Target: "length",
			Code:   example.before,
			Want:   example.after,
		}})
	}
}
