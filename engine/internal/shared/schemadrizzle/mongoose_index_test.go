package schemadrizzle

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// mongooseStub is the declaration package of the recorded mongoose reader programs.
func mongooseStub(t *testing.T) map[string]string {
	content, err := os.ReadFile("testdata/reader_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Programs []map[string]string `json:"programs"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for _, program := range cases.Programs {
		stub := map[string]string{}
		for name, text := range program {
			if _, below, found := strings.Cut(name, "node_modules/mongoose/"); found {
				stub["node_modules/mongoose/"+below] = text
			}
		}
		if len(stub) > 0 {
			return stub
		}
	}
	t.Fatal("no recorded program declares mongoose")
	return nil
}

func TestMongooseIndexDirectionsAndTtlFieldsAreIndexes(t *testing.T) {
	files := mongooseStub(t)
	files["models.ts"] = `import mongoose, { Schema } from 'mongoose';
const eventSchema = new Schema({
  createdAt: { type: Date, index: -1 },
  seenAt: { type: Date, index: 1 },
  expiresAt: { type: Date, expires: 3600 },
  note: { type: String },
});
export const Event = mongoose.model('Event', eventSchema);
`
	files["main.ts"] = "import { Event } from './models';\nexport const reference = Event;"
	project := testprogram.New(t, files)
	reference := testprogram.Find(project.File(t, "main.ts"), ast.IsVariableDeclaration)
	table := MongooseTableOf(reference.Initializer(), project.Checker)
	if table == nil {
		t.Fatal("no table")
	}
	for column, want := range map[string]schema.IndexCoverage{"createdAt": "leading", "seenAt": "leading", "expiresAt": "leading", "note": "none"} {
		if got := schema.Coverage(table, column); got != want {
			t.Errorf("%s: %s, want %s", column, got, want)
		}
	}
}
