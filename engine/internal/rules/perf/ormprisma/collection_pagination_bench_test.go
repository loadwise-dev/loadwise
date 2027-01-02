package ormprisma

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func BenchmarkRepeatedOptionSpreads(b *testing.B) {
	for _, count := range []int{8, 128, 512} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			source := "function options() { const page = {take: 5}; return [" + strings.Repeat("{...page},", count) + "]; }"
			project := testprogram.New(b, map[string]string{"options.ts": source})
			file := project.File(b, "options.ts")
			options := testprogram.Find(file, ast.IsReturnStatement).Expression().Elements()
			b.ReportAllocs()
			for b.Loop() {
				for _, option := range options {
					limit := effectiveLimit(option, []string{"take"}, project.Checker, 0)
					if limit == nil || limit.Count == nil || *limit.Count != 5 {
						b.Fatalf("unexpected limit %+v", limit)
					}
				}
			}
		})
	}
}

func BenchmarkCollectionChainLimit(b *testing.B) {
	for _, sample := range []struct {
		name, expression string
		limited          bool
	}{
		{"direct", "db.findMany()", false},
		{"open", "db.select('*').from('items').where({active:true}).orderBy('id').getMany()", false},
		{"paged", "db.select('*').from('items').where({active:true}).orderBy('id').take(20).getMany()", true},
	} {
		b.Run(sample.name, func(b *testing.B) {
			call := collectionStatement(sample.expression).Expression()
			b.ReportAllocs()
			for b.Loop() {
				if (chainLimit(call) != nil) != sample.limited {
					b.Fatal("unexpected limit")
				}
			}
		})
	}
}

func BenchmarkDerivedCollection(b *testing.B) {
	for _, sample := range []struct{ name, body, want string }{
		{"derived", "return rows.map(row => row.id).filter(Boolean).slice(0, 10);", "bounded"},
		{"options", "const page = {take: 5}; return await db.user.findMany(page);", "bounded"},
		{"open", "return await db.user.findMany();", "large"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			project := testprogram.New(b, map[string]string{
				"node_modules/@prisma/client/index.d.ts": `
					export interface UserDelegate { findMany(args?: {take?: number}): Promise<{id: string}[]> }
					export class PrismaClient { user: UserDelegate }
				`,
				"main.ts": `import { PrismaClient } from '@prisma/client';
					const db = new PrismaClient();
					async function run(rows: {id: string}[]) {` + sample.body + "}",
			})
			file := project.File(b, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			input := testprogram.Find(file, ast.IsReturnStatement).Expression()
			b.ReportAllocs()
			for b.Loop() {
				if got := CollectionProvenance(input, context); string(got.Size) != sample.want {
					b.Fatalf("unexpected provenance %+v", got)
				}
			}
		})
	}
}
