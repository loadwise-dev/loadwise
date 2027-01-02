package checkrun

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestWellKnownRouteRequestProof(t *testing.T) {
	const explicit = `"include":["src/**/*.ts","src/app/.well-known/**/*.ts"]`
	for _, sample := range []struct {
		name, config, export, rank string
		scanned                    int
	}{
		{"implicit wildcard", `"include":["src/**/*.ts"]`, "GET", "unknown", 2},
		{"explicit route", explicit, "GET", "request", 2},
		{"excluded route", explicit + `,"exclude":["src/app/.well-known"]`, "GET", "unknown", 1},
		{"non-handler export", explicit, "helper", "unknown", 2},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"package.json": `{"private":true}`,
				"tsconfig.json": `{"compilerOptions":{"module":"esnext","moduleResolution":"bundler",
					"paths":{"@/*":["./src/*"]}},` + sample.config + `}`,
				"src/app/.well-known/download/[version]/[name]/route.ts": `import { archive } from "@/lib/archive";
					export async function ` + sample.export + `(_request: Request) { return new Response(await archive()); }`,
				"src/lib/archive.ts": `import { gunzipSync } from "node:zlib";
					export function archive() { return download(); }
					async function download() {
						const response = await fetch("https://example.org/archive.gz");
						return gunzipSync(Buffer.from(await response.arrayBuffer()));
					}`,
			})
			result := runMode(t, project, []string{"--only", "perf", "--json", "--all-findings"})
			var report struct {
				Performance struct {
					ScannedFiles int
					Findings     []struct {
						RuleID, Confidence, ConfidenceReason string
						HotPath                              struct{ Rank string }
					}
				}
			}
			if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
				t.Fatalf("%v: %s", err, result.Stderr)
			}
			if report.Performance.ScannedFiles != sample.scanned {
				t.Errorf("scanned %d files, want %d: %s", report.Performance.ScannedFiles, sample.scanned, result.Stderr)
			}
			for _, finding := range report.Performance.Findings {
				if finding.RuleID != "node-sync-compression-in-async" {
					continue
				}
				confirmed := finding.Confidence == "confirmed" && finding.ConfidenceReason == evidence.WholeResponseDecompression
				if finding.HotPath.Rank != sample.rank || confirmed != (sample.rank == "request") {
					t.Errorf("want %s path, got %+v", sample.rank, finding)
				}
				return
			}
			t.Fatal("missing synchronous decompression finding")
		})
	}
}
