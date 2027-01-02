package perfcore

import (
	"os"
	"strings"
	"testing"
)

func TestFactPatternPrefilters(t *testing.T) {
	for _, source := range []string{"", "to", "aJSON", "JSON Object Application", "é -async- -limit -slow-down", "provideZone", "ZonelessChangeDetection",
		"providezoneChangeDetection", "provideExperimentalZoneChangeDetection", "Z provide ZonelessChangeDetection"} {
		for _, entry := range projectFactPatterns {
			if entry.mayHave(source) {
				t.Errorf("unnecessary pattern check for %q", source)
			}
		}
	}
	for _, example := range []string{
		`import rateLimit from "express-rate-limit"`, `require("rate-limiter-flexible")`, `"express-slow-down"`,
		`"@fastify/rate-limit"`, `"hono-rate-limiter"`, `"@nestjs/throttler"`,
		`"express-async-errors"`, `"express-async-handler"`,
		`toJSON: {}`, `schema.set('toObject', {})`, `methods.toJSON`, `methods.toObject`,
		"bootstrapApplication", "provideZonelessChangeDetection", "provideExperimentalZonelessChangeDetection",
		"provideZoneChangeDetection",
	} {
		for _, prefix := range []string{"", "π JSON Object Application -async- -slow-down -limit ZonelessChangeDetection "} {
			source := prefix + example
			if !IsProjectFactFile("file.ts", func(string) (string, bool) { return source, true }) {
				t.Errorf("missed fact in %q", source)
			}
		}
	}
}

// Both variants read the same in-memory sources. Set LOADWISE_BENCH_FACT_INPUTS
// to a newline-delimited file list to time the classifier on a local workspace.
func BenchmarkProjectFactText(b *testing.B) {
	var sources []string
	if list := os.Getenv("LOADWISE_BENCH_FACT_INPUTS"); list != "" {
		paths, err := os.ReadFile(list)
		if err != nil {
			b.Fatal(err)
		}
		for line := range strings.Lines(strings.TrimPrefix(string(paths), "\uFEFF")) {
			path := strings.TrimRight(line, "\r\n")
			if path == "" {
				continue
			}
			content, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			sources = append(sources, string(content))
		}
	} else {
		sources = []string{
			strings.Repeat("const records = items.map(item => item.parent.value);\n", 128),
			strings.Repeat("export const output = JSON.stringify(Object.values(entry));\n", 128),
			strings.Repeat("const options = input.toString();\n", 128) + "bootstrapApplication(App);",
			strings.Repeat("const timezone = account.timeZone;\n", 128),
			strings.Repeat("const client = new Client();\n", 128) + "provideZoneChangeDetection();",
		}
	}
	var bytes int64
	for _, source := range sources {
		bytes += int64(len(source))
	}
	if bytes == 0 {
		b.Fatal("no sources")
	}
	b.SetBytes(bytes)
	b.ReportAllocs()
	var matches int
	for b.Loop() {
		matches = 0
		for _, source := range sources {
			if IsProjectFactFile("source.ts", func(string) (string, bool) { return source, true }) {
				matches++
			}
		}
	}
	b.ReportMetric(float64(matches), "facts/op")
}
