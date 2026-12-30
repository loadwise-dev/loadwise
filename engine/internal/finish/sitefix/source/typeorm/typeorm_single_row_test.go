package typeorm

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestLoadThenSaveRequiresStableRow(t *testing.T) {
	const header = `
        import { Repository, PrimaryColumn, Column, In, MoreThan } from 'typeorm';
        class User {
            @PrimaryColumn() id!: number;
            @Column() name!: string;
        }
    `
	const repository = "users: Repository<User>"
	for _, example := range []struct {
		name, parameters, before, filter string
		allow                            bool
	}{
		{"simple key", repository + ", id: number", "", "{ id }", true},
		{"named key", repository + ", userId: string", "", "{ id: userId }", true},
		{"literal key", repository, "", "{ id: 5 }", true},
		{"nonunique", repository, "", "{ name: 'John' }", false},
		{"multiple keys", repository + ", ids: number[]", "", "{ id: In(ids) }", false},
		{"inequality", repository, "", "{ id: MoreThan(10) }", false},
		{"null", repository, "", "{ id: null }", false},
		{"omitted", repository, "", "{ id: undefined }", false},
		{"nullable", repository + ", id?: number", "", "{ id }", false},
		{"union", repository + ", id: number | null", "", "{ id }", false},
		{"alias to predicate", repository + ", ids: number[]", "const id = In(ids);", "{ id }", false},
		{"changing key", repository + ", id: number", "setTimeout(() => { id = 42; }, 0);", "{ id }", false},
		{"changing repository", repository + ", other: Repository<User>", "setTimeout(() => { users = other; }, 0);", "{ id: 5 }", false},
		{"unknown repository", "users: unknown", "", "{ id: 5 }", false},
		{"stable filter", repository + ", id: number, name: string", "", "{ id, name }", true},
		{"changing filter", repository + ", id: number, name: string", "setTimeout(() => { name = 'other'; }, 0);", "{ id, name }", false},
		{"repository initializer", "id: number", "const users = store.getRepository(User);", "{ id }", true},
		{"unrelated declaration", "users: unknown", "function other(users: Repository<User>) {}", "{ id: 5 }", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := header + "async function edit(" + example.parameters + ") {\n" + example.before +
				"\nconst user = await users.findOneBy(" + example.filter + ");\nif (!user) return;\nuser.name = 'updated';\nawait users.save(user);\n}"
			project := sourcetest.NewProject(t, Builders(), map[string]string{"users.ts": source})
			result := project.Build(t, "typeorm-load-then-save", "users.ts", "save(user)")
			if (result != nil) != example.allow {
				t.Fatalf("rewrite available = %v, want %v", result != nil, example.allow)
			}
			if result != nil && (!result.RequiresReview || !strings.Contains(result.Edits[0].NewText, "users.update("+example.filter)) {
				t.Errorf("expected a review-only update preserving the row key")
			}
		})
	}
}

func TestLoadThenSaveDistinguishesLoadedTypeFromKeyType(t *testing.T) {
	for _, example := range []struct {
		filter string
		allow  bool
	}{
		{"{ id }", false},
		{"{ id: 42 }", true},
	} {
		source := `import { Repository } from 'typeorm';
@Entity()
export class User {}
const users = dataSource.getRepository(User);
export async function rename(id, name) {
  /** @type {User | null} */
  const user = await users.findOneBy(` + example.filter + `);
  if (!user) throw new Error('missing');
  user.name = name;
  await users.save(user);
}`
		project := sourcetest.NewProject(t, Builders(), map[string]string{"users.js": source})
		result := project.Build(t, "typeorm-load-then-save", "users.js", "save(user)")
		if (result != nil) != example.allow {
			t.Errorf("%s: rewrite available = %v, want %v", example.filter, result != nil, example.allow)
		}
	}
}

func TestLoadThenSaveRespectsEntityPrimaryKeys(t *testing.T) {
	for _, example := range []struct {
		name, base, columns, guard string
		allow                      bool
	}{
		{"single", "", "@PrimaryColumn() id!: number;", "return", true},
		{"generated", "", "@PrimaryGeneratedColumn() id!: number;", "throw Error()", true},
		{"different", "", "@PrimaryColumn() uid!: number; @Column() id!: number;", "return", false},
		{"composite", "", "@PrimaryColumn() id!: number; @PrimaryColumn() tenant!: number;", "throw Error()", false},
		{"aliased key", "", "@PrimaryColumn() id!: number; @Key() tenant!: number;", "return", false},
		{"column key", "", "@PrimaryColumn() id!: number; @Column({ primary: true }) tenant!: number;", "return", false},
		{"column key in base", "@Field('int', { 'primary': true }) tenant!: number;", "@PrimaryColumn() id!: number;", "return", false},
		{"unknown options", "", "@PrimaryColumn() id!: number; @Column({ ...options }) tenant!: number;", "return", false},
		{"not primary", "", "@PrimaryColumn() id!: number; @Column('int', { primary: false }) tenant!: number;", "return", true},
		{"inherited", "@PrimaryColumn() tenant!: number;", "@PrimaryColumn() id!: number;", "return", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := "import { Repository, PrimaryColumn, PrimaryColumn as Key, PrimaryGeneratedColumn, Column, Column as Field } from 'typeorm';\n" +
				"class Base { " + example.base + " }\nclass User extends Base { " + example.columns + " @Column() name!: string; }\n" +
				"class Service { constructor(private readonly users: Repository<User>) {}\nasync rename(id: number) {\n" +
				"const user = await this.users.findOneBy({ id });\nif (!user) " + example.guard +
				";\nuser.name = 'new';\nawait this.users.save(user);\n} }"
			project := sourcetest.NewProject(t, Builders(), map[string]string{"users.ts": source})
			result := project.Build(t, "typeorm-load-then-save", "users.ts", "save(user)")
			if (result != nil) != example.allow {
				t.Fatalf("rewrite available = %v, want %v", result != nil, example.allow)
			}
		})
	}
}
