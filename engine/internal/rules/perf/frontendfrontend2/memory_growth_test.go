package frontendfrontend2

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func cacheReceivers(t *testing.T, source string) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"history.ts": source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "history.ts"), "performance")
	var receivers []string
	for _, candidate := range candidatesOf(context) {
		receivers = append(receivers, context.NodeText(candidate.write.receiver))
	}
	return receivers
}

func TestCacheCandidatesKeepOnlyLongLivedCollections(t *testing.T) {
	const source = `
	declare function Injectable(options?: object): ClassDecorator;
	const version = 1;
	const history: string[] = [];
	const localHistory: string[] = [];
	export function record(value: string) {
		const localHistory: string[] = [];
		localHistory.push(value);
		history.push(value);
	}
	@Injectable()
	class Singleton {
		eventHistory: string[] = [];
		record(value: string) { this.eventHistory.push(value); }
	}
	@Injectable({scope: 'REQUEST'})
	class PerRequest {
		requestHistory: string[] = [];
		record(value: string) { this.requestHistory.push(value); }
	}
	@Injectable({scope: 'TRANSIENT'})
	class Transient {
		sessionHistory: string[] = [];
		record(value: string) { this.sessionHistory.push(value); }
	}
	`
	if receivers := cacheReceivers(t, source); !slices.Equal(receivers, []string{"history", "this.eventHistory"}) {
		t.Errorf("unexpected cache writes %v", receivers)
	}
}

func TestCacheWritesAndEvictionsBelongToTheirOwnReceiver(t *testing.T) {
	const source = `
	declare function Injectable(): ClassDecorator;
	@Injectable()
	class HistoryService {
		static history: string[] = [];
		static reset() { this.history.length = 0; }
		history: string[] = [];
		draftHistory: string[] = [];
		record = (value: string) => this.history.push(value);
		createDraft() {
			return {
				history: [] as string[],
				draftHistory: [] as string[],
				discard() { this.history.length = 0; },
				record(value: string) { this.draftHistory.push(value); }
			};
		}
	}
	`
	if receivers := cacheReceivers(t, source); !slices.Equal(receivers, []string{"this.history"}) {
		t.Errorf("expected only the service history, got %v", receivers)
	}
}

func TestCacheKeysAreJudgedAtTheWrite(t *testing.T) {
	const source = `
	const locales = ["en", "fr"];
	const resourceCache = new Map<string, string>();
	const originalCache = new Map<string, string>();
	export function translate(locale: string) {
		const normalizedLocale = locales.includes(locale) ? locale : "en";
		const normalizedKey = ` + "`translation:${normalizedLocale}`" + `;
		const originalKey = ` + "`translation:${locale}`" + `;
		if (!resourceCache.has(normalizedKey)) resourceCache.set(normalizedKey, normalizedLocale);
		if (!originalCache.has(originalKey)) originalCache.set(originalKey, normalizedLocale);
	}
	`
	project := testprogram.New(t, map[string]string{"translations.ts": source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "translations.ts"), "performance")
	var unbounded []string
	for _, candidate := range candidatesOf(context) {
		if !candidate.contextual {
			unbounded = append(unbounded, context.NodeText(candidate.write.receiver))
		}
	}
	if !slices.Equal(unbounded, []string{"originalCache"}) {
		t.Errorf("expected only the raw locale key to be unbounded, got %v", unbounded)
	}
}

func TestCacheFinitePrimitiveKeys(t *testing.T) {
	const source = `
	const modeCache = new Map<bigint, string>();
	const dynamicCache = new Map<bigint, string>();
	const presetCache = new Map<string, string>();
	const requestCache = new Map<string, string>();
	export function remember(mode: 1n | 2n, id: bigint, preset: "long" | "short", locale: string) {
		if (!modeCache.has(mode)) modeCache.set(mode, locale);
		if (!dynamicCache.has(id)) dynamicCache.set(id, locale);
		const presetKey = ` + "`format:${preset}`" + `;
		const requestKey = ` + "`format:${preset}:${locale}`" + `;
		if (!presetCache.has(presetKey)) presetCache.set(presetKey, locale);
		if (!requestCache.has(requestKey)) requestCache.set(requestKey, locale);
	}
	`
	if receivers := cacheReceivers(t, source); !slices.Equal(receivers, []string{"dynamicCache", "requestCache"}) {
		t.Errorf("expected only unconstrained bigint and locale keys, got %v", receivers)
	}
}

func BenchmarkLocalCollectionWrites(b *testing.B) {
	var source strings.Builder
	const functionCount = 64
	for i := range functionCount {
		fmt.Fprintf(&source, "export function collect%d(values: string[]) { const rows = []; for (const value of values) rows.push(value); return rows; }\n", i)
	}
	project := testprogram.New(b, map[string]string{"reports.ts": source.String()})
	file := project.File(b, "reports.ts")
	b.ReportAllocs()
	for b.Loop() {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		if found := candidatesOf(context); len(found) != 0 {
			b.Fatalf("found %d cache writes in local collections", len(found))
		}
	}
}
