package datastoresevidence

import (
	"math"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestKeysPackageDeclarationOrder(t *testing.T) {
	var declarations []*ast.Node
	for _, path := range []string{
		"/app/redis.d.ts",
		"/app/node_modules/redis-extra/index.d.ts",
		"/app/node_modules/sdk/node_modules/@redis/client/index.d.ts",
		"/app/node_modules/redis/index.d.ts",
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{
			FileName: path, Path: tspath.Path(path),
		}, "declare class RedisClient {}", core.ScriptKindTS)
		declarations = append(declarations, file.Statements.Nodes[0])
	}
	symbol := &ast.Symbol{Declarations: declarations}
	packages := []string{"redis", "@redis/client"}
	if got := symbolPackageFolder(symbol, packages); got != "/app/node_modules/sdk/node_modules/@redis/client" {
		t.Errorf("expected first matching declaration, got %q", got)
	}
	if symbolPackageFolder(nil, packages) != "" || symbolPackageFolder(symbol, []string{"ioredis"}) != "" {
		t.Error("unexpected Redis package match")
	}
}

func TestKeysCallForms(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"client.KEYS()", true},
		{"client['keys' as const]('*')", true},
		{"client.call('KeYs', pattern)", true},
		{"client.send_command('\\u004bEYS', pattern)", true},
		{"client.sendCommand([`KEYS`, pattern])", true},
		{"client.sendCommand(['Keys'])", true},
		{"client.sendCommand([])", false},
		{"client.call()", false},
		{"client.call(('KEYS'))", true},
		{"client.call('KEYS' as const, pattern)", true},
		{"client['sendCommand']((['KEYS' as const, pattern] as string[]))", true},
		{"client.sendCommand(['SCAN', 'KEYS'] as string[])", false},
		{"client.call(command as 'KEYS')", false},
		{"client.call(['SCAN', 'KEYS'])", false},
		{"client.sendCommand([, 'KEYS'])", false},
		{"client.command('keys')", false},
		{"client.call(`K${suffix}`)", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{
			FileName: "/commands.ts", Path: "/commands.ts",
		}, test.source, core.ScriptKindTS)
		call := file.Statements.Nodes[0].Expression()
		if got := isKeysCall(call, redisMethodName(call.Expression())); got != test.want {
			t.Errorf("%s: isKeysCall = %t, want %t", test.source, got, test.want)
		}
	}
}

func TestLiteralAccessOnRedisClients(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/redis/package.json": `{"name":"redis","types":"index.d.ts","version":"5.0.0"}`,
		"node_modules/redis/index.d.ts": `
			export interface RedisClient {
				keys(pattern: string): Promise<string[]>
				sendCommand(args: string[]): Promise<unknown>
				incr(key: string): Promise<number>
				expire(key: string, seconds: number): Promise<boolean>
				get(key: string): Promise<string | null>
				del(keys: string[]): Promise<number>
				scan(cursor: number): Promise<{ cursor: number, keys: string[] }>
			}`,
		"commands.ts": `
			import type { RedisClient } from 'redis';
			declare const client: RedisClient;
			declare const scanner: { scan(id: string): void };
			declare const dynamic: keyof RedisClient;
			client.keys('*');
			client['keys']('*');
			client['sendCommand'](['KEYS', '*']);
			client.sendCommand((['KEYS', '*'] as string[]));
			client['sendCommand'](['SCAN', '0']);
			client[dynamic]('*');
			new Map()['keys']();
			async function load(ids: string[]) {
				await client['incr']('counter');
				await client['expire']('counter', 30);
				for (const id of ids) {
					await client['get'](id);
					await client['del']([id]);
					await client.del([id, id + ':cached']);
					new Map()['get'](id);
				}
				for (const id of ids) {
					scanner.scan(id);
					await client.get(id);
				}
				for (const id of ids) {
					{ const client = scanner; client.scan(id); }
					await client['get'](id);
				}
				let cursor = 0;
				do {
					const page = await client.scan(cursor);
					cursor = page.cursor;
					await client.get(page.keys[0]);
				} while (cursor !== 0);
			}
		`,
	})
	file := project.File(t, "commands.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reports []string
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(context, node)
			CheckRedisCall(context, node)
		}
	}
	if want := []string{"keys", "'keys'", "'sendCommand'", "sendCommand", "'incr'", "'get'", "'del'", "get", "'get'"}; !slices.Equal(reports, want) {
		t.Fatalf("reported methods %v, want %v", reports, want)
	}
}

func TestKeysMajorVersion(t *testing.T) {
	for _, test := range []struct {
		manifest string
		want     float64
		valid    bool
	}{
		{"\uFEFF" + `{"version":"4.7.0"}`, 4, true},
		{`{"version":"\u00a0+05beta"}`, 5, true},
		{`{"version":"0x10"}`, 0, true},
		{`{"version":4.9}`, 4, true},
		{`{"version":["3.1", "6"]}`, 3, true},
		{`{"version":"v4"}`, math.NaN(), true},
		{`{"Version":"3"}`, math.NaN(), true},
		{`{"version":null}`, math.NaN(), true},
		{`null`, 0, false},
		{`{"version":`, 0, false},
	} {
		fileSystem := vfstest.FromMap(map[string]string{"/redis/package.json": test.manifest}, true)
		major := majorVersion(fileSystem, "/redis")
		if (major != nil) != test.valid {
			t.Errorf("unexpected version presence for %s", test.manifest)
		} else if major != nil && *major != test.want && !(math.IsNaN(*major) && math.IsNaN(test.want)) {
			t.Errorf("major version for %s = %v, want %v", test.manifest, *major, test.want)
		}
	}
	if majorVersion(vfstest.FromMap(map[string]string{}, true), "/missing") != nil {
		t.Error("missing manifest should leave the major version unknown")
	}
}

func TestKeysMessage(t *testing.T) {
	major4, major5 := 4.0, 5.0
	const prefix = "`cache.keys()` blocks Redis: it walks the whole keyspace in one command and Redis is single-threaded, so every client waits while it runs and the stall grows with the total key count. Iterate with "
	const suffix = ". For pattern deletes prefer a version/namespace key so no scan is needed. Caveat: SCAN can return a key twice and may miss keys written while it runs."
	const defaultIterator = "`cache.scanIterator({ MATCH, COUNT: 100 })` (yields keys one by one in v4, arrays in v5)"
	for _, test := range []struct {
		client    redisClientInfo
		iteration string
	}{
		{redisClientInfo{flavour: ioredis}, "`for await (const batch of cache.scanStream({ match, count: 100 }))`"},
		{redisClientInfo{flavour: nodeRedis, major: &major4}, "`for await (const key of cache.scanIterator({ MATCH, COUNT: 100 }))` (yields one key per step)"},
		{redisClientInfo{flavour: nodeRedis, major: &major5}, defaultIterator},
		{redisClientInfo{flavour: nodeRedis}, defaultIterator},
	} {
		if got, want := message("cache", &test.client), prefix+test.iteration+suffix; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
