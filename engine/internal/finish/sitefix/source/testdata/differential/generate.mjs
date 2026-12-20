// Records what the JavaScript site-fix builders attach to synthetic findings at every token start of the fixtures, for
// the rules the recorded scans never exercise. Regenerate after changing a fixture:
//   node generate.mjs --dist <built loadwise dist folder>
import { readFileSync, readdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const distIndex = process.argv.indexOf('--dist');
if (distIndex === -1) throw new Error('usage: node generate.mjs --dist <dist>');
const dist = path.resolve(process.argv[distIndex + 1]);
const { attachSiteFixes, loadBuilders } = await import(
  pathToFileURL(path.join(dist, 'lib', 'performance', 'site-fix.js')).href
);
await loadBuilders();

const controlledAutoplayReview = 'Playback controls are present. Review whether the media should start by itself.';
const rulesByFolder = {
  html: [
    'a11y-button-missing-type',
    'a11y-html-missing-lang',
    'a11y-html-invalid-lang',
    'a11y-positive-tabindex',
    'a11y-viewport-zoom-disabled',
    'a11y-media-autoplay',
  ],
  script: ['unreachable-code', 'a11y-invalid-aria', 'a11y-button-missing-type'],
  email: ['a11y-input-missing-autocomplete'],
  pool: ['pg-transaction-on-pool'],
};

// Token starts: each word start and each punctuation character, as one-based line and UTF-16 column.
function positions(text) {
  const found = [];
  let line = 1;
  let column = 1;
  for (let index = 0; index < text.length; index++) {
    const character = text[index];
    if (character === '\n') {
      line++;
      column = 1;
      continue;
    }
    const isWord = /\w/.test(character);
    if (!/\s/.test(character) && (!isWord || index === 0 || !/\w/.test(text[index - 1]))) found.push([line, column]);
    column++;
  }
  return found;
}

process.chdir(here);
const cases = [];
for (const folder of Object.keys(rulesByFolder)) {
  for (const name of readdirSync(folder).sort()) {
    const file = `${folder}/${name}`;
    const text = readFileSync(file, 'utf8');
    const at = positions(text);
    for (const ruleId of rulesByFolder[folder]) {
      const findings = at.map(([line, column]) => {
        const finding = { ruleId, file, line, column };
        if (ruleId === 'a11y-media-autoplay') finding.contextualReason = controlledAutoplayReview;
        return finding;
      });
      attachSiteFixes(findings);
      const fixes = {};
      findings.forEach((finding, index) => {
        if (finding.fix) fixes[index] = finding.fix;
      });
      cases.push({ file, ruleId, positions: at, fixes });
    }
  }
}
writeFileSync(path.join(here, 'expected.json'), `${JSON.stringify(cases, null, 1)}\n`);
for (const { file, ruleId, positions: at, fixes } of cases)
  console.log(`${ruleId.padEnd(30)} ${file.padEnd(32)} ${String(at.length).padStart(4)} findings ${Object.keys(fixes).length} fixes`);
