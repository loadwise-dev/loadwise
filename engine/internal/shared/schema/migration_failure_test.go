package schema

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

const failedMigration = "/work/migrations/001.sql"

type failedMigrationFS struct {
	vfs.FS
	cache   MigrationCache
	failure error
	skips   []string
}

func (files *failedMigrationFS) LoadwiseMigrationCache() *MigrationCache { return &files.cache }

func (files *failedMigrationFS) ReadFileBytes(path string) ([]byte, bool) {
	if path == failedMigration {
		if files.failure != nil {
			panic(files.failure)
		}
		return nil, false
	}
	text, ok := files.ReadFile(path)
	return []byte(text), ok
}

func (files *failedMigrationFS) ReportSchemaSkip(path, reason string) {
	if strings.Contains(reason, "Index coverage is incomplete") {
		files.skips = append(files.skips, path)
	}
}

func migrationFailureContext(failure error) (*rule.Context, *failedMigrationFS) {
	files := &failedMigrationFS{failure: failure, FS: vfstest.FromMap(map[string]string{
		failedMigration:            "",
		"/work/migrations/002.sql": "CREATE INDEX by_name ON people(name);",
	}, true)}
	return &rule.Context{Scan: &rule.Scan{FS: files}}, files
}

func TestUnreadableMigrationPreservesCoverage(t *testing.T) {
	context, files := migrationFailureContext(nil)
	declarations := MigrationDeclarations(context, "/work")
	if len(declarations.Indexes) != 1 || declarations.Indexes[0].Name != "by_name" {
		t.Fatalf("later migration was lost: %+v", declarations.Indexes)
	}
	if !slices.Equal(files.skips, []string{failedMigration}) {
		t.Errorf("unexpected migration skips: %v", files.skips)
	}
}

func TestMigrationCachePreservesUnexpectedFailure(t *testing.T) {
	failure := errors.New("internal failure")
	context, _ := migrationFailureContext(failure)
	for range 2 {
		func() {
			defer func() {
				if got := recover(); got != failure {
					t.Errorf("got %v, want original failure", got)
				}
			}()
			MigrationDeclarations(context, "/work")
		}()
	}
}
