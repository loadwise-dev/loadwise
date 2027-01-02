package ormcartesian2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestRelationCountOnCompoundKey(t *testing.T) {
	const schema = `datasource db {
  provider = "postgresql"
}
model User {
  id Int @id
  tenantId Int
  code String? @map("external_code")
  @@unique([tenantId, code])
}`
	const source = `import type { UserDelegate } from "@prisma/client";
declare const users: UserDelegate, options: object, code: string | undefined;
`
	confirmed := evidence.PagedRelationCount
	cases := []struct{ where, want string }{
		{`{tenantId: 7, code: "X"}`, ""},
		{`{...{tenantId: 7, code: "X"}}`, ""},
		{`{...options, tenantId: 7, code: "X"}`, ""},
		{`{tenantId: 7, code: "X", code: undefined}`, confirmed},
		{`{tenantId: 7, code: null, code: "X"}`, ""},
		{`{code: {equals: "X"}, tenantId: 7}`, ""},
		{`{tenantId: 7, code: null}`, confirmed},
		{`{tenantId: 7, code: {equals: null}}`, confirmed},
		{`{tenantId: 7, code}`, confirmed},
		{`{tenantId: 7, code: undefined}`, confirmed},
		{`{tenantId: 7, code: {in: ["X","Y"]}}`, confirmed},
		{`{tenantId: 7, OR: [{code: "X"}, {code: "Y"}]}`, confirmed},
		{`{tenantId: 7, code: {equals: "X", mode: "insensitive"}}`, confirmed},
		{`{tenantId: 7, code: "X", ...options}`, confirmed},
		{`{tenantId: 7, external_code: "X"}`, confirmed},
	}
	var queries strings.Builder
	queries.WriteString(source)
	for _, example := range cases {
		queries.WriteString("users.findMany({take: 20, where: " + example.where + ", include: {_count: true}});\n")
	}
	files := map[string]string{
		"package.json":                           "{}",
		"prisma/schema.prisma":                   schema,
		"node_modules/@prisma/client/index.d.ts": "export interface UserDelegate {findMany(options: object): Promise<object[]>}",
		"main.ts":                                queries.String(),
	}
	project := testprogram.New(t, files)
	got := prismaAggregateReasons(project, project.File(t, "main.ts"))
	if len(got) != len(cases) {
		t.Fatalf("got %d reports, want %d including contextual lookups", len(got), len(cases))
	}
	for index, example := range cases {
		if got[index] != example.want {
			t.Errorf("where %s: got %q, want %q", example.where, got[index], example.want)
		}
	}

	const key = "@@unique([tenantId, code])"
	files["main.ts"] = source + "users.findMany({take: -20, where: {tenantId: 7, code: 'X'}, include: {_count: true}});"
	for _, control := range []string{"", "@@index([tenantId, code])", `@@unique([tenantId, code], where: raw("active"))`} {
		if control == "" {
			delete(files, "prisma/schema.prisma")
		} else {
			files["prisma/schema.prisma"] = strings.Replace(schema, key, control, 1)
		}
		project := testprogram.New(t, files)
		if got := prismaAggregateReasons(project, project.File(t, "main.ts")); !slices.Equal(got, []string{confirmed}) {
			t.Errorf("schema control %q: got %q, want confirmation", control, got)
		}
	}
}
