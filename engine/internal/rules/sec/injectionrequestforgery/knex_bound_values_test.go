package injectionrequestforgery

import (
	"slices"
	"testing"
)

func TestKnexInlinedValues(t *testing.T) {
	const declarations = `import knex from 'knex';
const store = knex({ client: 'pg' });
const TABLE = 'items';
declare function stored(): string;`
	filled := []string{}
	traced := []string{""}
	unproven := []string{inlinedBindingsReason}
	for body, want := range map[string][]string{
		// Knex escapes each of these values itself.
		"await store.raw(store('items').where('id', name).toQuery());":                                                   filled,
		"await store.raw(store('items').where('id', name).toString());":                                                  filled,
		"await store.raw(store('items').where('id', stored()).toQuery());":                                               filled,
		"await store.raw(store(TABLE).where({ id: name }).andWhere('n', '>', name).toQuery());":                          filled,
		"await store.raw(store('items').whereIn('id', [name, 'b']).limit(req.query.limit as any).toQuery());":            filled,
		"await store.raw(store('items').insert({ id: name }).toQuery());":                                                filled,
		"await store.raw(store('items').insert([{ id: name }, { id: 'b' }]).toQuery());":                                 filled,
		"await store.raw(store('items').whereRaw('lower(id) = ?', [name]).toQuery());":                                   filled,
		"await store.raw(`select count(*) from (${store('items').where('id', name).toQuery()}) as t`);":                  filled,
		"const sql = store('items').where('id', name).toQuery(); await store.raw(sql);":                                  filled,
		"const sql = store('items').where('id', name).toQuery(); await store.raw(`select count(*) from (${sql}) as t`);": filled,
		"let query = store('items'); if (name) { query = query.where('id', name); } await store.raw(query.toQuery());":   filled,
		"const query = store('items'); query.where('id', name); await store.raw(query.toQuery());":                       filled,
		"await store.raw(store('items').whereIn('id', store('other').select('id').where('n', name)).toQuery());":         filled,
		"await store.raw(store('items').where('id', store.raw('lower(?)', [name])).toQuery());":                          filled,
		"await store.raw(store('items').where((inner) => inner.where('id', name).orWhere('n', name)).toQuery());":        filled,
		"await db.query(store('items').where('id', name).toQuery());":                                                    filled,
		// Another query on the same connection reports its own text.
		"await store.raw(`select ${name}`); await store.raw(store('items').where('id', name).toQuery());": traced,

		// The request text is SQL here, or names a column, so nothing binds it.
		"await store.raw(store('items').whereRaw(`id = '${name}'`).toQuery());":                                      {"", ""},
		"await store.raw(store('items').where('id', store.raw(`lower('${name}')`)).toQuery());":                      {"", ""},
		"await store.raw(store('items').where(name, 'x').toQuery());":                                                traced,
		"await store.raw(store('items').where({ [name]: 'x' }).toQuery());":                                          traced,
		"await store.raw(store('items').where(req.query as any).toQuery());":                                         traced,
		"await store.raw(store(name).where('id', 1).toQuery());":                                                     traced,
		"await store.raw(store('items').orderBy(name).toQuery());":                                                   traced,
		"await store.raw(store('items').where('id', 1).select(['id', name]).toQuery());":                             traced,
		"await store.raw(store('items').whereRaw('?? = 1', [name]).toQuery());":                                      traced,
		"await store.raw(store('items').where((inner) => inner.orderBy(name)).toQuery());":                           traced,
		"await store.raw(`select * from (${store('items').where('id', name).toQuery()}) as t where n = '${name}'`);": traced,
		"const query = store('items').where('id', name); query.orderBy(name); await store.raw(query.toQuery());":     traced,
		"await store.raw(`select '${store('items').where('id', name).toQuery()}'`);":                                 traced,
		"let sql = store('items').where('id', name).toQuery(); sql = name; await store.raw(sql);":                    traced,
		"await db.query(store('items').orderBy(name).toQuery());":                                                    traced,
		// Knex quotes a name it is given, so only a name the request chooses is reported.
		"await store.raw(store('items').where('id', name).orderBy(stored()).toQuery());":                                                   filled,
		"await store.raw(store(stored()).count('*').toQuery());":                                                                           filled,
		"const column = stored(); await store.raw(store(stored()).whereRaw('?? = ?', [column, '']).update({ [column]: null }).toQuery());": filled,
		// Raw text is copied as it is, wherever it came from.
		"await store.raw(store('items').where('id', name).whereRaw(stored()).toQuery());":                 unproven,
		"await store.raw(store('items').where('id', name).orderByRaw(name ? stored() : 'id').toQuery());": unproven,
	} {
		if got := reportsOf(t, declarations, body, check); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
	}
}
