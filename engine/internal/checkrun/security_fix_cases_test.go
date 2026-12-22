package checkrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type builtFix struct {
	Note           string
	RequiresReview bool
	Changes        []struct{ After string }
}

// builtFixes builds every fix of a run of perf and sec (sec alone asks for no review fix) and returns those of one rule, nil for a finding without one.
func builtFixes(t *testing.T, source map[string]string, ruleID string) []*builtFix {
	t.Helper()
	source["package.json"] = `{"name":"p"}`
	source["jsconfig.json"] = `{}`
	// A rule that is hidden by default builds no fix, so the project opts in.
	source["loadwise.config.json"] = `{"rules":{"` + ruleID + `":"error"}}`
	result := runMode(t, writeProject(t, source), []string{"--runs", "--json", "--only", "perf,sec", "--fix-selection", "all"})
	var report runsReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil || len(report.Runs) == 0 {
		t.Fatalf("runs %q, stderr %q: %v", result.Stdout, result.Stderr, err)
	}
	var child struct {
		Findings []struct {
			RuleID string
			Fix    *builtFix
		}
	}
	for _, executed := range report.Runs {
		if strings.Contains(executed.Stdout, ruleID) {
			if err := json.Unmarshal([]byte(executed.Stdout), &child); err != nil {
				t.Fatal(err)
			}
		}
	}
	fixes := []*builtFix{}
	for _, finding := range child.Findings {
		if finding.RuleID == ruleID {
			fixes = append(fixes, finding.Fix)
		}
	}
	return fixes
}

func TestTheTLSVerificationFixIsForReviewAndNamesTheCertificate(t *testing.T) {
	fixes := builtFixes(t, map[string]string{"src/database.config.ts": `export const database = {
  host: process.env.DB_HOST,
  // verification is skipped for the self-signed certificate
  ssl: { rejectUnauthorized: false },
};
`}, "tls-verification-disabled")
	if len(fixes) != 1 || fixes[0] == nil || !fixes[0].RequiresReview || !strings.Contains(fixes[0].Note, "CA certificate (`ca`)") {
		t.Fatalf("fixes %+v", fixes)
	}
}

// These calls look like ones with a rewrite, but editing them would change what the program does.
func TestCallsWithoutASafeRewriteGetNoFix(t *testing.T) {
	for name, test := range map[string]struct {
		file, source, rule string
	}{
		"crypto-js message argument": {"src/seal.ts",
			"import CryptoJS from 'crypto-js';\nexport const sealed = CryptoJS.DES.encrypt('hello', 'key');\n", "insecure-cipher"},
		"call around an immediately invoked function": {"src/seal.ts", `import CryptoJS from 'crypto-js';
declare const key: string;
export const sealed = (function seal(message: string) {
  return CryptoJS.AES.encrypt(message, key, {
    mode: CryptoJS.mode.ECB,
  });
})('hello');
`, "insecure-cipher"},
		"nanoid/non-secure": {"src/codes.js", `import { customAlphabet } from 'nanoid/non-secure';
import { randomUUID } from 'node:crypto';
const makeCode = customAlphabet('0123456789', 6);
export const resetCode = Math.floor(makeCode() * 100);
export const requestId = randomUUID();
`, "insecure-random-for-secret"},
	} {
		t.Run(name, func(t *testing.T) {
			if fixes := builtFixes(t, map[string]string{test.file: test.source}, test.rule); !slices.Equal(fixes, []*builtFix{nil}) {
				t.Errorf("fixes %+v", fixes)
			}
		})
	}
}

// The property name is compared as decoded, so an escaped `params` is the query object.
func TestAnEscapedOptionNameStillSendsTheSecretInTheQuery(t *testing.T) {
	run := runLayout(t, map[string]string{
		"package.json":  `{"name":"p"}`,
		"jsconfig.json": `{}`,
		"src/a.ts": "declare const setting: string;\ndeclare function get(path: string, options: object): void;\n" +
			"get('/example', { '\\u0070arams': { apiKey: setting } });\nget('/example', { params: { apiKey: setting } });\n" +
			"get('/example', { details: { apiKey: setting } });\n",
	}, "sec")
	want := []string{"src/a.ts secret-in-url-query 3", "src/a.ts secret-in-url-query 4"}
	if got := run.found(); !slices.Equal(got, want) {
		t.Errorf("findings = %v, want %v", got, want)
	}
}

// Writing a literal, a nullish value or a parameter named undefined through two request keys is reported alike.
func TestAShadowedUndefinedWriteThroughRequestKeysIsReported(t *testing.T) {
	run := runLayout(t, map[string]string{
		"package.json":  `{"dependencies":{"express":"4"}}`,
		"jsconfig.json": `{}`,
		"src/a.ts": `import express from 'express';
const app = express();
declare const values: Record<string, unknown>;
app.post('/x', (req, res) => {
  const key = req.body.key;
  function collect(undefined: object) {
    values[req.body.a][key] = undefined;
    values[req.body.a][key] = null;
    values[req.body.a][key] = 1;
  }
  collect({});
});
`,
	}, "sec")
	want := []string{"src/a.ts prototype-pollution 7", "src/a.ts prototype-pollution 8", "src/a.ts prototype-pollution 9"}
	if got := run.found(); !slices.Equal(got, want) {
		t.Errorf("findings = %v, want %v", got, want)
	}
}

func TestRewritesKeepAroundOperatorsAndAccumulators(t *testing.T) {
	for name, test := range map[string]struct {
		source string
		want   []string
	}{
		"increment between awaits": {`declare function read(): Promise<number>;
export async function load(count: number) {
  const first = [await read(), ++count, await read()];
  return [await read(), count, await read()];
}
`, []string{"main.ts serial-awaits-in-literal 4"}},
		"typed reduce spread": {`type Row = { id: string };
export function byId(rows: Row[]) {
  return rows.reduce<Record<string, Row>>((index, row) => ({ ...index, [row.id]: row }), {});
}
`, []string{"main.ts reduce-copy-accumulator 3"}},
	} {
		t.Run(name, func(t *testing.T) {
			run := runLayout(t, map[string]string{"main.ts": test.source, "package.json": `{"name":"p"}`, "jsconfig.json": `{}`}, "perf")
			if got := run.found(); !slices.Equal(got, test.want) {
				t.Errorf("findings = %v, want %v", got, test.want)
			}
		})
	}
}

// A config whose base is not installed still parses its JSX, in every batch of it.
func TestBatchedConfigWithAnUninstalledBaseKeepsJSX(t *testing.T) {
	t.Setenv("LOADWISE_BATCH_SOURCE_BYTES", "1")
	run := runLayout(t, map[string]string{
		"tsconfig.json": `{"extends":"@missing/base","files":["one.tsx","two.tsx"]}`,
		"one.tsx":       "export const view = <img src=\"a.png\" />;\n",
		"two.tsx":       "export const other = <img src=\"b.png\" />;\n",
	}, "a11y", "-p", "tsconfig.json")
	want := []string{"one.tsx a11y-img-missing-alt 1", "two.tsx a11y-img-missing-alt 1"}
	if got := run.found(); !slices.Equal(got, want) || !strings.Contains(run.stderr, "analysed in 2 batches") {
		t.Errorf("findings = %v, want %v, stderr %q", got, want, run.stderr)
	}
}

// The report names its engine with a value the published report schema accepts.
func TestTheReportSchemaAcceptsTheEngineName(t *testing.T) {
	packageDirectory, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	// runLayout changes the working directory, so the schema is located first.
	run := runLayout(t, map[string]string{"a.ts": "export const value = 1;\n"}, "perf", "a.ts")
	content, err := os.ReadFile(filepath.Join(packageDirectory, "schema", "loadwise.checker.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct{ Engine struct{ Enum []string } }
	}
	if err := json.Unmarshal(content, &schema); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(schema.Properties.Engine.Enum, run.report.Engine) {
		t.Errorf("engine %q is not in %v", run.report.Engine, schema.Properties.Engine.Enum)
	}
}

func TestACountForExistenceBecomesAFirstRowLookup(t *testing.T) {
	fixes := builtFixes(t, map[string]string{
		"prisma/schema.prisma": "model User { id Int @id }\n",
		"query.ts": "import { PrismaClient } from '@prisma/client';\nconst prisma = new PrismaClient();\n" +
			"export async function has() { const found = (await prisma.user.count()) > 0; return found; }\n",
	}, "prisma-count-for-existence")
	const want = "const found = (await prisma.user.findFirst({ select: { id: true } })) !== null"
	if len(fixes) != 1 || fixes[0] == nil || len(fixes[0].Changes) != 1 || !strings.Contains(fixes[0].Changes[0].After, want) {
		t.Fatalf("fixes %+v", fixes)
	}
}
