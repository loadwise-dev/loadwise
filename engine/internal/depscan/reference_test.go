package depscan

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// referenceCase is one project the TypeScript implementation read (test/security/deps.test.ts), the advisories it was
// given, and what it answered. `$ROOT` stands for the project folder.
type referenceCase struct {
	Name, Kind, Directory, Error string
	Files, Environment           map[string]string
	Printed, Asked               []string
	Result                       any
	Advisories                   map[string]json.RawMessage
	Details                      map[string]struct {
		Status int
		Text   string
	}
}

type referenceService struct {
	mutex sync.Mutex
	asked []string
	entry referenceCase
}

func (service *referenceService) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if identifier, found := strings.CutPrefix(request.URL.EscapedPath(), "/v1/vulns/"); found {
		decoded, _ := url.PathUnescape(identifier)
		detail, known := service.entry.Details[decoded]
		if !known {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.WriteHeader(detail.Status)
		_, _ = io.WriteString(writer, detail.Text)
		return
	}
	var batch struct {
		Queries []struct {
			Package struct{ Name, Ecosystem string }
			Version string
		}
	}
	_ = json.NewDecoder(request.Body).Decode(&batch)
	results := []json.RawMessage{}
	service.mutex.Lock()
	defer service.mutex.Unlock()
	for _, query := range batch.Queries {
		key := query.Package.Ecosystem + "|" + query.Package.Name + "|" + query.Version
		service.asked = append(service.asked, key)
		result := service.entry.Advisories[key]
		if result == nil {
			result = json.RawMessage("{}")
		}
		results = append(results, result)
	}
	_ = json.NewEncoder(writer).Encode(map[string]any{"results": results})
}

// portable replaces the project folder in every string, so that answers from different folders compare equal.
func portable(value any, root string) any {
	switch typed := value.(type) {
	case string:
		return strings.ReplaceAll(strings.ReplaceAll(typed, root, "$ROOT"), filepath.ToSlash(root), "$ROOT")
	case []any:
		for index := range typed {
			typed[index] = portable(typed[index], root)
		}
	case map[string]any:
		for key := range typed {
			typed[key] = portable(typed[key], root)
		}
	}
	return value
}

// slashed makes the separators after `$ROOT` the same on every system.
func slashed(value any) any {
	switch typed := value.(type) {
	case string:
		if strings.Contains(typed, "$ROOT") {
			return strings.ReplaceAll(typed, `\`, "/")
		}
	case []any:
		for index := range typed {
			typed[index] = slashed(typed[index])
		}
	case map[string]any:
		for key := range typed {
			typed[key] = slashed(typed[key])
		}
	}
	return value
}

func readPackages(t *testing.T, root string, environment map[string]string) (any, error) {
	t.Helper()
	location, found := findLockfile(root)
	if !found {
		t.Fatal("no lockfile")
	}
	pinned, err := readLockfilePackages(location, root, func(name string) string { return environment[name] }, &notes{})
	if err != nil {
		return nil, err
	}
	listed := []any{}
	for _, entry := range pinned.packages {
		declarations := []any{}
		for _, declared := range entry.declarations {
			declarations = append(declarations, map[string]any{"directory": declared.directory, "name": declared.name})
		}
		encoded := map[string]any{"name": entry.name, "version": entry.version, "line": entry.line,
			"direct": entry.direct, "dev": entry.dev, "declarations": declarations}
		if entry.patched {
			encoded["patched"] = true
		}
		listed = append(listed, encoded)
	}
	text, err := json.Marshal(listed)
	if err != nil {
		return nil, err
	}
	var decoded any
	return decoded, json.Unmarshal(text, &decoded)
}

func TestAnswersMatchTheReference(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("testdata", "reference_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []referenceCase
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	service := &referenceService{}
	server := httptest.NewServer(service)
	defer server.Close()
	for index, entry := range cases {
		t.Run(entry.Name+"/"+entry.Kind+"/"+string(rune('a'+index%26)), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			root, err := filepath.EvalSymlinks(project(t, entry.Files))
			if err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(root, filepath.FromSlash(entry.Directory))
			environment := map[string]string{"LOADWISE_OSV_URL": server.URL}
			for name, value := range entry.Environment {
				environment[name] = value
			}
			service.mutex.Lock()
			service.entry, service.asked = entry, nil
			service.mutex.Unlock()
			var answered any
			var printed string
			if entry.Kind == "read" {
				answered, err = readPackages(t, directory, environment)
			} else {
				report, notes, scanErr := Scan(context.Background(), optionsFor(t, environment), directory)
				printed, err = notes, scanErr
				if scanErr == nil {
					if err := json.Unmarshal([]byte(jsv.MustStringify(report, 0)), &answered); err != nil {
						t.Fatal(err)
					}
				}
			}
			failure := ""
			if err != nil {
				failure = err.Error()
			}
			if got, want := slashed(portable(failure, root)), slashed(entry.Error); got != want {
				t.Fatalf("error %q, want %q", got, want)
			}
			if failure == "" {
				got, want := slashed(portable(answered, root)), slashed(entry.Result)
				if !reflect.DeepEqual(got, want) {
					gotText, _ := json.Marshal(got)
					wantText, _ := json.Marshal(want)
					t.Errorf("answer\n got %s\nwant %s", gotText, wantText)
				}
			}
			text := slashed(portable(printed, root)).(string)
			for _, line := range entry.Printed {
				if wanted := slashed(line).(string); entry.Kind == "scan" && strings.HasPrefix(wanted, "Note:") && !strings.Contains(text, wanted) {
					t.Errorf("missing %q in %q", wanted, text)
				}
			}
			service.mutex.Lock()
			defer service.mutex.Unlock()
			slices.Sort(service.asked)
			if failure == "" && entry.Asked != nil && !slices.Equal(slices.Compact(service.asked), entry.Asked) {
				t.Errorf("asked %v, want %v", service.asked, entry.Asked)
			}
		})
	}
}
