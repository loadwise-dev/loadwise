package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestSerialBookshelfRead(t *testing.T) {
	const lookup = "this.#people.findOne({ id: row.get('person_id') })"
	const reader = `
	class Reader {
		#orders; #people;
		/**
		 * @param {object} deps.orders Bookshelf model
		 * @param {object} deps.people Bookshelf model
		 */
		constructor(deps) {
			this.#orders = deps.orders;
			this.#people = deps.people;
		}
		async read(options) {
			const rows = await this.#orders.findAll(options);
			for (const row of rows.models) {
				const person = await ` + lookup + `;
				use(person);
			}
		}
	}`
	var source strings.Builder
	source.WriteString(reader)
	for _, control := range []struct{ name, before, after string }{
		{"NoBinding", "deps.people Bookshelf", "deps.other Bookshelf"},
		{"Patched", "async read", "replace(model) { this.#people = model; } async read"},
		{"Optional", ".findOne(", ".findOne?.("},
		{"OptionalKey", "row.get", "row?.get"},
		{"OptionalSource", ".findAll(", ".findAll?.("},
		{"Single", "findAll(options)", "findAll({limit: 1})"},
		{"GuardedLimit", "const rows", "if (options.limit !== 1) return; const rows"},
		{"GuardedPage", "for (const row", "if (options['pageSize'] > 1) return; for (const row"},
		{"Cached", "person_id') })", "person_id') }, {cache: true})"},
		{"CacheGuard", "const person", "if (cache.has(row)) continue; const person"},
		{"Aliased", "for (const row", "const copy = rows; for (const row"},
		{"RowAlias", "const person = await " + lookup, "const alias = row; const person = await this.#people.findOne({id: alias.get('person_id')})"},
		{"OtherRow", "row.get", "other.get"},
		{"OtherField", "person_id", "status"},
		{"OtherKey", "{ id:", "{ status:"},
		{"Deferred", "const person = await", "const person ="},
	} {
		changed := strings.Replace(reader, control.before, control.after, 1)
		if changed == reader {
			t.Fatalf("control %s did not change the lookup", control.name)
		}
		changed = strings.Replace(changed, "person_id", control.name+"_id", 1)
		source.WriteString(strings.Replace(changed, "class Reader", "class "+control.name, 1))
	}
	unrelated := strings.Replace(reader, "class Reader", "class GuardedReader", 1)
	unrelated = strings.Replace(unrelated, "const rows", "if (!options.transacting || config.limit !== 1) return; const rows", 1)
	project := testprogram.New(t, map[string]string{
		"package.json": `{"dependencies":{"bookshelf":"^1.2.0"}}`,
		"reader.js":    source.String(),
		"unrelated.js": unrelated,
	})
	assertSerialRowRead(t, project, "reader.js", lookup)
	assertSerialRowRead(t, project, "unrelated.js", lookup)
}
