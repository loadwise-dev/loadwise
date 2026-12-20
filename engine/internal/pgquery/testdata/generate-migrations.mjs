// Writes migration_cases.json: the SQL of every PostgreSQL migration operation the checkPostgresUnit goldens record,
// with npm libpg-query's parseSync result and the defaultExpression subtrees the rules read, which
// migration_cases_test.go compares against.
//
//   node engine/internal/pgquery/testdata/generate-migrations.mjs <fixture goldens root>
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { loadModule, parseSync } = require('libpg-query');

const root = process.argv[2];
if (!root) throw new Error('usage: generate-migrations.mjs <fixture goldens root>');
const index = JSON.parse(fs.readFileSync(path.join(root, 'index.json'), 'utf8'));

const queries = new Map();
for (const { file } of index.files) {
  if (!file.startsWith('goldens/rel/')) continue;
  const golden = JSON.parse(fs.readFileSync(path.join(root, file), 'utf8'));
  if (golden.entry !== 'checkPostgresUnit' || !Array.isArray(golden.policy?.operations)) continue;
  for (const operation of golden.policy.operations) {
    if (operation.builder || typeof operation.sql !== 'string') continue;
    const entry = queries.get(operation.sql) ?? { query: operation.sql, defaults: [] };
    if (operation.defaultExpression) {
      const tree = JSON.stringify(operation.defaultExpression);
      if (!entry.defaults.includes(tree)) entry.defaults.push(tree);
    }
    queries.set(operation.sql, entry);
  }
}

// No golden statement has non-ASCII text, so these cover locations after multi-byte characters.
for (const query of [
  'ALTER TABLE "café" ADD COLUMN "naïve" timestamptz NOT NULL DEFAULT now()',
  'CREATE INDEX "idx_😀" ON "ünïcödé" ("é", lower("ß"))',
  "ALTER TABLE t ADD CONSTRAINT \"ç_check\" CHECK (note <> 'é😀') NOT VALID",
  // The statements of the non-ASCII extraction case in rules/rel/migrations/testdata/generate.mjs.
  '-- café ☕\nALTER TABLE "café" ADD COLUMN "naïve" text NOT NULL DEFAULT now()',
  'ALTER TABLE "😀" DROP COLUMN "ü", ALTER COLUMN "ß" SET NOT NULL',
  'CREATE INDEX "idx_é" ON "ünïcödé" (a)',
  "SELEC 'é😀' FROM x",
]) {
  queries.set(query, { query, defaults: [] });
}

await loadModule();
const cases = [...queries.values()]
  .sort((left, right) => (left.query < right.query ? -1 : left.query > right.query ? 1 : 0))
  .map(({ query, defaults }) => {
    // Parser locations count UTF-8 bytes; the extractor maps them to UTF-16 offsets only where they differ.
    const offsets = Buffer.byteLength(query) === query.length ? 'same' : 'differ';
    try {
      const tree = JSON.stringify(parseSync(query));
      const found = defaults.filter((subtree) => tree.includes(subtree));
      return { query, offsets, tree, defaults, defaultsInTree: found.length };
    } catch (error) {
      return {
        query,
        offsets,
        error: error.message,
        ...(error.sqlDetails ? { cursor: error.sqlDetails.cursorPosition } : {}),
        defaults,
        defaultsInTree: 0,
      };
    }
  });
fs.writeFileSync(path.join(import.meta.dirname, 'migration_cases.json'), JSON.stringify(cases, null, 1) + '\n');
const summary = {
  cases: cases.length,
  trees: cases.filter((entry) => entry.tree).length,
  errors: cases.filter((entry) => entry.error).length,
  offsetsDiffer: cases.filter((entry) => entry.offsets === 'differ').length,
  defaults: cases.reduce((total, entry) => total + entry.defaults.length, 0),
  defaultsInTree: cases.reduce((total, entry) => total + entry.defaultsInTree, 0),
};
console.log(JSON.stringify(summary));
