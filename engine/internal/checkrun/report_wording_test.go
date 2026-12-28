package checkrun

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type wordedFinding struct {
	RuleID, Message, ContextualReason, Confidence string
	Line                                          int
	Fix                                           *struct {
		RequiresReview bool
		Changes        []struct{ After string }
	}
}

// wordedFindings runs one checker over the project and returns the findings of the rule.
func wordedFindings(t *testing.T, checker, section, ruleID string, files map[string]string) []wordedFinding {
	t.Helper()
	files["loadwise.config.json"] = `{"rules":{"` + ruleID + `":"error"}}`
	if files["tsconfig.json"] == "" {
		files["tsconfig.json"] = `{"compilerOptions":{"types":[],"target":"ES2022"}}`
	}
	result := runMode(t, writeProject(t, files), []string{"--only", checker, "--json", "--include-contextual", "--all-findings"})
	var report map[string]json.RawMessage
	var checked struct{ Findings []wordedFinding }
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
	if err := json.Unmarshal(report[section], &checked); err != nil {
		t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
	return slices.DeleteFunc(checked.Findings, func(finding wordedFinding) bool { return finding.RuleID != ruleID })
}

func TestBrowserSecretAndDomXssMessagesNameTheSource(t *testing.T) {
	const process = "declare const process: { env: Record<string, string | undefined> };\n"
	secrets := wordedFindings(t, "sec", "security", "client-env-secret-exposed", map[string]string{
		"main.ts": process + "const key = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;",
	})
	if len(secrets) != 1 || !strings.HasPrefix(secrets[0].Message,
		"`NEXT_PUBLIC_STRIPE_SECRET_KEY` is a secret-named variable with the browser-exposed `NEXT_PUBLIC_` prefix") {
		t.Errorf("client secret = %+v", secrets)
	}
	sinks := wordedFindings(t, "sec", "security", "dom-xss-sink", map[string]string{
		"main.ts": "declare const el: HTMLElement;\nel.innerHTML = location.hash;",
	})
	if len(sinks) != 1 || !strings.HasPrefix(sinks[0].Message, "`location.hash` reaches `innerHTML` unsanitized") {
		t.Errorf("dom xss = %+v", sinks)
	}
}

func TestAParseOfAFetchedBodyIsNotConfirmed(t *testing.T) {
	parses := wordedFindings(t, "rel", "reliability", "json-parse-unguarded", map[string]string{
		"main.ts": "export async function load(url: string) { const response = await fetch(url); return JSON.parse(await response.text()); }",
	})
	if len(parses) != 1 || parses[0].ContextualReason != "" || parses[0].Confidence != "" {
		t.Errorf("parse of a fetched body = %+v", parses)
	}
	handled := wordedFindings(t, "rel", "reliability", "json-parse-unguarded", map[string]string{
		"main.ts": "export function h(req: any, res: any) { res.json(JSON.parse(req.query.filter)); }",
	})
	if len(handled) != 1 || handled[0].ContextualReason == "" || handled[0].Confidence != "" {
		t.Errorf("parse a framework answers with 500 = %+v", handled)
	}
}

func TestErrorCausePreviewsNeedASupportedTargetAndLiteralOptions(t *testing.T) {
	const source = `interface ErrorOptions { flag?: boolean; }
declare function load(): void;
declare const options: ErrorOptions;
function plain() { try { load(); } catch (err) { throw new Error('load failed'); } }
function configured() { try { load(); } catch (error) { throw new Error('load failed', { flag: true }); } }
function external() { try { load(); } catch (err) { throw new Error('load failed', options); } }
function spread() { try { load(); } catch (err) { throw new Error('load failed', { ...options }); } }
function shadow(Error: typeof globalThis.Error) { try { load(); } catch (err) { throw new Error('load failed'); } }
function original() { try { load(); } catch (err) { throw new Error('load failed', { cause: err }); } }
function destructured() { try { load(); } catch ({ message }) { throw new Error('load failed'); } }
class DomainError extends Error {}
function domain() { try { load(); } catch (err) { throw new DomainError('load failed'); } }`
	scan := func(tsconfig string) []wordedFinding {
		return wordedFindings(t, "rel", "reliability", "error-rethrown-without-cause", map[string]string{
			"main.ts": source, "tsconfig.json": tsconfig,
		})
	}
	for _, supported := range []string{`{"compilerOptions":{"target":"ES2022","types":[]}}`, `{"compilerOptions":{"types":[]}}`} {
		findings := scan(supported)
		lines := []int{}
		for _, finding := range findings {
			lines = append(lines, finding.Line)
		}
		if !slices.Equal(lines, []int{4, 5, 6, 7}) {
			t.Fatalf("%s: lines = %v", supported, lines)
		}
		for index, after := range []string{"new Error('load failed', { cause: err })", "new Error('load failed', { cause: error, flag: true })"} {
			fix := findings[index].Fix
			if fix == nil || !fix.RequiresReview || len(fix.Changes) == 0 || !strings.Contains(fix.Changes[0].After, after) {
				t.Errorf("%s: fix of line %d = %+v", supported, findings[index].Line, fix)
			}
		}
		if findings[2].Fix != nil || findings[3].Fix != nil {
			t.Errorf("%s: options that are not literal are edited", supported)
		}
	}
	for _, unsupported := range []string{
		`{"compilerOptions":{"target":"ES2020","types":[]}}`, `{"compilerOptions":{"target":"ES2022","lib":["ES2020"],"types":[]}}`,
	} {
		for _, finding := range scan(unsupported) {
			if finding.Fix != nil {
				t.Errorf("%s: line %d has a fix", unsupported, finding.Line)
			}
		}
	}
}
