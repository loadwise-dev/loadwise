package queryloopsrequest

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestLimitSetterSpacing(t *testing.T) {
	for _, sample := range []struct {
		setup        string
		fetch, axios bool
	}{
		{"globalThis.fetch=timedFetch", true, false},
		{"global \t.\nfetch\t = timedFetch", true, false},
		{"globalThis\n. fetch\r\n= timedFetch", true, false},
		{"client.setGlobalDispatcher \n(agent)", true, false},
		{"axios \t.\n defaults.timeout = 5000", false, true},
		{"api.interceptors\n. request.use(addTimeout)", false, true},
		{"globalThis /* shim */ . // wrap\n fetch /* assign */ = timedFetch", true, false},
		{"global\u00a0.\ufefffetch\u2028= timedFetch", true, false},
		{"setGlobalDispatcher /* agent */ (agent)", true, false},
		{"axios // setup\n . /* defaults */ defaults.timeout = 5000", false, true},
		{"api.interceptors\u3000. /* hooks */ request.use(addTimeout)", false, true},
		{"global.fetch === old; globalThis.fetch = wrapper", true, false},
		{"axios.get(url); axios.defaults.timeout = 5000", false, true},
		{"globalThis.fetch === nativeFetch", false, false},
		{"global.fetch==other", false, false},
		{"globalThis.fetch /* test */ === timedFetch", false, false},
		{"global.fetch !== timedFetch", false, false},
		{"global.fetch => wrapper", false, false},
		{"axios.defaultsExtra; api.interceptors.request_2", false, false},
		{"global /* gap */ This.fetch = wrapper", false, false},
		{"globalThis['fetch'] = timedFetch", true, false},
		{"(globalThis as any).fetch = timedFetch", true, false},
		{"// globalThis.fetch = timedFetch", false, false},
		{"const code = 'globalThis.fetch=timedFetch'", false, false},
		{"log('setGlobalDispatcher(agent)')", false, false},
		{"myglobal.fetch=timedFetch", false, false},
		{"client.global.fetch = timedFetch", false, false},
		{"/* axios.defaults.timeout = 1000 */", false, false},
		{"api.interceptors['request'].use(timeout)", false, true},
		{"const help = 'api.interceptors.request.use(timeout)'", false, false},
		{"globalThis.fetch(url)", false, false},
		{"setGlobalDispatcher; axios.get(url)", false, false},
	} {
		context := &rule.Context{Text: sample.setup, File: parseClientSource(sample.setup)}
		if projectSetsLimit(model.HttpLibraryFetch, context) != sample.fetch ||
			projectSetsLimit(model.HttpLibraryAxios, context) != sample.axios {
			t.Errorf("wrong limit classification for %q", sample.setup)
		}
	}
}

func TestCompactFetchOverrideBlocksConfirmation(t *testing.T) {
	const source = `import "./setup"; import "server-only";
export async function load() {
  const response = await fetch("https://api.example.org/items");
  return response.json();
}`
	for _, proofOnly := range []bool{false, true} {
		for setup, want := range map[string]int{
			"globalThis /* wrap */ .fetch = timedFetch;":                       0,
			"globalThis.fetch=timedFetch;":                                     0,
			"globalThis.fetch\t\n= timedFetch;":                                0,
			"const code = 'globalThis.fetch = timedFetch';":                    1,
			"myglobal.fetch=timedFetch;":                                       1,
			"function patch(globalThis: any) { globalThis.fetch=timedFetch; }": 1,
			"globalThis['fetch'] = timedFetch;":                                0,
			"globalThis.fetch === timedFetch;":                                 1,
		} {
			files := map[string]string{"src/setup.ts": setup}
			if got := confirmedURLsWithFiles(t, source, proofOnly, files); len(got) != want {
				t.Errorf("proofOnly=%v setup=%q: got %d confirmations, want %d", proofOnly, setup, len(got), want)
			}
		}
	}
}
