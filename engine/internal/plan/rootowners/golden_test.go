package rootowners

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// capturedEntry is a ScanEntry as the capture hook recorded it.
type capturedEntry struct {
	Config        string   `json:"config"`
	Scope         string   `json:"scope"`
	Companion     bool     `json:"companion"`
	Explicit      bool     `json:"explicit"`
	ExcludedRoots []string `json:"excludedRoots"`
}

// capturedRecord is one entryRootOwners call of the Node reference build: its entries, whether it returned
// analyzesEveryRoot, every verdict of the returned function, and the signatures, type reference resolutions
// ([configFilePath, name, containingFile, resolved]) and module resolutions ([configFilePath, specifier, file,
// resolved]) it computed along the way.
type capturedRecord struct {
	Cwd        string              `json:"cwd"`
	Entries    []capturedEntry     `json:"entries"`
	Every      bool                `json:"every"`
	SetupMs    float64             `json:"setupMs"`
	CallMs     float64             `json:"callMs"`
	Calls      map[string][][2]any `json:"calls"`
	Signatures map[string]string   `json:"signatures"`
	Modules    [][4]*string        `json:"modules"`
	TypeRefs   [][4]*string        `json:"typeRefs"`
}

func (record capturedRecord) scanEntries() []workspace.ScanEntry {
	entries := make([]workspace.ScanEntry, len(record.Entries))
	for index, entry := range record.Entries {
		entries[index] = workspace.ScanEntry{Config: entry.Config, Scope: entry.Scope, Companion: entry.Companion, Explicit: entry.Explicit}
		if entry.ExcludedRoots != nil {
			entries[index].ExcludedRoots = map[string]bool{}
			for _, key := range entry.ExcludedRoots {
				entries[index].ExcludedRoots[key] = true
			}
		}
	}
	return entries
}

type capture struct {
	Records []capturedRecord `json:"records"`
}

func readCapture(t testing.TB, file string) capture {
	t.Helper()
	handle, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	reader, err := gzip.NewReader(handle)
	if err != nil {
		t.Fatal(err)
	}
	var captured capture
	if err := json.NewDecoder(reader).Decode(&captured); err != nil {
		t.Fatal(err)
	}
	return captured
}

// TestCorpusGolden replays the captures of capture-rootowners.mjs (LOADWISE_PLAN_ROOTOWNERS_GOLDEN holds
// <repo>/rootowners/<pid>.json.gz) against the corpus checkouts they were taken from.
func TestCorpusGolden(t *testing.T) {
	golden, corpus := os.Getenv("LOADWISE_PLAN_ROOTOWNERS_GOLDEN"), os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if golden == "" || corpus == "" {
		t.Skip("LOADWISE_PLAN_ROOTOWNERS_GOLDEN and LOADWISE_PLAN_CORPUS_DIR are not set")
	}
	repos, err := os.ReadDir(golden)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range repos {
		files, _ := filepath.Glob(filepath.Join(golden, repo.Name(), "rootowners", "*.json.gz"))
		if len(files) == 0 {
			continue
		}
		t.Run(repo.Name(), func(t *testing.T) {
			if _, err := os.Stat(filepath.Join(corpus, repo.Name())); err != nil {
				t.Skip("repo not in the corpus")
			}
			for _, file := range files {
				for _, record := range readCapture(t, file).Records {
					checkRecord(t, record)
				}
			}
		})
	}
}

func checkRecord(t *testing.T, record capturedRecord) {
	host := tsconfig.OSHost(record.Cwd)
	entries := record.scanEntries()
	parsedConfigs := map[string]*tsconfig.Parsed{}
	parseErrors := map[string]error{}
	parseStarted := time.Now()
	for _, entry := range entries {
		parsedConfigs[entry.Config], parseErrors[entry.Config] = tsconfig.Parse(entry.Config, host)
	}
	parseTime := time.Since(parseStarted)
	parse := func(config string) (*tsconfig.Parsed, error) { return parsedConfigs[config], parseErrors[config] }

	started := time.Now()
	plan := newOwners(entries, parse, host.ReadFile)
	analyzes := analyzesEveryRoot
	if plan != nil {
		analyzes = plan.analyzes
	}
	if every := plan == nil; every != record.Every {
		t.Errorf("analyzesEveryRoot = %v, Node %v", every, record.Every)
	}
	total, mismatches := 0, 0
	for config, calls := range record.Calls {
		for _, call := range calls {
			file, _ := call[0].(string)
			want := call[1] == float64(1)
			total++
			if got := analyzes(config, file); got != want {
				mismatches++
				if mismatches <= 10 {
					t.Errorf("analyzesRoot(%s, %s) = %v, Node %v", config, file, got, want)
				}
			}
		}
	}
	elapsed := time.Since(started)
	t.Logf("calls identical %d/%d; Go parse %v, owners+calls %v; Node setup+parse %.0fms, calls %.0fms",
		total-mismatches, total, parseTime, elapsed, record.SetupMs, record.CallMs)
	if plan == nil {
		return
	}
	comparer := plan.comparer
	for configFilePath, want := range record.Signatures {
		if got := comparer.signatureOf(canonical(configFilePath)); got != want {
			t.Errorf("signature of %s:\n got %s\nwant %s", configFilePath, got, want)
		}
	}
	for _, typeRef := range record.TypeRefs {
		entry := comparer.byConfig[canonical(*typeRef[0])]
		resolved, _ := comparer.resolution.typeResolver(entry.options).ResolveTypeReferenceDirective(*typeRef[1], tsconfigContaining(*typeRef[2]), core.ResolutionModeNone, nil)
		if got, want := resolved.ResolvedFileName, orEmpty(typeRef[3]); got != want {
			t.Errorf("type reference %s from %s: got %q, Node %q", *typeRef[1], *typeRef[0], got, want)
		}
	}
	moduleMismatches := 0
	for _, resolution := range record.Modules {
		config := canonical(*resolution[0])
		got := comparer.resolverOf(config, comparer.byConfig[config].options).resolve(*resolution[1], *resolution[2])
		if want := orEmpty(resolution[3]); got != want {
			moduleMismatches++
			if moduleMismatches <= 10 {
				t.Errorf("module %s from %s under %s: got %q, Node %q", *resolution[1], *resolution[2], *resolution[0], got, want)
			}
		}
	}
	if len(record.Signatures)+len(record.TypeRefs)+len(record.Modules) > 0 {
		t.Logf("signatures %d, type references %d, module resolutions %d (%d differ)",
			len(record.Signatures), len(record.TypeRefs), len(record.Modules), moduleMismatches)
	}
}

// BenchmarkCorpusRepo times New and every recorded call for the multi-entry records of one captured repo
// (LOADWISE_PLAN_ROOTOWNERS_REPO, twenty by default) over configs parsed beforehand and a fresh reader per run.
func BenchmarkCorpusRepo(b *testing.B) {
	golden, corpus := os.Getenv("LOADWISE_PLAN_ROOTOWNERS_GOLDEN"), os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if golden == "" || corpus == "" {
		b.Skip("LOADWISE_PLAN_ROOTOWNERS_GOLDEN and LOADWISE_PLAN_CORPUS_DIR are not set")
	}
	repo := os.Getenv("LOADWISE_PLAN_ROOTOWNERS_REPO")
	if repo == "" {
		repo = "twenty"
	}
	files, _ := filepath.Glob(filepath.Join(golden, repo, "rootowners", "*.json.gz"))
	type prepared struct {
		record capturedRecord
		parse  func(config string) (*tsconfig.Parsed, error)
	}
	var records []prepared
	for _, file := range files {
		for _, record := range readCapture(b, file).Records {
			if record.Every {
				continue
			}
			host := tsconfig.OSHost(record.Cwd)
			parsed := map[string]*tsconfig.Parsed{}
			for _, entry := range record.Entries {
				parsed[entry.Config], _ = tsconfig.Parse(entry.Config, host)
			}
			records = append(records, prepared{record, func(config string) (*tsconfig.Parsed, error) { return parsed[config], nil }})
		}
	}
	b.ResetTimer()
	for b.Loop() {
		for _, prepared := range records {
			analyzes := New(prepared.record.scanEntries(), prepared.parse, tsconfig.OSHost(prepared.record.Cwd).ReadFile)
			for config, calls := range prepared.record.Calls {
				for _, call := range calls {
					file, _ := call[0].(string)
					analyzes(config, file)
				}
			}
		}
	}
}

func orEmpty(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// tsconfigContaining spells a captured containing file the way TypeScript normalizes it.
func tsconfigContaining(file string) string { return filepath.ToSlash(file) }
