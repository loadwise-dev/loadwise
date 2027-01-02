package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestQueryAccessAndDirectID(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/@prisma/client/index.d.ts": `export declare class PrismaClient {
   user: {findUnique(args:object):Promise<object>; update(args: object):Promise<object>; deleteMany(args:object):Promise<number>};
   $queryRaw(sql:string):Promise<unknown>;
 }`,
		"store.ts": `import {PrismaClient} from '@prisma/client';
 const id = 5;
 export class Store {
   constructor(private readonly db: PrismaClient) {}
   async lookup(id:number) { return this.db.user.findUnique({where:{id}}); }
   async explicit(key:number) { return this.db.user.findUnique({where:{id:key}}); }
   async captured(key:number) { return this.db.user.findUnique({where:{id}}); }
   async delegated(key:number) { return this.lookup(key); }
   async patched(id:number) { return this.db.user.findUnique({where:{id,...other}}); }
   async fallback(id:number=5) { return this.db.user.findUnique({where:{id}}); }
   async wrapped(id:number) { return this.db.user.findUnique({where:{id:normalize(id)}}); }
   async write(id:number) { return this.db.user.update({where:{id},data:{}}); }
   async remove() { await this.db.user.deleteMany({}); }
   async borrowed(fake: {user: PrismaClient["user"]}) { return fake.user.findUnique({where:{id}}); }
   async raw() { return this.db.$queryRaw("SELECT 1"); }
   async detached(id:number) { this.db.user.findUnique({where:{id}}); }
   lazy(id:number) { return this.db.user.findUnique({where:{id}}); }
 }`,
	})
	summaries := FunctionSummaries(project.Program)
	source := project.File(t, "store.ts")
	for _, sample := range []struct {
		method string
		access model.QueryAccess
		direct bool
	}{
		{"lookup", model.QueryRead, true},
		{"explicit", model.QueryRead, true},
		{"captured", model.QueryRead, false},
		{"delegated", model.QueryRead, false},
		{"patched", model.QueryRead, false},
		{"fallback", model.QueryRead, false},
		{"wrapped", model.QueryRead, false},
		{"write", model.QueryWrite, false},
		{"remove", model.QueryWrite, false},
		{"borrowed", model.QueryUnknown, false},
		{"raw", model.QueryUnknown, false},
		{"detached", model.QueryUnknown, false},
		{"lazy", model.QueryUnknown, false},
	} {
		method := testprogram.Find(source, func(node *ast.Node) bool { return ast.IsMethodDeclaration(node) && node.Name().Text() == sample.method })
		summary := summaries.SummaryOf(method)
		if summary == nil || len(summary.Queries) != 1 {
			t.Errorf("%s: want one query, got %v", sample.method, summary)
			continue
		}
		fact := summary.Queries[0].Fact
		var parameter *ast.Node
		if sample.direct {
			parameter = tsx.Parameters(method)[0]
		}
		if fact.Access != sample.access || fact.IDParameter != parameter {
			t.Errorf("%s: access=%v direct parameter=%v", sample.method, fact.Access, fact.IDParameter != nil)
		}
	}
}

func TestSerialRowServiceShorthandAcrossFiles(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"package.json":                           `{"name":"app"}`,
		"prisma/schema.prisma":                   "model User {\n  id Int @id\n}\n",
		"node_modules/@prisma/client/index.d.ts": "export declare class PrismaClient {}",
		"store.ts": `import { PrismaClient } from '@prisma/client';
 const id = 1;
 export class Store {
   constructor(private readonly db: PrismaClient) {}
   async lookup(id: number) { return this.db.user.findUnique({where:{id}}); }
   async fixed(key: number) { return this.db.user.findUnique({where:{id}}); }
   async override(id: number) { return this.db.user.findUnique({where:{id,...other}}); }
   async wrapper(key: number) { return this.lookup(42); }
 }`,
		"reader.ts": `import { Store } from './store.js';
 class Reader {
   constructor(private readonly store: Store) {}
   async read(rows: {id:number}[]) {
     for (const row of rows) {
       await this.store.fixed(row.id);
       await this.store.override(row.id);
       await this.store.wrapper(row.id);
       await this.store.lookup(row.id);
     }
   }
 }`,
	})
	assertSerialRowRead(t, project, "reader.ts", "this.store.lookup(row.id)")
}
