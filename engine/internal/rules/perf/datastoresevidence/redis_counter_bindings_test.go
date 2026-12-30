package datastoresevidence

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRedisCounterExpiryBindings(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/redis/package.json": `{"name":"redis","types":"index.d.ts","version":"5.0.0"}`,
		"node_modules/redis/index.d.ts": `
			export interface RedisClient {
				incr(key: string): Promise<number>
				expire(key: string, seconds: number): Promise<boolean>
			}`,
		"counters.ts": `
import type { RedisClient } from "redis";
declare const other: RedisClient;
async function newKey(client: RedisClient, key: string) {
  await client.incr(key);
  { const key = "another"; await client.expire(key, 30); }
}
async function newClient(client: RedisClient, key: string) {
  await client.incr(key);
  { const client = other; await client.expire(key, 30); }
}
async function newOwner(client: RedisClient, record: { key: string }) {
  await client.incr(record.key);
  { const record = { key: "other" }; await client.expire(record.key, 30); }
}
async function newIndex(client: RedisClient, keys: string[], index: number) {
  await client.incr(keys[index]);
  { const index = 1; await client.expire(keys[index], 30); }
}
async function composite(client: RedisClient, record: { name: string }) {
  await client.incr("count:" + record.name);
  { await client.expire("count:" + record.name, 30); }
}
async function nested(client: RedisClient, key: string) {
  await client.incr(key);
  { await client.expire(key, 30); }
}
async function later(client: RedisClient, key: string) {
  await client.incr(key);
  { const key = "another"; await client.expire(key, 30); }
  await client.expire(key, 30);
}
`,
	})
	file := project.File(t, "counters.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var owners []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		owners = append(owners, tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text())
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			CheckRedisCall(context, node)
		}
	}
	if want := []string{"composite", "nested", "later"}; !slices.Equal(owners, want) {
		t.Fatalf("reported %q, want %q", owners, want)
	}
}
