import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { parseSecReport } from './helpers.js';
import { fileReviewReason, reviewedReason } from '../../lib/security/files/review-directive.js';
import { listProjectFiles, searchTrackedText } from '../../lib/security/files/project-files.js';
import type { TestContext } from 'node:test';
import type { LocatedFinding } from '../types/security.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import { reviewFirstOptInConfig, withReviewFirstOptIn } from '../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const tsconfig = '{"compilerOptions":{"types":[]},"include":["*.ts"]}';
const rootDockerfile = 'FROM node:22\nCMD ["node"]\n';
const syntheticToken = 'ghp_' + 'q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIy';

// The checked rules are hidden by default. A fixture's own config gains the opt-in; otherwise the repository
// carries an opt-in config that Git never lists.
function repository(context: TestContext, files: Record<string, string>) {
  const ownConfig = 'loadwise.config.json' in files;
  const root = tempProject(context, ownConfig ? withReviewFirstOptIn(files) : files, {
    isolate: false,
    prefix: 'loadwise-scope-',
  });
  spawnSync('git', ['-C', root, 'init', '-q']);
  spawnSync('git', ['-C', root, 'add', '-f', '.']);
  if (ownConfig) return root;
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.appendFileSync(path.join(root, '.git', 'info', 'exclude'), '\nloadwise.config.json\n');
  return root;
}

function sec(cwd: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, 'sec', ...args], { cwd, encoding: 'utf8', windowsHide: true });
}

test('a # directive on the line above or at the end of the line reviews the rule it names', () => {
  const above = ['# loadwise-reviewed dockerfile-runs-as-root -- builder image only', 'FROM node:22'];
  assert.equal(reviewedReason(above, 2, 'dockerfile-runs-as-root'), 'Reviewed in source: builder image only');
  const inline = ['JWT_SECRET=abc # loadwise-reviewed committed-secret -- rotated, test tenant'];
  assert.match(reviewedReason(inline, 1, 'committed-secret') ?? '', /rotated/);
  assert.equal(reviewedReason(above, 2, 'committed-secret'), undefined);
  assert.equal(
    reviewedReason(['VALUE="text # loadwise-reviewed committed-secret -- quoted"'], 1, 'committed-secret'),
    undefined,
  );
  assert.equal(reviewedReason(['FROM node:22 # loadwise-reviewed dockerfile-runs-as-root', 'x'], 2, 'x'), undefined);
});

test('a // directive reviews Jenkinsfile and Terraform findings, but not findings in # comment files', () => {
  const directive = (ruleId: string) => `  // loadwise-reviewed ${ruleId} -- validated upstream`;
  const jenkinsfile = ['pipeline {', directive('jenkinsfile-script-injection'), '  sh "echo ${env.BRANCH_NAME}"', '}'];
  const jenkinsLookup = fileReviewReason('ci/Jenkinsfile', jenkinsfile.join('\n'));
  assert.equal(
    jenkinsLookup?.({ line: 3, ruleId: 'jenkinsfile-script-injection' }),
    'Reviewed in source: validated upstream',
  );
  const terraform = [
    'resource "aws_db_instance" "a" {',
    directive('terraform-hardcoded-credential'),
    '  password = "x"',
    '}',
  ];
  const terraformLookup = fileReviewReason('infra/main.tf', terraform.join('\n'));
  const comment = fileReviewReason(
    'infra/main.tf',
    "target = 1 // owner's note // loadwise-reviewed sample -- intentional",
  );
  assert.equal(comment?.({ line: 1, ruleId: 'sample' }), 'Reviewed in source: intentional');
  const quoted = fileReviewReason('infra/main.tf', 'target = "// loadwise-reviewed sample -- literal"');
  assert.equal(quoted?.({ line: 1, ruleId: 'sample' }), undefined);
  assert.match(terraformLookup?.({ line: 3, ruleId: 'terraform-hardcoded-credential' }) ?? '', /validated upstream/);
  const dockerfile = ['FROM node:22', directive('dockerfile-runs-as-root'), 'USER root'];
  const dockerLookup = fileReviewReason('Dockerfile', dockerfile.join('\n'));
  assert.equal(dockerLookup?.({ line: 3, ruleId: 'dockerfile-runs-as-root' }), undefined);
});

test('a reviewed Dockerfile finding is contextual and the full report hides it by default', (context) => {
  const root = repository(context, {
    'tsconfig.json': tsconfig,
    'a.ts': 'export const a = 1;\n',
    Dockerfile: '# loadwise-reviewed dockerfile-runs-as-root -- one-off job image\nFROM node:22.11\n',
  });
  assert.equal(sec(root).status, 0);
  const shown = parseSecReport(sec(root, '--json', '--include-contextual').stdout);
  assert.equal(shown.findings[0].contextualReason, 'Reviewed in source: one-off job image');
});

test('tracked source tokens accept the advertised // directive only in a real comment', (context) => {
  const root = repository(context, {
    'tsconfig.json': tsconfig,
    'app.ts': [
      '// loadwise-reviewed committed-secret -- retired fixture',
      `export const retired = '${syntheticToken}';`,
      'export const template = `',
      '// loadwise-reviewed committed-secret -- inside a literal',
      syntheticToken,
      '`;',
    ].join('\n'),
  });
  const run = sec(root, '--json');
  const secrets = parseSecReport(run.stdout).findings.filter(({ ruleId }) => ruleId === 'committed-secret');
  assert.deepEqual(
    secrets.map(({ line }) => line),
    [5],
  );
  const contextual = parseSecReport(sec(root, '--json', '--include-contextual').stdout);
  const reviewed = contextual.findings.find(({ ruleId, line }) => ruleId === 'committed-secret' && line === 2);
  assert.equal(reviewed?.contextualReason, 'Reviewed in source: retired fixture');
});

test('a failed Git token prefilter falls back to tracked files', (context) => {
  const root = repository(context, { 'tsconfig.json': tsconfig, 'app.ts': 'export {};', 'notes.txt': syntheticToken });
  fs.writeFileSync(path.join(root, '.env'), 'JWT_SECRET=' + syntheticToken);
  const config = spawnSync('git', ['-C', root, 'config', 'grep.threads', 'invalid']);
  assert.equal(config.status, 0);
  const run = sec(root, '--json');
  assert.equal(run.status, 1, run.stderr);
  const secrets = parseSecReport(run.stdout).findings.filter(({ ruleId }) => ruleId === 'committed-secret');
  assert.deepEqual(
    secrets.map(({ file }) => file),
    ['notes.txt'],
  );
  assert.ok(!run.stdout.includes(syntheticToken));
});

test('coalescing ignored files stops at the project root even with a trailing separator', (context) => {
  const root = repository(context, { 'nested/entry.ts': 'export {};' });
  const result = listProjectFiles(root + path.sep, (filename) => {
    assert.ok(filename === root || filename.startsWith(root + path.sep), filename);
    return true;
  });
  assert.ok(result.tracked);
  assert.deepEqual(result.files, []);
});

test('file checks leave ignored paths out of Git search, findings and scanned-file counts', (context) => {
  const root = repository(context, {
    'loadwise.config.json': JSON.stringify({ ignore: ['generated[old]'] }),
    'generated[old]/Dockerfile': rootDockerfile,
    'generated[old]/notes.txt': syntheticToken,
    Dockerfile: rootDockerfile,
    'app.txt': syntheticToken,
  });
  const ignoredDirectory = path.join(root, 'generated[old]');
  const { exclusions } = listProjectFiles(
    root,
    (file) => file === ignoredDirectory || file.startsWith(ignoredDirectory + path.sep),
  );
  const tracked = searchTrackedText(root, syntheticToken, exclusions);
  assert.ok(tracked);
  assert.deepEqual([...tracked], [path.join(root, 'app.txt')]);
  for (const args of [[], ['--staged']]) {
    const run = sec(root, '--json', ...args);
    assert.equal(run.status, 1, run.stderr);
    const report = parseSecReport(run.stdout);
    const files = report.findings.map(({ file }) => file).sort();
    assert.deepEqual(files, ['Dockerfile', 'app.txt']);
    // A staged scan also reads the added config file.
    assert.equal(report.scannedFiles, args.length ? 3 : 2);
  }
});

test('--staged prints a # dismiss command for Dockerfile and env findings', (context) => {
  const root = repository(context, {
    'tsconfig.json': tsconfig,
    'a.ts': 'export const a = 1;\n',
    Dockerfile: rootDockerfile,
  });
  const run = sec(root, '--staged');
  assert.equal(run.status, 1, run.stderr);
  assert.match(run.stdout, /^ {2}dismiss: # loadwise-reviewed dockerfile-runs-as-root -- <reason>$/m);
  assert.doesNotMatch(run.stdout, /dismiss: \/\//);
});

test('inside a monorepo the git top-level config files are checked once, without recursing into other folders', (context) => {
  const root = repository(context, {
    Dockerfile: rootDockerfile,
    'docs/Dockerfile': rootDockerfile,
    'apps/api/tsconfig.json': tsconfig,
    'apps/api/loadwise.config.json': reviewFirstOptInConfig,
    'apps/api/a.ts': 'export const a = 1;\n',
    'apps/api/Dockerfile': rootDockerfile,
  });
  const report = parseSecReport(sec(root, '-p', 'apps/api/tsconfig.json', '--json').stdout);
  const files = report.findings.map((finding: LocatedFinding) => finding.file);
  assert.equal(files.filter((file) => file === 'Dockerfile').length > 0, true);
  assert.ok(files.includes('apps/api/Dockerfile'));
  assert.ok(!files.includes('docs/Dockerfile'));
  assert.equal(new Set(report.findings.map((finding: LocatedFinding) => finding.id)).size, report.findings.length);
});

test('selecting two workspace packages reports the shared root Dockerfile once', (context) => {
  const root = repository(context, {
    'package.json': '{"workspaces":["apps/*"]}',
    Dockerfile: rootDockerfile,
    'apps/first/package.json': '{"name":"first"}',
    'apps/first/tsconfig.json': tsconfig,
    'apps/first/app.ts': 'export const first = 1;',
    'apps/second/package.json': '{"name":"second"}',
    'apps/second/tsconfig.json': tsconfig,
    'apps/second/app.ts': 'export const second = 2;',
  });
  const run = sec(root, '-p', '.', '--workspace', 'first', '--workspace', 'second', '--json');
  const { findings } = parseSecReport(run.stdout);
  assert.equal(
    findings.filter(({ file, ruleId }) => file === 'Dockerfile' && ruleId === 'dockerfile-runs-as-root').length,
    1,
  );
});

test('Dockerfiles with admin in their name are checked, while minified files are skipped', (context) => {
  const root = repository(context, {
    'tsconfig.json': tsconfig,
    'app.ts': 'export const app = 1;',
    'Dockerfile.admin.worker': rootDockerfile,
    'Dockerfile.worker.min.txt': rootDockerfile,
  });
  const { findings } = parseSecReport(sec(root, '--json').stdout);
  assert.deepEqual(
    findings.map(({ file }) => file),
    ['Dockerfile.admin.worker'],
  );
});

test('unchanged Dockerfiles do not contribute contextual findings to a staged scan', (context) => {
  const root = repository(context, {
    'tsconfig.json': tsconfig,
    'app.ts': 'export const app = 1;',
    'Dockerfile.dev': rootDockerfile,
  });
  const commit = spawnSync(
    'git',
    [
      '-C',
      root,
      '-c',
      'user.name=Loadwise Test',
      '-c',
      'user.email=loadwise@example.invalid',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '-qm',
      'fixture',
    ],
    { encoding: 'utf8' },
  );
  assert.equal(commit.status, 0, commit.stderr);
  fs.writeFileSync(path.join(root, 'app.ts'), 'export const app = 2;');
  const staged = spawnSync('git', ['-C', root, 'add', '--', 'app.ts'], { encoding: 'utf8' });
  assert.equal(staged.status, 0, staged.stderr);
  const run = sec(root, '--staged', '--json');
  assert.equal(run.status, 0, run.stderr);
  const report = parseSecReport(run.stdout);
  assert.deepEqual(report.findings, []);
  assert.equal(report.contextualFindingCount ?? 0, 0);
});

test('an infrastructure directory needs no TypeScript config for its security checks', (context) => {
  const root = repository(context, { 'containers/Dockerfile': rootDockerfile });
  for (const args of [['sec'], ['check', '--only', 'sec'], ['check', '--only', 'perf,sec']]) {
    const run = spawnSync(process.execPath, [bin, ...args, '--staged', '--json'], { cwd: root, encoding: 'utf8' });
    assert.equal(run.status, 1, run.stderr);
    const report = parseSecReport(run.stdout);
    const security = report.security ?? report;
    assert.equal(security.scannedFiles, 1);
    assert.deepEqual(
      security.findings.map(({ ruleId }) => ruleId),
      ['dockerfile-runs-as-root'],
    );
  }
});

test('changed-only finds an untracked Dockerfile without reading ignored files', (context) => {
  const root = repository(context, { '.gitignore': '.env\n' });
  const commit = spawnSync(
    'git',
    ['-C', root, '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.com', 'commit', '-qm', 'base'],
    { encoding: 'utf8' },
  );
  assert.equal(commit.status, 0, commit.stderr);
  fs.writeFileSync(path.join(root, 'Dockerfile'), rootDockerfile);
  fs.writeFileSync(path.join(root, '.env'), 'DEMO_VALUE=enabled\n');
  const changed = sec(root, '--changed-since', 'HEAD', '--json');
  assert.equal(changed.status, 1, changed.stderr);
  const report = parseSecReport(changed.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(
    report.findings.map(({ file, ruleId }) => [file, ruleId]),
    [['Dockerfile', 'dockerfile-runs-as-root']],
  );
});

test('an explicitly named Dockerfile is scanned without other project files', (context) => {
  const root = repository(context, { Dockerfile: rootDockerfile, 'other.Dockerfile': rootDockerfile });
  const result = sec(root, 'dockerfile', 'Dockerfile', '--json');
  assert.equal(result.status, 1, result.stderr);
  const report = parseSecReport(result.stdout);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(
    report.findings.map(({ file, ruleId }) => [file, ruleId]),
    [['Dockerfile', 'dockerfile-runs-as-root']],
  );
});

test('sec dockerfile and polyglot --help list only supported specialist options', (context) => {
  const root = repository(context, {});
  for (const subcommand of ['dockerfile', 'polyglot']) {
    const result = sec(root, subcommand, '--help');
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, new RegExp(`loadwise sec ${subcommand} <paths\\.\\.\\.>`));
    assert.doesNotMatch(result.stdout, /--ignore|--fix/);
  }
});

test('a tracked source folder named like build output is scanned; build output at the root is not', (context) => {
  const root = repository(context, {
    'src/build/settings.yaml': `token: ${syntheticToken}\n`,
    'dist/settings.yaml': `token: ${syntheticToken}\n`,
  });
  const files = listProjectFiles(root).files.map((file) => path.relative(root, file).split(path.sep).join('/'));
  assert.ok(files.includes('src/build/settings.yaml'));
  assert.ok(!files.includes('dist/settings.yaml'));
});

// Windows with core.symlinks=false checks a link out as a text file holding its target; Git still records mode 120000.
test('a file Git records as a symbolic link is left out like a link on disk', (context) => {
  const root = repository(context, { 'settings.yaml': 'name: app\n', 'static/mocha.js': '../node_modules/mocha.js' });
  const blob = spawnSync('git', ['-C', root, 'hash-object', '-w', '--', 'static/mocha.js'], { encoding: 'utf8' });
  spawnSync('git', ['-C', root, 'rm', '-q', '--cached', '--', 'static/mocha.js']);
  const link = `120000,${blob.stdout.trim()},static/mocha.js`;
  spawnSync('git', ['-C', root, 'update-index', '--add', '--cacheinfo', link]);
  const files = listProjectFiles(root).files.map((file) => path.relative(root, file).split(path.sep).join('/'));
  assert.deepEqual(files, ['settings.yaml']);
});

test('a project inside an examples folder keeps its security findings; its own examples stay contextual', (context) => {
  const root = path.join(tempDirectory(context, 'loadwise-examples-'), 'examples', 'app');
  const insecure =
    "import https from 'node:https';\nexport const agent = new https.Agent({ rejectUnauthorized: false });\n";
  for (const [name, text] of Object.entries({
    'package.json': '{}',
    'loadwise.config.json': reviewFirstOptInConfig,
    'tsconfig.json': '{"compilerOptions":{"types":[]},"include":["src"]}',
    'src/agent.ts': insecure,
    'src/examples/demo.ts': insecure,
  })) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
  const report = parseSecReport(sec(root, '--json', '--include-contextual').stdout);
  const tls = report.findings.filter((finding: LocatedFinding) => finding.ruleId === 'tls-verification-disabled');
  assert.deepEqual(
    tls
      .map((finding: LocatedFinding) => [finding.file.split(path.sep).join('/'), Boolean(finding.contextualReason)])
      .sort(),
    [
      ['src/agent.ts', false],
      ['src/examples/demo.ts', true],
    ],
  );
});
