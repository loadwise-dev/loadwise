package migrationscli

import (
	"strings"
	"testing"
)

func TestExplicitPathsPreserveUnsupportedProvider(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"dependencies":{"mssql":"11"}}`)
	writeFile(t, root, "prisma/migrations/migration_lock.toml", "provider = \"mongodb\"")
	writeFile(t, root, "prisma/migrations/001/migration.sql", "CREATE INDEX idx ON dbo.orders(id);")
	result := Run(Options{Cwd: root, Args: []string{".", "--json"}})
	if result.Code != 0 || !strings.Contains(result.Stdout, `"scannedFiles": 0`) || !strings.Contains(result.Stderr, "Skipped prisma mongodb") {
		t.Errorf("unsupported provider should override package hints: %+v", result)
	}
	override := Run(Options{Cwd: root, Args: []string{".", "--dialect", "sqlserver", "--json"}})
	if override.Code != 1 || !strings.Contains(override.Stdout, "migration-sqlserver-offline-index") || strings.Contains(override.Stderr, "Skipped ") {
		t.Errorf("explicit dialect should override provider: %+v", override)
	}
}
