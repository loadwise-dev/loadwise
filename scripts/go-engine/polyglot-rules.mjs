// Writes engine/internal/rules/maint/polyglot/rules.json, the ast-grep rules the maintainability polyglot scan passes
// for each non-JavaScript language. The rules come from the built CLI (`dist/polyglot`), so they never drift from
// analyzePolyglot in lib/maintainability/polyglot.ts.
//
//   node scripts/go-engine/polyglot-rules.mjs [--dist <dir>] [--check]
//
// --check fails when the committed file differs from what the current build produces.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';

const repositoryRoot = path.resolve(import.meta.dirname, '..', '..');
const output = path.join(repositoryRoot, 'engine', 'internal', 'rules', 'maint', 'polyglot', 'rules.json');

const { values } = parseArgs({ options: { dist: { type: 'string' }, check: { type: 'boolean' } } });
const rulesModule = path.resolve(values.dist ?? path.join(repositoryRoot, 'dist'), 'polyglot/maintainability/rules.js');
if (!fs.existsSync(rulesModule)) throw new Error(`No built CLI at ${rulesModule}; run the TypeScript build first.`);

const { byLanguage, rulesFor } = await import(pathToFileURL(rulesModule).href);
const languages = [...byLanguage].map(([name, { parser, extensions }]) => ({
  name,
  parser,
  extensions,
  rules: rulesFor(name),
}));
const text = JSON.stringify({ languages }, null, 1) + '\n';

if (values.check) {
  const committed = fs.existsSync(output) ? fs.readFileSync(output, 'utf8') : '';
  if (committed !== text) {
    console.error(
      `${path.relative(repositoryRoot, output)} is out of date; run node scripts/go-engine/polyglot-rules.mjs.`,
    );
    process.exit(1);
  }
} else {
  fs.mkdirSync(path.dirname(output), { recursive: true });
  fs.writeFileSync(output, text);
  console.log(`Wrote ${path.relative(repositoryRoot, output)}.`);
}
