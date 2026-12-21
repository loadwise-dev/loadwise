// Records what the JavaScript site-fix builders return for small hand-written cases, for sourcetest.Recorded. It covers
// shapes a scan of a fixture project does not reach. <folder>/cases.mjs exports the cases; each one's files are written to
// <folder>/projects/cases/<case name>/ and the results to <folder>/recorded.json:
//   node record-cases.mjs --dist <built loadwise dist folder> <folder>
//
// A case has rule, message, source, and at: a piece of the source where `|` marks the reported position. Optional: file
// (a.ts by default), files (other files by name), related (locations with file, at and message), extra (finding fields).
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const dist = path.resolve(process.argv[process.argv.indexOf('--dist') + 1]);
const folder = path.resolve(process.argv.at(-1));
const project = path.join(folder, 'projects', 'cases');
const { attachSiteFixes, loadBuilders } = await import(
  pathToFileURL(path.join(dist, 'lib', 'performance', 'site-fix.js')).href
);
const { default: cases } = await import(pathToFileURL(path.join(folder, 'cases.mjs')).href);
await loadBuilders();
rmSync(project, { recursive: true, force: true });
mkdirSync(project, { recursive: true });
process.chdir(project);

function position(source, at) {
  const mark = at.indexOf('|');
  const start = source.indexOf(at.replace('|', ''));
  if (mark < 0 || start < 0) throw new Error(`position not found: ${at}`);
  const before = source.slice(0, start + mark).split('\n');
  return { line: before.length, column: before.at(-1).length + 1 };
}

const recorded = [];
for (const { name, rule, message = '', source, at, file = 'a.ts', files = {}, related, extra = {} } of cases) {
  const texts = { [file]: source, ...files };
  for (const [relative, text] of Object.entries(texts)) {
    mkdirSync(path.dirname(path.join(name, relative)), { recursive: true });
    writeFileSync(path.join(name, relative), text);
  }
  const before = { ruleId: rule, file: `${name}/${file}`, ...position(source, at), message, ...extra };
  if (related)
    before.related = related.map((location) => ({
      file: `${name}/${location.file ?? file}`,
      ...position(texts[location.file ?? file], location.at),
      message: location.message ?? '',
    }));
  const after = structuredClone(before);
  const warnings = [];
  const report = console.error;
  console.error = (line) => warnings.push(`${line}\n`);
  attachSiteFixes([after]);
  console.error = report;
  recorded.push({ project: 'cases', stderr: warnings.join(''), findings: [before], after: [after] });
  console.log(`${after.fix ? 'fix ' : 'none'} ${name}${warnings.length ? ' FAILED' : ''}`);
}
writeFileSync(path.join(folder, 'recorded.json'), `${JSON.stringify(recorded, null, 1)}\n`);
