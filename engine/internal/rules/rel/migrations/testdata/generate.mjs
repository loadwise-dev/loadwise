// Writes extraction_cases.json: every SQL migration text a migration golden extracts with extractSqlText, with the
// operations the JavaScript extractor returned for it, which extraction_test.go compares against. With a built
// Loadwise checkout, it also runs that checkout's extractSqlText on texts with non-ASCII characters, where UTF-8 byte
// offsets and UTF-16 positions differ.
//
//   node engine/internal/rules/rel/migrations/testdata/generate.mjs <fixture goldens root> [<built loadwise checkout>]
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [root, checkout] = process.argv.slice(2);
if (!root) throw new Error('usage: generate.mjs <fixture goldens root> [<built loadwise checkout>]');

const unicodeTexts = [
  ['postgres', 'é.sql', "-- café ☕\nALTER TABLE \"café\" ADD COLUMN \"naïve\" text NOT NULL DEFAULT now();\nALTER TABLE \"😀\" DROP COLUMN \"ü\", ALTER COLUMN \"ß\" SET NOT NULL;\nCREATE INDEX \"idx_é\" ON \"ünïcödé\" (a);\nSELEC 'é😀' FROM x;\n"],
  ['mysql', 'é.sql', "-- café ☕\nALTER TABLE `café` ADD COLUMN `naïve` INT NOT NULL, DROP COLUMN `😀`;\nCREATE INDEX `idx_é` ON `ü` (a);\n"],
  ['sqlite', 'é.sql', "-- café ☕\nCREATE TABLE \"café\" (\"ü\" TEXT);\nALTER TABLE \"😀\" RENAME TO \"ß\";\nDROP TABLE \"é\";\n"],
];
const index = JSON.parse(fs.readFileSync(path.join(root, 'index.json'), 'utf8'));

const cases = new Map();
for (const { file } of index.files) {
  if (!file.startsWith('goldens/rel/')) continue;
  const golden = JSON.parse(fs.readFileSync(path.join(root, file), 'utf8'));
  const policy = golden.policy ?? {};
  if (policy.extraction !== 'extractSqlText' || !Array.isArray(policy.operations)) continue;
  const text = golden.files?.[golden.target];
  if (typeof text !== 'string') continue;
  const key = JSON.stringify([policy.dialect, golden.target, text]);
  const operations = JSON.stringify(policy.operations);
  const known = cases.get(key);
  if (known && known.operations !== operations) throw new Error(`${file}: the same text extracted differently`);
  cases.set(key, { dialect: policy.dialect, file: golden.target, text, operations, golden: known?.golden ?? file });
}
if (checkout) {
  const { extractSqlText, prepareDialect } = await import(
    pathToFileURL(path.join(checkout, 'dist/lib/performance/migrations/extract-sql.js')).href
  );
  for (const [dialect, file, text] of unicodeTexts) {
    await prepareDialect(dialect);
    const { operations } = extractSqlText(text, { dialect, file });
    const golden = `unicode/${dialect}`;
    cases.set(JSON.stringify([dialect, file, text]), { dialect, file, text, operations: JSON.stringify(operations), golden });
  }
}
const sorted = [...cases.values()]
  .sort((left, right) => (left.golden < right.golden ? -1 : left.golden > right.golden ? 1 : 0))
  .map(({ operations, ...rest }) => ({ ...rest, operations: JSON.parse(operations) }));
fs.writeFileSync(path.join(import.meta.dirname, 'extraction_cases.json'), JSON.stringify(sorted, null, 1) + '\n');
const byDialect = {};
for (const entry of sorted) byDialect[entry.dialect] = (byDialect[entry.dialect] ?? 0) + 1;
console.log(JSON.stringify({ cases: sorted.length, byDialect }));

// code_extraction_cases.json: what the checkout's extractCodeFile returns for every migration module a golden
// extracts (which must equal the unit operations the golden recorded) and for the modules of code_modules.mjs.
if (checkout) {
  const { extractCodeFile } = await import(
    pathToFileURL(path.join(checkout, 'dist/lib/performance/migrations/extract-code.js')).href
  );
  const { prepareDialect } = await import(
    pathToFileURL(path.join(checkout, 'dist/lib/performance/migrations/extract-sql.js')).href
  );
  const { codeModules } = await import('./code_modules.mjs');
  for (const dialect of ['postgres', 'mysql', 'sqlite']) await prepareDialect(dialect);
  const extract = (golden, file, text, dialect) => {
    const { framework, units, helpersTruncated } = extractCodeFile(text, { file, dialect });
    return { golden, dialect, file, text, framework, helpersTruncated, units: JSON.parse(JSON.stringify(units)) };
  };
  const codeCases = new Map();
  for (const { file } of index.files) {
    if (!file.startsWith('goldens/rel/')) continue;
    const golden = JSON.parse(fs.readFileSync(path.join(root, file), 'utf8'));
    const policy = golden.policy ?? {};
    if (policy.extraction !== 'extractCodeFile' || !Array.isArray(policy.operations)) continue;
    const text = golden.files?.[golden.target];
    if (typeof text !== 'string') continue;
    const extracted = extract(file, golden.target, text, policy.dialect);
    const recorded = JSON.stringify(policy.operations);
    if (JSON.stringify(extracted.units[policy.unitIndex]?.operations) !== recorded) {
      throw new Error(`${file}: the checkout extracts other operations than the golden recorded`);
    }
    const key = JSON.stringify([policy.dialect, golden.target, text]);
    if (!codeCases.has(key)) codeCases.set(key, extracted);
  }
  for (const [name, file, text, dialects] of codeModules) {
    for (const dialect of dialects) {
      codeCases.set(JSON.stringify([dialect, file, text]), extract(`modules/${name}/${dialect}`, file, text, dialect));
    }
  }
  const codeSorted = [...codeCases.values()].sort((left, right) =>
    left.golden < right.golden ? -1 : left.golden > right.golden ? 1 : 0,
  );
  fs.writeFileSync(
    path.join(import.meta.dirname, 'code_extraction_cases.json'),
    JSON.stringify(codeSorted, null, 1) + '\n',
  );
  const byFramework = {};
  let operations = 0;
  for (const entry of codeSorted) {
    byFramework[entry.framework] = (byFramework[entry.framework] ?? 0) + 1;
    for (const unit of entry.units) operations += unit.operations.length;
  }
  console.log(JSON.stringify({ codeCases: codeSorted.length, byFramework, operations }));
}
