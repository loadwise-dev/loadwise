package ormprisma

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

type schemaReadTestFS struct {
	testprogram.UnreadableFS
	skipped []string
}

func (files *schemaReadTestFS) ReportSchemaSkip(file, reason string) {
	if reason != "" {
		files.skipped = append(files.skipped, file)
	}
}

func TestPartialSchemaReads(t *testing.T) {
	const model = `datasource db {
  provider = "postgresql"
}
model Order {
  id Int @id
  userId Int
  user User @relation(fields: [userId], references: [id])
  @@index([id])
}`
	for _, denied := range []string{"prisma/schema.prisma", "migrations/001.sql", ""} {
		t.Run(denied, func(t *testing.T) {
			project := map[string]string{}
			var want []string
			if denied != "" {
				project["prisma/schema.prisma"] = model
				project["migrations/001.sql"] = "CREATE TABLE example (id int);"
				want = []string{"/project/" + denied}
			}
			files := &schemaReadTestFS{UnreadableFS: testprogram.UnreadableFS{FS: schemaProject(project), Paths: want}}
			context := &rule.Context{Scan: &rule.Scan{FS: files, CurrentDirectory: "/project"}}
			redundant := checkRedundantSchemaIndexes(context, "/project", schemaIndexOptions{})
			missing := checkSchemaFile(context, "/project")
			if !slices.Equal(files.skipped, want) {
				t.Errorf("skipped %v, want %v", files.skipped, want)
			}
			if denied == "migrations/001.sql" && (len(redundant) != 1 || len(missing) != 1) {
				t.Errorf("lost readable schema findings: %d redundant, %d missing", len(redundant), len(missing))
			}
		})
	}
}
