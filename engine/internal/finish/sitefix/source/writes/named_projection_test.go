package writes

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestNamedPrismaCountProjectionHasNoFix(t *testing.T) {
	const fields = "{ _count: { select: { posts: true } } }"
	for _, projection := range []string{"include: fields", "select: fields", "include", "include: " + fields} {
		text := "const fields = " + fields + "; const include = " + fields + ";\n" +
			"async function page() {\n  return prisma.user.findMany({ take: 5, " + projection + " });\n}\n"
		files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "prisma/schema.prisma": countSchema, "a.ts": text})
		fix := files.Build(t, "prisma-relation-count-in-list", "a.ts", "findMany", pagedUsers)
		if want := projection == "include: "+fields; (fix != nil) != want {
			t.Errorf("%s: got fix %t, want %t", projection, fix != nil, want)
		}
	}
}
