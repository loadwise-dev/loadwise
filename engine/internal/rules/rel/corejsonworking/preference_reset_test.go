package corejsonworking

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestPreferencesMissingAndMalformed(t *testing.T) {
	const fileName = "preferences.js"
	const source = `import { existsSync, readFileSync, writeFileSync } from "node:fs";
const CONFIG_PATH = "./preferences.json";
const DEFAULTS = { theme: "auto" };
function present() { return existsSync(CONFIG_PATH); }
export function loadConfig() {
  if (!present()) return structuredClone(DEFAULTS);
  try {
    const parsed = JSON.parse(readFileSync(CONFIG_PATH, "utf8"));
    return { ...DEFAULTS, ...parsed };
  } catch { return structuredClone(DEFAULTS); }
}
export function saveConfig(config) {
  writeFileSync(CONFIG_PATH, JSON.stringify(config));
}`
	for _, example := range []struct {
		name, from, to string
		count          int
		confirmed      bool
	}{
		{"both clone", "", "", 1, true},
		{"both share", "structuredClone(DEFAULTS)", "DEFAULTS", 1, true},
		{"only missing clones", "catch { return structuredClone(DEFAULTS)", "catch { return DEFAULTS", 1, false},
		{"only malformed clones", "!present()) return structuredClone(DEFAULTS)", "!present()) return DEFAULTS", 1, false},
		{"direct existence check", "!present()", "!existsSync(CONFIG_PATH)", 1, true},
		{"different defaults", "catch { return structuredClone(DEFAULTS)", "catch { return { broken: true }", 1, false},
		{"other file", "existsSync(CONFIG_PATH)", "existsSync('other.json')", 1, false},
		{"shadowed clone", "function loadConfig()", "function loadConfig(structuredClone)", 1, false},
		{"absence only", "catch {", "catch (error) { if (error.code !== 'ENOENT') throw error;", 0, false},
		{"write once", "JSON.stringify(config)", "JSON.stringify(config), { flag: 'wx' }", 0, false},
		{"formatted save", "JSON.stringify(config)", "`${JSON.stringify(config, null, 2)}\\n`", 1, true},
		{"merge after rereading", "JSON.stringify(config)", "JSON.stringify({ ...JSON.parse(readFileSync(CONFIG_PATH, 'utf8')), ...config })", 1, false},
		{"reread only", "JSON.stringify(config)", "readFileSync(CONFIG_PATH)", 1, false},
		{"report failure", "catch {", "catch (error) { console.error(error);", 1, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			input := strings.ReplaceAll(source, example.from, example.to)
			if example.from != "" && input == source {
				t.Fatalf("fixture did not replace %q", example.from)
			}
			project := testprogram.New(t, map[string]string{fileName: input})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, fileName), "rel")
			findings := CheckParseFailureReset(context, fileName)
			if len(findings) != example.count {
				t.Fatalf("got %d findings, want %d", len(findings), example.count)
			}
			for _, finding := range findings {
				if (finding.String("confidence") == "confirmed") != example.confirmed ||
					example.confirmed && (evidence.PreferenceReset == "" || finding.String("confidenceReason") != evidence.PreferenceReset) {
					t.Errorf("unexpected confirmation %q: %q", finding.String("confidence"), finding.String("confidenceReason"))
				}
			}
		})
	}
}
