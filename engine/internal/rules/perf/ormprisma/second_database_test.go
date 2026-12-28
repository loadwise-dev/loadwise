package ormprisma

import "testing"

func TestEngineFolderThatCreatesTheSameTables(t *testing.T) {
	const ensured = "CREATE TABLE IF NOT EXISTS items (id INT PRIMARY KEY, code TEXT UNIQUE);"
	const baseline = "CREATE TABLE items (id INT PRIMARY KEY, code TEXT UNIQUE);"
	checkMigrationCounts(t, map[string]string{"migrations/sql/0.sql": ensured, "migrations/pg/baseline.sql": baseline}, 0, 0)
	const addition = "CREATE UNIQUE INDEX again ON items (code);"
	checkMigrationCounts(t, map[string]string{"migrations/sql/0.sql": ensured, "migrations/pg/1.sql": addition}, 1, 0)
	// Root scripts beside `pg/` are one history, so the index repeated there is still found.
	checkMigrationCounts(t, map[string]string{"migrations/0.sql": ensured, "migrations/pg/1.sql": baseline + addition}, 2, 0)
}
