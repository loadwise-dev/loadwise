package ormprisma

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// The TypeScript reader parsed a schema of 120 models and 2,400 lines within a time budget.
func TestLongPrismaSchemaIsReadSoon(t *testing.T) {
	var text strings.Builder
	text.WriteString("datasource db {\n  provider = \"postgresql\"\n}\n")
	for index := range 120 {
		fmt.Fprintf(&text, "model Model%d {\n  id String @id @default(cuid())\n  ownerId String\n", index)
		fmt.Fprintf(&text, "  owner Model%d @relation(\"Link%d\", fields: [ownerId], references: [id])\n", (index+1)%120, index)
		for field := range 14 {
			fmt.Fprintf(&text, "  field%d String @map(\"field_%d\") // note\n", field, field)
		}
		text.WriteString("  @@index([ownerId, field1(sort: Desc)])\n  @@unique([field2, field3])\n}\n")
	}
	jsretest.FinishesSoon(t, func() {
		if models := parsePrismaSchema([]schemaSource{{file: "a.prisma", text: text.String()}}).Models.Keys(); len(models) != 120 {
			t.Errorf("%d models", len(models))
		}
	})
}
