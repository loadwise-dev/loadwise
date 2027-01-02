package queryloopsrequest

import (
	"slices"
	"strings"
	"testing"
)

func TestAwaitedServerHelperRequiresConsumedResponse(t *testing.T) {
	const source = `
export async function lookup(value: string) {
  const response = await fetch("https://api.example.org/profile", { headers: { Authorization: value } });
  const data = await response.json();
  return data.id;
}
export async function serve() {
  let result: string | undefined;
  const key = (process.env.PROFILE_TOKEN ?? "").trim();
  if (!key) { return; }
  const id = await lookup(key);
  return id;
}`
	for _, proofOnly := range []bool{false, true} {
		const assignment = "const id = await lookup(key);\n  return id;"
		for _, use := range []string{assignment, "result = await lookup(key);", "return await lookup(key);", "await lookup(key);"} {
			caller := strings.Replace(source, assignment, use, 1)
			if got := confirmedURLsForMode(t, caller, proofOnly); !slices.Equal(got, []string{"https://api.example.org/profile"}) {
				t.Errorf("proofOnly=%v: missing consumed response for %q: %q", proofOnly, use, got)
			}
		}
		assigned := strings.Replace(source, assignment, "result = await lookup(key);", 1)
		for _, test := range []struct {
			guard string
			want  int
		}{
			{"if (value) return;", 0},
			{"if (value) { throw Error(); }", 0},
			{"if (!value) return;", 1},
			{"if (value) { console.log('available'); }", 1},
			{"try { return; } finally { console.log('ready'); }", 0},
			{"try { throw Error(); } catch { return; }", 0},
			{"try { throw Error(); } catch { console.log('recovered'); }", 1},
			{"try {} finally { return; }", 0},
			{"try {} finally { console.log('ready'); }", 1},
			{"if (value) try {} finally { throw Error(); }", 0},
		} {
			changed := strings.Replace(assigned, "const response", test.guard+" const response", 1)
			if got := confirmedURLsForMode(t, changed, proofOnly); len(got) != test.want {
				t.Errorf("proofOnly=%v: helper guard %q confirmed %q, want %d", proofOnly, test.guard, got, test.want)
			}
		}
		for _, test := range []struct {
			branch string
			want   int
		}{
			{"if (value) return; else", 0},
			{"if (!value) return; else", 1},
			{"if (!value)", 0},
			{"if (value)", 1},
			{"if (0)", 0},
			{"if (true)", 1},
		} {
			changed := strings.Replace(assigned, "const response", test.branch+" { const response", 1)
			changed = strings.Replace(changed, "return data.id;", "return data.id; }", 1)
			if got := confirmedURLsForMode(t, changed, proofOnly); len(got) != test.want {
				t.Errorf("proofOnly=%v: enclosing guard %q confirmed %q", proofOnly, test.branch, got)
			}
		}
		for _, test := range []struct {
			parameters, arguments, guard string
			want                         int
		}{
			{"value: string, skip = true", "key", "if (skip) return;", 0},
			{"value: string, skip = true", "key, undefined", "if (skip) return;", 0},
			{"value: string, skip = true", "key, false", "if (skip) return;", 1},
			{"value: string, enabled = false", "key", "if (!enabled) return;", 0},
			{"value: string, skip = true, reset = (skip = false)", "key", "if (skip) return;", 1},
			{"value: string, reset = (value = '')", "key", "if (value) return;", 1},
			{"value: string, reset = (value = '')", "key, undefined", "if (value) return;", 1},
			{"value: string, reset = (value = '')", "key, 'provided'", "if (value) return;", 0},
			{"value: string, { reset = (value = '') } = {}", "key", "if (value) return;", 1},
			{"value: string, copy = value", "key", "if (value) return;", 0},
			{"value: string, reset = () => value = ''", "key", "if (value) return;", 0},
			{"value: string, reset = ((value: string) => value = '')('other')", "key", "if (value) return;", 0},
			{"value = ''", "key", "if (value) return;", 0},
		} {
			changed := strings.NewReplacer("lookup(value: string)", "lookup("+test.parameters+")",
				"lookup(key)", "lookup("+test.arguments+")", "const response", test.guard+" const response").Replace(assigned)
			if got := confirmedURLsForMode(t, changed, proofOnly); len(got) != test.want {
				t.Errorf("proofOnly=%v: helper default %+v confirmed %q", proofOnly, test, got)
			}
		}
		reset := strings.NewReplacer("lookup(value: string)", "lookup(value: string, reset = (value = ''))",
			"const response", "if (!value) { const response", "return data.id;", "return data.id; }").Replace(assigned)
		if got := confirmedURLsForMode(t, reset, proofOnly); !slices.Equal(got, []string{"https://api.example.org/profile"}) {
			t.Errorf("proofOnly=%v: missed reachable request after parameter reset: %q", proofOnly, got)
		}
		for _, change := range []struct{ before, after string }{
			{"async function lookup", "async function* lookup"},
			{assignment, "result ||= await lookup(key);"},
			{assignment, "result &&= await lookup(key);"},
			{assignment, "result ??= await lookup(key);"},
			{assignment, "return key ? undefined : result = await lookup(key);"},
			{"PROFILE_TOKEN", "NEXT_PUBLIC_PROFILE_TOKEN"},
			{"serve()", "serve(process: any)"},
			{"serve()", "serve(lookup: any)"},
			{"const key =", "lookup = async () => 1; const key ="},
			{source, source + "\nlookup = async () => 1;"},
			{"if (!key) { return; }", ""},
			{"if (!key) { return; }", "if (!key) throw Error(); else return;"},
			{`?? ""`, `?? "public"`},
			{"await lookup(key)", "lookup(key)"},
			{"await lookup(key)", "key ? 0 : await lookup(key)"},
			{"await lookup(key)", "!key && await lookup(key)"},
			{"Authorization: value", "Authorization: 'other'"},
			{"headers:", "signal: AbortSignal.timeout(500), headers:"},
			{"const data = await response.json();", "return response;"},
			{"const data = await response.json();", "const data = response.body;"},
			{"const data = await response.json();", "forward(response); const data = await response.json();"},
			{"export async function lookup", "'use client'; export async function lookup"},
			{"export async function lookup", "setGlobalDispatcher(agent); export async function lookup"},
		} {
			changed := strings.Replace(source, change.before, change.after, 1)
			if got := confirmedURLsForMode(t, changed, proofOnly); len(got) != 0 {
				t.Errorf("proofOnly=%v: replacing %q with %q confirmed %q", proofOnly, change.before, change.after, got)
			}
		}
	}
}
