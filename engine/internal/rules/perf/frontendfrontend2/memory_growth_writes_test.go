package frontendfrontend2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestCacheStaticMemberDispatch(t *testing.T) {
	const source = `
	const userCache = new Map<string, string>();
	const eventCache = new Set<string>();
	const sessionHistory: string[] = [];
	const dynamicHistory: string[] = [];
	const fixedCache = new Map<string, string>();
	export function update(userId: string, method: "push" | "unshift") {
		if (!userCache.has(userId)) (userCache)["set"](userId, userId);
		if (!eventCache["has"](userId)) (eventCache.add)(userId);
		sessionHistory["push"](userId);
		dynamicHistory[method](userId);
		if (!fixedCache.has("only")) fixedCache["set"]("only", userId);
	}
	declare function Injectable(): ClassDecorator;
	@Injectable()
	class SessionService {
		history: string[] = [];
		record(value: string) { this["history"].unshift(value); }
	}
	`
	project := testprogram.New(t, map[string]string{"history.ts": source})
	file := project.File(t, "history.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var anchors []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == cacheRuleID {
			anchors = append(anchors, context.NodeText(report.Node))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	want := []string{`"set"`, "add", `"push"`, "unshift"}
	if !slices.Equal(anchors, want) {
		t.Errorf("got anchors %v, want %v", anchors, want)
	}
}

func TestCacheStaticEvictionAndSizeGuards(t *testing.T) {
	const source = `
	const userCache = new Map<string, string>();
	const resetHistory: string[] = [];
	const cappedHistory: string[] = [];
	const trimHistory: string[] = [];
	const eventHistory: string[] = [];
	const dictionaryCache: Record<string, string> = {};
	export function update(userId: string) {
		if (!userCache.has(userId)) userCache.set(userId, userId);
		userCache["delete"](userId);
		resetHistory.push(userId);
		resetHistory["length"] = 0;
		if (cappedHistory["length"] < 32) cappedHistory.push(userId);
		trimHistory.push(userId);
		trimHistory["shift"]();
		eventHistory.push(userId);
		if (eventHistory["length"] > 0) log();
		if (!dictionaryCache[userId]) dictionaryCache[userId] = dictionaryCache["clear"];
	}
	declare function Injectable(): ClassDecorator;
	@Injectable()
	class SessionService {
		history: string[] = [];
		record(value: string) { this.history.push(value); }
		reset() { this["history"].length = 0; }
	}
	`
	if got := cacheReceivers(t, source); !slices.Equal(got, []string{"eventHistory", "dictionaryCache"}) {
		t.Errorf("unexpected cache growth %v", got)
	}
}

func TestCacheListInsertionAndEviction(t *testing.T) {
	const source = `
	const frontHistory: string[] = [];
	const literalHistory: string[] = [];
	const numericHistory: number[] = [];
	const cappedHistory: string[] = [];
	const slicedHistory: string[] = [];
	const ringHistory: string[] = [];
	const emptyHistory: string[] = [];
	let next = 0;
	export function record(userId: string) {
		frontHistory.unshift(userId);
		literalHistory.push("tick");
		numericHistory.unshift(1);
		cappedHistory.unshift(userId);
		if (cappedHistory.length > 16) cappedHistory.pop();
		slicedHistory.push(userId);
		slicedHistory.splice(0, slicedHistory.length - 16);
		ringHistory[next++ % 16] = userId;
		emptyHistory.push();
		emptyHistory.unshift();
	}
	`
	want := []string{"frontHistory", "literalHistory", "numericHistory"}
	if got := cacheReceivers(t, source); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCacheGrowthRequiresBuiltInMapOrSet(t *testing.T) {
	const source = `
	declare class Map { has(key: string): boolean; set(key: string, value: string): void }
	declare class Set { has(key: string): boolean; add(key: string): void }
	const userCache = new Map();
	const eventCache = new Set();
	export function record(userId: string) {
		if (!userCache.has(userId)) userCache.set(userId, userId);
		if (!eventCache.has(userId)) eventCache.add(userId);
	}
	declare function Injectable(): ClassDecorator;
	@Injectable()
	class UserService {
		usersCache = new Map();
		save(userId: string) {
			if (!this.usersCache.has(userId)) this.usersCache.set(userId, userId);
		}
	}
	`
	if got := cacheReceivers(t, source); len(got) != 0 {
		t.Errorf("shadowed constructors were treated as built-ins: %v", got)
	}
}

func TestCacheGrowthKeepsBuiltInConstructorAliases(t *testing.T) {
	const source = `
	const Set = globalThis.Set;
	const userCache = new Set<string>();
	const literalCache = new Map<string, string>();
	export function addUser(userId: string) {
		if (!userCache.has(userId)) userCache.add(userId);
		if (!literalCache.has("name")) literalCache.set("name", userId);
	}
	`
	if got := cacheReceivers(t, source); !slices.Equal(got, []string{"userCache"}) {
		t.Errorf("expected the built-in Set, got %v", got)
	}
}

func TestCacheGrowthPrefersFirstRequestWriteInSourceOrder(t *testing.T) {
	const source = `
	const userCache = new Map<string, string>();
	export function record(code: string, userId: string, sessionId: string) {
		if (!userCache.has(code)) userCache.set(code, code);
		userCache.set(userId, code);
		userCache.set(sessionId, code);
	}
	`
	project := testprogram.New(t, map[string]string{"users.ts": source})
	file := project.File(t, "users.ts")
	cache := moduleLevelCaches(file, project.Checker)[0]
	slices.Reverse(cache.references)
	finding := growingWrite(cache.references, cache.shape, cache.name, project.Checker)
	if finding == nil || finding.contextual || testprogram.Text(file, finding.write.key) != "userId" {
		t.Errorf("expected first request-derived key, got %+v", finding)
	}
}

func BenchmarkCacheGrowthWrites(b *testing.B) {
	const count = 128
	for _, fixture := range []struct {
		name        string
		declaration string
		write       string
	}{
		{"list", "const history: string[] = [];", "history.push(userId);"},
		{"map", "const userCache = new Map<string, string>();", "if (!userCache.has(userId)) userCache.set(userId, userId);"},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			source := fixture.declaration + "\nexport function record(userId: string) {\n" + strings.Repeat(fixture.write+"\n", count) + "}"
			project := testprogram.New(b, map[string]string{"users.ts": source})
			cache := moduleLevelCaches(project.File(b, "users.ts"), project.Checker)[0]
			b.ReportAllocs()
			for b.Loop() {
				if finding := growingWrite(cache.references, cache.shape, cache.name, project.Checker); finding == nil || finding.contextual {
					b.Fatal("expected an unbounded collection")
				}
			}
		})
	}
}
