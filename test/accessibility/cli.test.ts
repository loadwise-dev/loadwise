// `loadwise a11y` shares the source pass with only the accessibility analyzer, reads markup files beside it and skips
// itself on projects without frontend sources.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';

interface SourceReport {
  scannedFiles: number;
  findings: Finding[];
  baselineHidden?: number;
}

interface CheckReport {
  accessibility: SourceReport | null;
  performance?: SourceReport | null;
}

interface BaselineDocument {
  pillars: Record<string, { findings: unknown[] }>;
}

interface SarifDocument {
  runs: { automationDetails: { id: string } }[];
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const tsconfig = JSON.stringify({
  compilerOptions: { target: 'ES2022', module: 'NodeNext', jsx: 'preserve', lib: ['ES2022', 'DOM'], types: [] },
  include: ['*.tsx', '*.ts'],
});
const tsxSource = 'export const Logo = () => <img src="logo.png" />;\n';
const htmlSource = '<html><body><img src="x"><button>Go</button></body></html>\n';

function createProject(context: TestContext, files: Record<string, string>): string {
  return tempProject(context, files, { isolate: false, prefix: 'loadwise-a11y-cli-' });
}

function frontendProject(context: TestContext): string {
  return createProject(context, { 'tsconfig.json': tsconfig, 'Logo.tsx': tsxSource, 'index.html': htmlSource });
}

function backendProject(context: TestContext): string {
  return createProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', module: 'NodeNext' }, include: ['*.ts'] }),
    'package.json': JSON.stringify({ name: 'backend', dependencies: { express: '5.0.0' } }),
    'server.ts': 'export const port = 3000;\n',
  });
}

function run(directory: string, args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], { cwd: directory, encoding: 'utf8' });
}

function accessibilityFindingsOf(report: SourceReport): Finding[] {
  assert.ok(Array.isArray(report.findings));
  for (const finding of report.findings) assert.ok(finding.ruleId.startsWith('a11y-'), finding.ruleId);
  return report.findings;
}

type FindingSite = [ruleId: string, file: string, line: number | undefined];

/** Each finding as rule, file and line, so a test pins exactly what the fixture reports. */
function findingSites(report: SourceReport): FindingSite[] {
  return accessibilityFindingsOf(report).map(({ ruleId, file, line }) => [ruleId, path.basename(file ?? ''), line]);
}

const markupFindingSites: FindingSite[] = [
  ['a11y-img-missing-alt', 'index.html', 1],
  ['a11y-html-missing-lang', 'index.html', 1],
];
// The image without alt text in Logo.tsx and the two markup problems in index.html.
const frontendFindingSites: FindingSite[] = [['a11y-img-missing-alt', 'Logo.tsx', 1], ...markupFindingSites];

test('a11y --help lists its own flags', () => {
  const help = run(process.cwd(), ['a11y', '--help']);
  assert.equal(help.status, 0);
  assert.match(help.stdout, /loadwise a11y/);
  assert.match(help.stdout, /\.html/);
});

test('check --only a11y skips a backend-only project with a note and a null report', (context) => {
  const directory = backendProject(context);
  const result = run(directory, ['check', '.', '--only', 'a11y', '--json']);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /no frontend sources .* skipped the accessibility checker/);
  assert.deepEqual(JSON.parse(result.stdout), {
    accessibility: null,
    _coverage: { accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' } },
  });
  fs.writeFileSync(path.join(directory, 'scan.json'), result.stdout);
  fs.writeFileSync(path.join(directory, 'outcomes.json'), JSON.stringify({ outcomes: [] }));
  const verified = run(directory, ['agent', 'verify', '--outcomes', 'outcomes.json', 'scan.json']);
  assert.equal(verified.status, 0, verified.stderr);
  assert.deepEqual(JSON.parse(verified.stdout).notApplicable, [
    { source: 'scan.json', checker: 'a11y', reason: 'no-frontend-sources' },
  ]);
});

test('check rejects an unknown workspace before starting the accessibility checker', (context) => {
  const directory = backendProject(context);
  const unknownWorkspace = run(directory, ['check', '--only', 'a11y', '--json', '--workspace', 'missing']);
  assert.equal(unknownWorkspace.status, 2, unknownWorkspace.stderr);
  assert.match(unknownWorkspace.stderr, /--workspace missing matches no workspace package/);
  assert.equal(unknownWorkspace.stdout, '');
});

test('check --only a11y keeps findings and marks coverage incomplete when a component cannot be parsed', (context) => {
  const directory = frontendProject(context);
  fs.writeFileSync(path.join(directory, 'Broken.tsx'), 'export const = ;\n');
  const result = run(directory, ['check', '--only', 'a11y', '--json']);
  assert.equal(result.status, 2, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.deepEqual(report._coverage, { accessibility: { status: 'incomplete', exitCode: 2 } });
  assert.deepEqual(findingSites(report.accessibility), frontendFindingSites);
  assert.equal(report.accessibility.skippedFiles.length, 1);
  assert.equal(report.accessibility.skippedFiles[0].file, 'Broken.tsx');
});

test('a11y forwards component mappings from the project configuration', (context) => {
  const directory = createProject(context, {
    'tsconfig.json': tsconfig,
    'Logo.tsx': 'export const Logo = () => <Image src="logo.png" />;',
    'loadwise.config.json': JSON.stringify({ accessibility: { components: { Image: 'img' } } }),
  });
  const result = run(directory, ['a11y', '-p', '.', '--json']);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(findingSites(JSON.parse(result.stdout)), [['a11y-img-missing-alt', 'Logo.tsx', 1]]);
});

test('a11y on a backend-only project reports no findings', (context) => {
  const directory = backendProject(context);
  const result = run(directory, ['a11y', '-p', '.', '--json']);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(accessibilityFindingsOf(JSON.parse(result.stdout)), []);
});

test('a11y reads a Jinja child template without failing the run', (context) => {
  const directory = createProject(context, {
    'templates/page.html.j2': '{% extends "base.html" %}\n{% block content %}<img src="a.png">{% endblock %}\n',
  });
  const result = run(directory, ['a11y', '-p', '.', '--json']);
  assert.equal(result.status, 0, result.stderr);
  const report: SourceReport = JSON.parse(result.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(accessibilityFindingsOf(report), []);
});

test('check --only a11y reads the tsx and html files of a frontend project', (context) => {
  const directory = frontendProject(context);
  const result = run(directory, ['check', '.', '--only', 'a11y', '--json']);
  assert.equal(result.status, 1, result.stderr);
  const report: CheckReport = JSON.parse(result.stdout);
  assert.ok(report.accessibility);
  assert.ok(report.accessibility.scannedFiles >= 2, 'the tsx and the html file are both scanned');
  assert.deepEqual(findingSites(report.accessibility), frontendFindingSites);
});

test('a11y checks a markup file named on the command line', (context) => {
  const directory = frontendProject(context);
  const result = run(directory, ['a11y', 'index.html', '--json']);
  assert.equal(result.status, 1, result.stderr);
  const report: SourceReport = JSON.parse(result.stdout);
  assert.equal(report.scannedFiles, 1);
  for (const finding of accessibilityFindingsOf(report)) assert.equal(finding.file, 'index.html');
  assert.deepEqual(findingSites(report), markupFindingSites);
});

test('check --only perf,a11y shares one pass and prints both reports', (context) => {
  const directory = frontendProject(context);
  const result = run(directory, ['check', '.', '--only', 'perf,a11y', '--json']);
  assert.equal(result.status, 1, result.stderr);
  const report: CheckReport = JSON.parse(result.stdout);
  assert.deepEqual(Object.keys(report).sort(), ['accessibility', 'performance']);
  assert.ok(report.accessibility);
  assert.deepEqual(findingSites(report.accessibility), frontendFindingSites);
});

test('check --only sec,a11y shares one pass and prints both reports', (context) => {
  const directory = frontendProject(context);
  const result = run(directory, ['check', '.', '--only', 'sec,a11y', '--json']);
  assert.equal(result.status, 1, result.stderr);
  const report: CheckReport = JSON.parse(result.stdout);
  assert.deepEqual(Object.keys(report).sort(), ['accessibility', 'security']);
  assert.ok(report.accessibility);
  assert.ok(report.accessibility.scannedFiles >= 2);
  assert.deepEqual(findingSites(report.accessibility), frontendFindingSites);
});

test('check --workspace on a backend-only package skips the accessibility checker', (context) => {
  const directory = createProject(context, {
    'package.json': JSON.stringify({ name: 'root', workspaces: ['packages/*'] }),
  });
  const packages: Record<string, Record<string, string>> = {
    api: { 'server.ts': 'export const port = 3000;\n' },
    web: { 'index.html': htmlSource },
  };
  for (const [name, files] of Object.entries(packages)) {
    const packageDirectory = path.join(directory, 'packages', name);
    fs.mkdirSync(packageDirectory, { recursive: true });
    fs.writeFileSync(path.join(packageDirectory, 'package.json'), JSON.stringify({ name }));
    fs.writeFileSync(path.join(packageDirectory, 'tsconfig.json'), tsconfig);
    for (const [file, text] of Object.entries(files)) fs.writeFileSync(path.join(packageDirectory, file), text);
  }
  const result = run(directory, ['check', '.', '--only', 'a11y', '--workspace', 'api', '--json']);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /no frontend sources/);
});

test('--ignore accepts an accessibility rule and rejects unknown ones', (context) => {
  const directory = frontendProject(context);
  const unfiltered = run(directory, ['a11y', '-p', '.', '--json']);
  assert.equal(unfiltered.status, 1, unfiltered.stderr);
  assert.deepEqual(findingSites(JSON.parse(unfiltered.stdout)), frontendFindingSites);
  const accepted = run(directory, ['a11y', '-p', '.', '--ignore', 'a11y-img-missing-alt', '--json']);
  assert.equal(accepted.status, 1, accepted.stderr);
  const report: SourceReport = JSON.parse(accepted.stdout);
  assert.deepEqual(
    findingSites(report),
    frontendFindingSites.filter(([ruleId]) => ruleId !== 'a11y-img-missing-alt'),
  );
  const rejected = run(directory, ['a11y', '-p', '.', '--ignore', 'a11y-not-a-rule']);
  assert.equal(rejected.status, 2);
  assert.match(rejected.stderr, /Unknown source rule: a11y-not-a-rule/);
});

test('the baseline file records an accessibility section', (context) => {
  const directory = frontendProject(context);
  const written = run(directory, ['a11y', '-p', '.', '--write-baseline']);
  assert.equal(written.status, 0, written.stderr);
  const document: BaselineDocument = JSON.parse(
    fs.readFileSync(path.join(directory, 'loadwise-baseline.json'), 'utf8'),
  );
  assert.deepEqual(Object.keys(document.pillars), ['accessibility']);
  assert.equal(document.pillars.accessibility.findings.length, frontendFindingSites.length);
  const compared = run(directory, ['a11y', '-p', '.', '--baseline', '--json']);
  assert.equal(compared.status, 0, compared.stderr);
  const report: SourceReport = JSON.parse(compared.stdout);
  assert.deepEqual(accessibilityFindingsOf(report), []);
  assert.equal(report.baselineHidden, frontendFindingSites.length);
});

test('SARIF output has an accessibility run', (context) => {
  const directory = frontendProject(context);
  const result = run(directory, ['check', '.', '--only', 'a11y', '--format', 'sarif']);
  assert.ok([0, 1].includes(result.status ?? -1), result.stderr);
  const sarif: SarifDocument = JSON.parse(result.stdout);
  assert.equal(sarif.runs.length, 1);
  assert.equal(sarif.runs[0].automationDetails.id, 'loadwise/accessibility/');
});

test('the config schema accepts a11y as a checker and the accessibility rule ids', () => {
  const schemaText = fs.readFileSync(packagePath('schema/loadwise.config.schema.json'), 'utf8');
  const schema: { properties: { checkers: { items: { enum: string[] } } } } = JSON.parse(schemaText);
  assert.ok(schema.properties.checkers.items.enum.includes('a11y'));
  assert.ok(schemaText.includes('"a11y-img-missing-alt"'));
});

test('running the mixed-case HTML button fix twice preserves the first edit', (context) => {
  const original = '<form>\n  <BuTtOn onclick="save()">Save</BuTtOn>\n</form>';
  const directory = createProject(context, { 'form.html': original });
  const args = ['fix', 'a11y', '--all'];
  const file = path.join(directory, 'form.html');
  const first = run(directory, args);
  assert.equal(first.status, 0, first.stderr || first.stdout);
  const fixed = fs.readFileSync(file, 'utf8');
  assert.equal(fixed, original.replace('<BuTtOn ', '<BuTtOn type="button" '));
  const second = run(directory, args);
  assert.equal(second.status, 0, second.stderr || second.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), fixed);
});

test('static Astro markup discovery ignores frontmatter, expressions and unknown components', (context) => {
  const directory = createProject(context, {
    'src/Card.astro': [
      '---',
      'const fake = "<img src=code.png>";',
      '---',
      '<main>',
      '  <img src="bound.png" alt={label} />',
      '  {condition ? <img src="conditional.png" /> : null}',
      '  <Picture><img src="slot.png" /></Picture>',
      '  <img src="spread.png" {...props} />',
      '  <img src="hero.png" />',
      '  é <img src="hero2.png" />',
      '  <><img src="fragment.png" /></>',
      '  <Fragment set:html={content}><img src="overridden.png" /></Fragment>',
      '</main>',
    ].join('\r\n'),
  });
  for (const args of [
    ['check', '--only', 'a11y', '--json'],
    ['a11y', 'src/Card.astro', '--json'],
  ]) {
    const result = run(directory, args);
    assert.equal(result.status, 1, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.deepEqual(
      (report.accessibility ?? report).findings.map(({ ruleId, line, column }: Finding) => [ruleId, line, column]),
      [
        ['a11y-img-missing-alt', 9, 3],
        ['a11y-img-missing-alt', 10, 5],
        ['a11y-img-missing-alt', 11, 5],
      ],
    );
  }
});

test('Astro preserves opaque heading boundaries', (context) => {
  const directory = createProject(context, {
    'src/Context.astro': [
      '<main>',
      '  <h1>Title</h1>',
      '  {ready && <h2>Subtitle</h2>}',
      '  <h3>After expression</h3>',
      '</main>',
      '<section>',
      '  <h1>Component title</h1>',
      '  <Heading><h2>Slot heading</h2></Heading>',
      '  <h3>After component</h3>',
      '</section>',
      '<article>',
      '  <h1>Static title</h1>',
      '  <h3>Static gap</h3>',
      '</article>',
    ].join('\n'),
  });
  const result = run(directory, ['a11y', 'src/Context.astro', '--json']);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(
    JSON.parse(result.stdout).findings.map(({ ruleId, line, column }: Finding) => [ruleId, line, column]),
    [['a11y-heading-level-skipped', 13, 3]],
  );
});

test('Astro preserves uncertain label targets without hiding unlabelled static controls', (context) => {
  const directory = createProject(context, {
    'src/Uncertain.astro': [
      '<form>',
      '  <label for="one">One</label>',
      '  <input id="one" />',
      '  {true && <label for="two">Two</label>}',
      '  <input id="two" />',
      '  {true && <label for="image">Submit</label>}',
      '  <input id="image" type="image" src="/go.png" />',
      '  <input />',
      '</form>',
    ].join('\n'),
    'src/Static.astro': [
      '<form>',
      '  <label for="one">One</label>',
      '  <input id="one" />',
      '  <label for="two" set:text="Two" />',
      '  <input id="two" />',
      '  <input id="three" />',
      '</form>',
    ].join('\n'),
  });
  const result = run(directory, ['a11y', 'src/Uncertain.astro', 'src/Static.astro', '--json']);
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(
    JSON.parse(result.stdout).findings.map(({ file, ruleId, line, column }: Finding) => [
      path.basename(file ?? ''),
      ruleId,
      line,
      column,
    ]),
    [
      ['Uncertain.astro', 'a11y-missing-form-label', 8, 3],
      ['Static.astro', 'a11y-missing-form-label', 6, 3],
    ],
  );
});

test('static controlled autoplay is optional and can only be removed by a reviewed selection', (context) => {
  const original = '<audio src="sample.ogg" AUTOPlay controls></audio>';
  const directory = createProject(context, {
    'plain.html': original,
    'managed.html': '<audio src="sample.ogg" autoplay controls></audio><script src="player.js"></script>',
    'muted.html': '<video src="sample.mp4" autoplay muted controls></video>',
    'dynamic.html': '<audio src="{{ track }}" autoplay controls></audio>',
  });
  const file = path.join(directory, 'plain.html');
  const scope = ['a11y', '-p', '.'];
  const defaultCheck = run(directory, [...scope, '--json']);
  assert.equal(defaultCheck.status, 0, defaultCheck.stderr);
  assert.deepEqual(JSON.parse(defaultCheck.stdout).findings, []);

  const review = run(directory, [...scope, '--include-contextual', '--json']);
  assert.notEqual(review.status, 2, review.stderr);
  const { findings }: SourceReport = JSON.parse(review.stdout);
  assert.equal(findings.length, 1);
  const [finding] = findings;
  assert.equal(finding.file, 'plain.html');
  assert.equal(finding.ruleId, 'a11y-media-autoplay');
  assert.equal(finding.fix?.requiresReview, true);
  assert.match(finding.fix?.changes[0].after ?? '', /<audio src="sample\.ogg" controls>/);

  const bulk = run(directory, [...scope, '--include-contextual', '--fix', '--yes', '--no-format', '--no-comments']);
  assert.equal(bulk.status, 0, bulk.stderr || bulk.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), original);

  assert.ok(finding.id);
  const selected = run(directory, [...scope, '--fix', '--only', finding.id, '--json', '--no-format', '--no-comments']);
  assert.equal(selected.status, 0, selected.stderr || selected.stdout);
  assert.deepEqual(JSON.parse(selected.stdout).applied, [finding.id]);
  assert.equal(fs.readFileSync(file, 'utf8'), '<audio src="sample.ogg" controls></audio>');
  const next = run(directory, [...scope, '--include-contextual', '--json']);
  assert.equal(next.status, 0, next.stderr);
  assert.deepEqual(JSON.parse(next.stdout).findings, []);
});

test('captions review stays out of default CLI findings', (context) => {
  const directory = createProject(context, {
    'page.html': '<main>\n  <video controls src="announcement.mp4"></video>\n</main>',
    'captioned.html': '<video controls src="talk.mp4"><track kind="captions" src="en.vtt"></video>',
  });
  const scope = ['a11y', '-p', '.', '--json'];
  const defaultCheck = run(directory, scope);
  assert.equal(defaultCheck.status, 0, defaultCheck.stderr);
  assert.deepEqual(JSON.parse(defaultCheck.stdout).findings, []);

  const review = run(directory, [...scope, '--include-contextual']);
  assert.notEqual(review.status, 2, review.stderr);
  const { findings }: SourceReport = JSON.parse(review.stdout);
  assert.deepEqual(
    findings.map(({ file, ruleId, line, column }) => [file, ruleId, line, column]),
    [['page.html', 'a11y-video-captions-review', 2, 3]],
  );
  assert.match(findings[0].contextualReason ?? '', /silent|speech/);
  assert.equal(findings[0].fix, undefined);
});
