package datastoresevidence

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRedisAdvice(t *testing.T) {
	for _, test := range []struct {
		method  string
		flavour redisFlavourName
		fits    bool
		advice  string
	}{
		{"hGet", nodeRedis, true, "Batch them with `缓存.hmGet(key, fields)`, or queue the commands on `缓存.multi()` and `execAsPipeline()` once"},
		{"DEL", ioredis, true, "Batch them with `缓存.del(...keys)`, or queue the commands on `缓存.pipeline()` and `exec()` once"},
		{"set", ioredis, false, "Queue the commands on `缓存.pipeline()` and `exec()` once"},
		{"hGetAll", nodeRedis, true, "Queue the commands on `缓存.multi()` and `execAsPipeline()` once"},
	} {
		want := "`缓存." + test.method + "` runs once per item, one network round trip each. " + test.advice + ". Ignore if each command depends on the previous reply."
		if got := redisMessage("缓存", test.method, test.flavour, test.fits); got != want {
			t.Errorf("%s: got %q, want %q", test.method, got, want)
		}
	}
	message := incrThenExpireMessage("db", "hIncrBy", "pExpireAt")
	if !strings.Contains(message, "`db.multi().hIncrBy(key).pExpireAt(key, ttl, 'NX').exec()`") {
		t.Errorf("lost original command spelling: %s", message)
	}
}

func redisTestCall(t *testing.T, source, method string) (*ast.Node, *ast.Node) {
	t.Helper()
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/redis.ts", Path: "/redis.ts"}, source, core.ScriptKindTS)
	for _, node := range tsx.Preorder(file) {
		if !ast.IsCallExpression(node) {
			continue
		}
		if name := redisMethodName(node.Expression()); name != nil && name.Text() == method {
			return node, file.Statements.Nodes[0]
		}
	}
	t.Fatalf("no %s call in %s", method, source)
	return nil, nil
}

func TestFollowingExpire(t *testing.T) {
	for _, test := range []struct{ source, want string }{
		{"db.incr(名); other.expire(名); db.expire(other); db.pExpireAt(/* 🕰 */ (名 as string), 1); db.expire(名);", "pExpireAt"},
		{"db.incr(名); if (ok) return; (db!).EXPIRE(名);", "EXPIRE"},
		{"db['incr'](名); db['expire'](名, 30);", "expire"},
		{"db.incr(名); db[expire](名, 30);", ""},
		{"db.incr(名); if (ok) return; else throw err; db.expire(名);", ""},
		{"db.incr(名); const fn = () => db.expire(名);", ""},
		{"if (flag) db.incr(名); else db.expire(名);", ""},
		{"const pair = [db.incr(名), db.pExpire(名)];", "pExpire"},
		{"switch (n) { case 1: db.incr(名); break; default: db.expire(名); }", ""},
		{"{ db.incr(名); } db.expire(名);", "expire"},
	} {
		call, _ := redisTestCall(t, "function count() {"+test.source+"}", "incr")
		var got string
		if match := followingExpire(call, nil); match != nil {
			got = match.Text()
		}
		if got != test.want {
			t.Errorf("%s: got %q, want %q", test.source, got, test.want)
		}
	}
}

func TestRedisBatches(t *testing.T) {
	for _, test := range []struct {
		body                   string
		batched, flushed, scan bool
	}{
		{"db.del(...keys)", true, false, false},
		{"db.del(([key] as string[]))", false, false, false},
		{"db.del(...[key])", false, false, false},
		{"db.del([key, other])", true, false, false},
		{"db.del([...keys])", true, false, false},
		{"scanner.scan(row); db.del(key)", false, false, false},
		{"this.db.scan(cursor); this.db.del(key)", false, false, true},
		{"this.scanner.scan(row); this.db.del(key)", false, false, false},
		{"keys.push(item); if (keys.length >= 3) db.del(keys)", false, true, false},
		{"keys['push'](item); if (keys['length'] >= 3) db['del'](keys)", false, true, false},
		{"keys.push(item); if (keys.length < 3) db.del(keys)", false, false, false},
		{"items.map(x => keys.push(x)); if (keys.length === 3) db.del(keys)", false, false, false},
		{"db.hScan(cursor); db.del(key)", false, false, true},
		{"db['hScan'](cursor); db['del'](key)", false, false, true},
		{"items.map(x => db.scan(x)); db.del(key)", false, false, false},
		{"while (nested) { db.scan(cursor); } db.del(key)", false, false, false},
	} {
		call, owner := redisTestCall(t, "while (more) {"+test.body+"}", "del")
		receiver := call.Expression().Expression()
		if isAlreadyBatched(call) != test.batched || isFlushedBatch(call, owner) != test.flushed || isScanCursorLoop(owner, receiver, &rule.Context{}) != test.scan {
			t.Errorf("unexpected loop classification for %s", test.body)
		}
	}
	for _, test := range []struct {
		source string
		fits   bool
	}{
		{"db.set(k, v)", true},
		{"db.set(k, v, 'NX')", false},
	} {
		call, _ := redisTestCall(t, test.source, "set")
		if batchFits(call, "SET", nil, nil) != test.fits {
			t.Errorf("unexpected MSET fit for %s", test.source)
		}
	}
}
