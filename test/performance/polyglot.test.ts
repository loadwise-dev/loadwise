import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { packagePath } from '../../lib/shared/package-root.js';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { checkPolyglot } from '../../lib/performance/polyglot.js';
import { parseAstGrepMatch, retryCompatibility } from '../../lib/shared/analysis/polyglot-compatibility.js';
import { fileOf } from '../types/finding-fix.js';
import { nativeAvailable, nativeOnly } from '../shared/optional-ast-grep.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

test('ast-grep stdout tolerates blank lines and warnings without hiding damaged matches', () => {
  const match = {
    file: 'app.py',
    ruleId: 'example',
    message: 'example',
    text: 'f()',
    range: { start: { line: 0, column: 0 }, byteOffset: { start: 0, end: 3 } },
  };
  const lines = ['', '  ', 'warning: unsupported option', JSON.stringify(match), '  '];
  assert.deepEqual(lines.map(parseAstGrepMatch).filter(Boolean), [match]);
  assert.throws(() => parseAstGrepMatch('{"file":'), /malformed match JSON/);
  assert.throws(() => parseAstGrepMatch('{}'), /incomplete match/);
  for (const invalid of [
    { file: '' },
    { ruleId: '' },
    { range: { start: { column: 1 } } },
    { range: { start: { line: 0, column: null } } },
    { range: { start: { line: -1, column: 0 } } },
    { range: { start: { line: 0, column: 0.5 } } },
  ]) {
    assert.throws(() => parseAstGrepMatch(JSON.stringify({ ...match, ...invalid })), /incomplete match/);
  }
});

const optIn: { rules: Record<string, string> } = JSON.parse(reviewFirstOptInConfig);

function fixture(context: TestContext, files: Record<string, string | Buffer>) {
  const directory = tempDirectory(context, 'perfcheck polyglot ');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), content);
  return directory;
}

test('oversized Kotlin sources keep their parse error without starting a compatibility probe', async (context) => {
  const root = fixture(context, { 'large.kt': Buffer.alloc((1 << 20) + 1, 32) });
  const file = path.join(root, 'large.kt');
  const range = { start: { line: 0, column: 0 }, byteOffset: { start: 0, end: 1 } };
  const evidence = [{ file, range, language: 'Kotlin', ruleId: 'syntax-error', text: '', message: 'invalid' }];
  const binary = path.join(root, 'no-scanner');
  assert.equal(await retryCompatibility(binary, '', async () => assert.fail(), file, evidence), undefined);
});

const samples = {
  'items.py': `def collect(values):
    result = []
    for item in values:
        result = result + [item]
    return result

def append(values):
    result = []
    for item in values:
        result.append(item)
    return result
`,
  'read.go': `package demo
import "regexp"
func read(values []string) {
    cached := regexp.MustCompile("ab")
    for _, value := range values {
        _ = regexp.MustCompile("ab").MatchString(value)
        _ = cached.MatchString(value)
        _, _ = regexp.Compile(value)
        _ = func() { _ = regexp.MustCompile("deferred") }
    }
}
`,
  'Read.java': `import java.util.regex.Pattern;
class Read {
    void load(String[] values) {
        Pattern cached = Pattern.compile("ab");
        for (String value : values) {
            Pattern.compile("ab").matcher(value);
            cached.matcher(value);
            Pattern.compile(value);
            Runnable deferred = () -> Pattern.compile("deferred");
        }
    }
}
`,
  'Read.cs': `using System.Text.RegularExpressions;
class Read {
    void Run(string[] values) {
        var cached = new Regex("ab");
        foreach (var value in values) {
            new Regex(@"ab").IsMatch(value);
            cached.IsMatch(value);
            new Regex(value);
            System.Func<Regex> deferred = () => new Regex("deferred");
        }
    }
}
`,
  'read.rs': `use regex::Regex;
fn read(values: &[String]) {
    let cached = Regex::new("ab").unwrap();
    for value in values {
        let _ = Regex::new(r"ab").unwrap().is_match(value);
        let _ = cached.is_match(value);
        let _ = Regex::new(value);
        let _ = || Regex::new("deferred");
    }
}
`,
  'sgconfig.yml': 'this is deliberately invalid YAML: [',
};

test(
  'polyglot uses its bundled rules and reports only the five direct repeated operations',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, samples);
    const result = await checkPolyglot([directory]);
    assert.equal(result.scannedFiles, 5);
    assert.deepEqual(
      result.findings
        .map((finding): [string, number | undefined, string] => [
          path.basename(fileOf(finding)),
          finding.line,
          finding.ruleId,
        ])
        .sort((left, right) => left[2].localeCompare(right[2])),
      [
        ['Read.cs', 6, 'csharp-fixed-regex-in-loop'],
        ['read.go', 6, 'go-fixed-regexp-in-loop'],
        ['Read.java', 6, 'java-fixed-regex-in-loop'],
        ['items.py', 4, 'python-copy-growing-list'],
        ['read.rs', 5, 'rust-fixed-regex-in-loop'],
      ],
    );
    assert.ok(result.findings.every((finding) => finding.column > 0 && finding.message));
    const overlap = await checkPolyglot([path.join(directory, 'items.py'), directory]);
    assert.deepEqual(overlap, result);
  },
);

test('polyglot accepts clean explicit input and reports missing or unsupported inputs', async (context) => {
  const directory = fixture(context, { 'clean.py': 'print("ok")', 'notes.txt': 'example' });
  if (nativeAvailable) assert.deepEqual((await checkPolyglot([path.join(directory, 'clean.py')])).findings, []);
  else await assert.rejects(checkPolyglot([path.join(directory, 'clean.py')]), /optional @ast-grep/);
  await assert.rejects(checkPolyglot([]), /Pass at least one/);
  await assert.rejects(checkPolyglot([path.join(directory, 'missing.rs')]), /does not exist/);
  await assert.rejects(checkPolyglot([path.join(directory, 'notes.txt')]), /Expected a directory/);
});

test(
  'directory scans skip dependency and build trees while explicit files remain scannable',
  nativeOnly,
  async (context) => {
    const source = samples['items.py'];
    const directory = fixture(context, {
      'application.py': source,
      'generated.py': source,
      '.gitignore': 'generated.py\n',
    });
    const excluded = ['node_modules', 'vendor', 'dist'].map((name) => path.join(directory, name));
    const gitDirectory = path.join(directory, '.git');
    for (const folder of excluded) {
      fs.mkdirSync(folder);
      fs.writeFileSync(path.join(folder, 'example.py'), source);
    }
    try {
      const applicationFiles = (result: Awaited<ReturnType<typeof checkPolyglot>>) =>
        result.findings.map((finding) => path.basename(fileOf(finding))).sort();
      assert.deepEqual(applicationFiles(await checkPolyglot([directory])), ['application.py', 'generated.py']);
      fs.mkdirSync(gitDirectory);
      assert.deepEqual(applicationFiles(await checkPolyglot([directory])), ['application.py']);
      const requested = path.join(excluded[0], 'example.py');
      assert.deepEqual(applicationFiles(await checkPolyglot([directory, requested])), ['application.py', 'example.py']);
    } finally {
      if (fs.existsSync(gitDirectory)) fs.rmdirSync(gitDirectory);
      for (const folder of excluded) {
        fs.unlinkSync(path.join(folder, 'example.py'));
        fs.rmdirSync(folder);
      }
    }
  },
);

test('configured exclusions keep native directory ignores and literal filenames', nativeOnly, async (context) => {
  const source = samples['items.py'];
  const generated = 'generated[1].py';
  const directory = fixture(context, {
    [generated]: 'def broken(:',
    'generated1.py': source,
    'local.py': source,
    'scratch.py': source,
    '.gitignore': 'local.py\n',
    '.ignore': 'scratch.py\n',
  });
  fs.mkdirSync(path.join(directory, '.git'));
  const nested = path.join(directory, 'nested');
  fs.mkdirSync(nested);
  fs.writeFileSync(path.join(nested, generated), source);
  const generatedTree = path.join(directory, 'generated {code,docs}');
  fs.mkdirSync(generatedTree);
  fs.writeFileSync(path.join(generatedTree, 'broken.py'), 'def broken(:');
  const ignore = (_base: string, file: string) => file === path.join(directory, generated) || file === generatedTree;
  const scan = await checkPolyglot([directory], 'performance', ignore);
  assert.equal(scan.scannedFiles, 2);
  assert.deepEqual(scan.findings.map((item) => path.basename(fileOf(item))).sort(), ['generated1.py', generated]);
  const explicit = await checkPolyglot([directory, path.join(directory, 'local.py')], 'performance', ignore);
  assert.equal(explicit.scannedFiles, 3);
  assert.ok(explicit.findings.some((item) => path.basename(fileOf(item)) === 'local.py'));
});

test('non-source subdirectories do not change an entirely filtered scan', nativeOnly, async (context) => {
  const directory = fixture(context, { 'generated.py': 'def broken(:' });
  const notes = path.join(directory, 'notes');
  fs.mkdirSync(notes);
  fs.writeFileSync(path.join(notes, 'README.md'), 'No source code');
  const ignore = (_base: string, file: string) => path.basename(file) === 'generated.py';
  assert.deepEqual(await checkPolyglot([directory], 'performance', ignore), {
    scannedFiles: 0,
    skippedFiles: 0,
    findings: [],
  });
  await assert.rejects(checkPolyglot([notes], 'performance', ignore), /No supported source files/);
});

test(
  'polyglot excludes common shadowed or unrelated regex APIs and loop control expressions',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'shadow.go': `package demo
import "regexp"
var _ = regexp.MustCompile("outside")
type custom struct{}
func (custom) MustCompile(string) {}
func use(regexp custom, input []string) { for range input { regexp.MustCompile("shadow") } }`,
      'Shadow.java': `import java.util.regex.Pattern;
class Shadow {
  static class Fake { void compile(String p) {} }
  void load(Fake Pattern) { while (true) { Pattern.compile("shadow"); } }
}`,
      'Shadow.cs': `using System.Text.RegularExpressions;
using Regex = Custom.Widget;
class Shadow { void Load() { while (true) { new Regex("shadow"); } } }`,
      'shadow.rs': `use other::Regex;
fn load(values: &[u32]) { for _ in values { let _ = Regex::new("unrelated"); } }`,
      'control.py': `def check(values):
    items = []
    for items in values:
        items = items + [3]
    return items`,
    });
    assert.deepEqual((await checkPolyglot([directory])).findings, []);
  },
);

test(
  'polyglot omits zero or one Python iterations and locally shadowed Java and Rust regex constructors',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'items.py': `def scan(values):
    empty = []
    for item in []:
        empty = empty + [item]
    single = []
    for item in (42,):
        single = single + [item]
    spread = []
    for item in [*values]:
        spread = spread + [item]`,
      'Shadow.java': `import java.util.regex.Pattern;
class Shadow {
  static class Fake { void compile(String p) {} }
  void load(Fake[] values) { for (Fake Pattern : values) { Pattern.compile("shadow"); } }
}`,
      'shadow.rs': `mod regex {
    pub struct Regex;
    impl Regex { pub fn new(_: &str) -> Self { Self } }
}
fn load(values: &[i32]) { for _ in values { let _ = regex::Regex::new("local"); } }`,
      'alias.rs': `use crate::custom as regex;
mod custom { pub struct Regex; impl Regex { pub fn new(_: &str) -> Self { Self } } }
fn load(values: &[i32]) { for _ in values { let _ = regex::Regex::new("local"); } }`,
    });
    const { findings } = await checkPolyglot([directory]);
    assert.deepEqual(
      findings.map(({ ruleId, line }) => [ruleId, line]),
      [['python-copy-growing-list', 10]],
    );
  },
);

test('polyglot counts an empty supported file once and surfaces native input failures', nativeOnly, async (context) => {
  const directory = fixture(context, { 'empty.rs': '', 'bad.py': Buffer.from([255, 254, 255]) });
  assert.deepEqual(await checkPolyglot([path.join(directory, 'empty.rs')]), {
    scannedFiles: 1,
    skippedFiles: 0,
    findings: [],
  });
  const mixed = await checkPolyglot([directory]);
  assert.deepEqual(mixed, {
    scannedFiles: 1,
    skippedFiles: [
      {
        file: path.relative(process.cwd(), path.join(directory, 'bad.py')).split(path.sep).join('/'),
        reason: 'skipped=invalidUtf8',
      },
    ],
    findings: [],
  });
  assert.deepEqual(await checkPolyglot([directory, path.join(directory, 'bad.py')]), mixed);
});

test('explicit and directory inputs scan all supported mixed-case extensions', nativeOnly, async (context) => {
  const languageFiles = Object.entries(samples).filter(([name]) => name !== 'sgconfig.yml');
  const names = ['items.PY', 'read.gO', 'Read.JaVa', 'Read.CS', 'read.Rs'];
  const directory = fixture(
    context,
    Object.fromEntries(languageFiles.map(([, source], index) => [names[index], source])),
  );
  const explicit = names.map((filename) => path.join(directory, filename));
  const result = await checkPolyglot(explicit);
  assert.equal(result.scannedFiles, names.length);
  assert.deepEqual(result.findings.map(({ file }) => path.basename(file)).sort(), [...names].sort());
  assert.deepEqual(await checkPolyglot([directory, ...explicit]), result);
  const sameFile = path.join(directory, 'ITEMS.py');
  if (fs.existsSync(sameFile)) assert.deepEqual(await checkPolyglot([...explicit, sameFile]), result);
});

test('polyglot reports parser error nodes as invalid inputs', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'bad.py': 'def = not valid(',
    'bad.go': 'package demo\nfunc ??? {',
    'Bad.java': 'class Broken { void ??? }',
    'Bad.cs': 'class Broken { void ??? }',
    'bad.rs': 'fn ??? {',
  });
  for (const filename of fs.readdirSync(directory).filter((name) => name !== 'loadwise.config.json')) {
    await assert.rejects(checkPolyglot([path.join(directory, filename)]), /invalid or unsupported syntax/);
  }
});

test('C# retry keeps candidates exposed by earlier conditional writes', nativeOnly, async (context) => {
  const source = `class Probe {
void Run() { first?.Name = name; if (ok) second?.Value = value; third?.Value = value; }
}`;
  const directory = fixture(context, { 'Probe.cs': source });
  const report = await checkPolyglot([directory]);
  assert.equal(report.scannedFiles, 1);
  assert.equal(report.skippedFiles, 0);
  assert.deepEqual(report.findings, []);
  assert.equal(fs.readFileSync(path.join(directory, 'Probe.cs'), 'utf8'), source);
});

test(
  'polyglot keeps findings and source positions around Java varargs annotations and C# conditional writes',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Read.java': samples['Read.java']
        .replace(
          'class Read',
          '@java.lang.annotation.Target(java.lang.annotation.ElementType.TYPE_USE) @interface Nullable {} class Read',
        )
        .replace('String[] values', 'String @Nullable ... values'),
      'Read.cs': samples['Read.cs'].replace('cached.IsMatch(value);', 'this?.Sink = value; cached.IsMatch(value);'),
    });
    const report = await checkPolyglot([directory]);
    assert.equal(report.scannedFiles, 2);
    assert.deepEqual(
      report.findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
      [
        ['csharp-fixed-regex-in-loop', 6, 13],
        ['java-fixed-regex-in-loop', 6, 13],
      ],
    );
    const java = path.join(directory, 'Read.java');
    const original = fs.readFileSync(java, 'utf8');
    assert.match(original, /String @Nullable \.\.\. values/);
    for (const malformed of ['org..Nullable', 'class']) {
      fs.writeFileSync(java, original.replace('@Nullable', '@' + malformed));
      await assert.rejects(checkPolyglot([java]), /Read\.java:.*invalid or unsupported syntax/);
    }
    fs.writeFileSync(java, original.replace('cached.matcher(value);', 'void ???;'));
    await assert.rejects(checkPolyglot([java]), /Read\.java:.*invalid or unsupported syntax/);
    const csharp = path.join(directory, 'Read.cs');
    const conditional = fs.readFileSync(csharp, 'utf8');
    assert.match(conditional, /this\?\.Sink = value/);
    for (const missingValue of ['', '/* missing */']) {
      fs.writeFileSync(csharp, `class Probe { void Run() { target?.Value = ${missingValue}; } }`);
      await assert.rejects(checkPolyglot([csharp]), /Read\.cs:.*invalid or unsupported syntax/);
    }
    fs.writeFileSync(csharp, conditional.replace('cached.IsMatch(value);', 'void ???;'));
    await assert.rejects(checkPolyglot([csharp]), /Read\.cs:.*invalid or unsupported syntax/);
  },
);

test(
  'every source pillar reports incomplete polyglot parses for an explicit file or mixed directory',
  nativeOnly,
  (context) => {
    const directory = fixture(context, { 'broken.py': 'from (', 'clean.py': 'def ok(): return 1\n' });
    for (const pillar of ['perf', 'rel', 'sec']) {
      const scan = (target: string) =>
        spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), pillar, 'polyglot', target, '--json'], {
          cwd: directory,
          encoding: 'utf8',
          windowsHide: true,
        });
      for (const target of ['broken.py', '.']) {
        const result = scan(target);
        assert.equal(result.status, 2, pillar + ' ' + target);
        assert.match(result.stderr, /broken\.py:1:1:.*invalid or unsupported syntax/);
        assert.doesNotMatch(result.stderr, /Unexpected Loadwise error/);
      }
      const clean = scan('clean.py');
      assert.equal(clean.status, 0, clean.stderr);
      assert.deepEqual(JSON.parse(clean.stdout).findings, []);
    }
  },
);

test('explicit polyglot scans report unavailable coverage when the optional scanner is absent', (context) => {
  const directory = fixture(context, {
    'clean.py': 'def ok(): return 1\n',
    'without-scanner.cjs': [
      "const Module = require('node:module');",
      'const resolve = Module._resolveFilename;',
      'Module._resolveFilename = function (request, ...rest) {',
      "  if (request.startsWith('@ast-grep/cli-'))",
      "    throw Object.assign(new Error('Optional scanner omitted'), { code: 'MODULE_NOT_FOUND' });",
      '  return resolve.call(this, request, ...rest);',
      '};',
    ].join('\n'),
  });
  for (const required of ['0', '1']) {
    const helper = spawnSync(
      process.execPath,
      ['--import', './without-scanner.cjs', packagePath('dist/test/shared/optional-ast-grep.js')],
      {
        cwd: directory,
        encoding: 'utf8',
        windowsHide: true,
        env: { ...process.env, LOADWISE_REQUIRE_AST_GREP: required },
      },
    );
    if (required === '0') assert.equal(helper.status, 0, helper.stderr);
    else {
      assert.notEqual(helper.status, 0);
      assert.match(helper.stderr, /npm ci --include=optional/);
    }
  }
  for (const pillar of ['perf', 'rel', 'sec']) {
    const run = spawnSync(
      process.execPath,
      [
        '--import',
        './without-scanner.cjs',
        packagePath('dist/bin/loadwise.js'),
        pillar,
        'polyglot',
        'clean.py',
        '--json',
      ],
      {
        cwd: directory,
        encoding: 'utf8',
        windowsHide: true,
      },
    );
    assert.equal(run.status, 2, run.stderr);
    const report = JSON.parse(run.stdout);
    assert.equal(report.scannedFiles, 0);
    assert.deepEqual(report.findings, []);
    assert.equal(report.skippedFiles.length, 1);
    assert.equal(report.skippedFiles[0].file, 'clean.py');
    assert.match(report.skippedFiles[0].reason, /ast-grep binary is unavailable/);
    assert.match(run.stderr, /npm install --include=optional/);
  }
});

test(
  'polyglot preserves valid findings alongside undecodable files and handles skipped-only directories',
  nativeOnly,
  (context) => {
    const directory = fixture(context, {});
    fs.writeFileSync(
      path.join(directory, 'good.py'),
      'import requests\nasync def fetch(url):\n    requests.get(url)\n',
    );
    fs.writeFileSync(
      path.join(directory, 'legacy.py'),
      Buffer.concat([Buffer.from("# coding: latin-1\nname = 'caf"), Buffer.from([0xe9]), Buffer.from("'\n")]),
    );
    const mixed = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory, '--json'],
      { cwd: directory, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(mixed.status, 2, mixed.stderr);
    const mixedReport = JSON.parse(mixed.stdout);
    assert.equal(mixedReport.scannedFiles, 1);
    assert.equal(mixedReport.findings.length, 1);
    assert.equal(mixedReport.findings[0].ruleId, 'python-sync-requests-in-async');
    assert.equal(mixedReport.skippedFiles.length, 1);
    assert.equal(mixedReport.skippedFiles[0].file, 'legacy.py');

    const overlapping = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory, path.join(directory, 'legacy.py'), '--json'],
      { cwd: directory, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(overlapping.status, 2, overlapping.stderr);
    assert.equal(JSON.parse(overlapping.stdout).skippedFiles.length, 1);

    const text = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory], {
      cwd: directory,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.match(text.stderr, /Note: legacy\.py was skipped \(skipped=invalidUtf8\)\./);

    const skippedOnlyDir = fixture(context, {});
    fs.writeFileSync(
      path.join(skippedOnlyDir, 'legacy.py'),
      Buffer.concat([Buffer.from("# coding: latin-1\nname = 'caf"), Buffer.from([0xe9]), Buffer.from("'\n")]),
    );
    const skippedOnly = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', skippedOnlyDir, '--json'],
      { cwd: skippedOnlyDir, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(skippedOnly.status, 2, skippedOnly.stderr);
    const skippedReport = JSON.parse(skippedOnly.stdout);
    assert.equal(skippedReport.scannedFiles, 0);
    assert.deepEqual(skippedReport.findings, []);
    assert.equal(skippedReport.skippedFiles.length, 1);
    assert.equal(skippedReport.skippedFiles[0].file, 'legacy.py');
  },
);

test(
  'polyglot text output strips terminal control characters from skipped-file notes',
  {
    skip:
      nativeAvailable && process.platform !== 'win32'
        ? false
        : 'needs the native binary and a filesystem allowing control characters in names',
  },
  (context) => {
    const directory = fixture(context, {});
    fs.writeFileSync(
      path.join(directory, 'bad\u001b[2Jname.py'),
      Buffer.concat([Buffer.from("# coding: latin-1\nname = 'caf"), Buffer.from([0xe9]), Buffer.from("'\n")]),
    );
    const run = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', directory], {
      cwd: directory,
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.match(run.stderr, /Note: bad�\[2Jname\.py was skipped/);
    assert.equal(run.stderr.includes('\u001b'), false);
  },
);

test(
  'regression: Java and C# fixed-regex-in-loop catch constant options and ignore dynamic options',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Flags.java': `import java.util.regex.Pattern;
class Flags {
  void scan(String[] values, int dynamicFlags, int[] flagList) {
    for (int regex : flagList) {
      Pattern.compile("abc", regex);
    }
    for (String value : values) {
      Pattern.compile("abc");
      Pattern.compile("abc", Pattern.CASE_INSENSITIVE);
      Pattern.compile("abc", Pattern.CASE_INSENSITIVE | Pattern.MULTILINE);
      Pattern.compile("abc", dynamicFlags);
    }
  }
}
`,
      'Flags.cs': `using System.Text.RegularExpressions;
class Flags {
  void Scan(string[] values, RegexOptions dynamicOptions, RegexOptions[] optionList) {
    foreach (var RegexOptions in optionList) {
      new Regex("abc", RegexOptions);
    }
    foreach (var value in values) {
      new Regex("abc");
      new Regex("abc", RegexOptions.IgnoreCase);
      new Regex("abc", RegexOptions.IgnoreCase | RegexOptions.Multiline);
      new Regex("abc", dynamicOptions);
      new Regex($"^{value}$", RegexOptions.IgnoreCase);
    }
  }
}
`,
    });
    const report = await checkPolyglot([directory]);
    assert.deepEqual(
      report.findings.map(({ ruleId, line }) => [ruleId, line]),
      [
        ['csharp-fixed-regex-in-loop', 8],
        ['csharp-fixed-regex-in-loop', 9],
        ['csharp-fixed-regex-in-loop', 10],
        ['java-fixed-regex-in-loop', 8],
        ['java-fixed-regex-in-loop', 9],
        ['java-fixed-regex-in-loop', 10],
      ],
    );
  },
);

test(
  'polyglot keeps real sources in a subdirectory when an ignore glob matches only underscore names',
  nativeOnly,
  (context) => {
    const root = fixture(context, {});
    const project = path.join(root, 'project');
    fs.mkdirSync(path.join(project, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(project, 'src', 'app.py'),
      'def grow(items):\n    values = []\n    for item in items:\n        values = values + [item]\n    return values\n',
    );
    fs.writeFileSync(path.join(project, 'src', '_skip.py'), 'from (\n');
    const config = path.join(project, 'loadwise.config.json');
    fs.writeFileSync(config, JSON.stringify({ ...optIn, ignore: ['**/_*'] }));
    const run = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--loadwise-config', config, '--json'],
      { cwd: project, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(run.status, 1, run.stderr);
    assert.equal(JSON.parse(run.stdout).scannedFiles, 1);
  },
);

test('polyglot excludes configured ignore globs before parsing across perf, rel, and sec', nativeOnly, (context) => {
  const root = fixture(context, {});
  const project = path.join(root, 'project');
  const externalConfigDir = path.join(root, 'shared-config');
  fs.mkdirSync(path.join(project, 'generated', 'nested'), { recursive: true });
  fs.mkdirSync(externalConfigDir, { recursive: true });
  fs.writeFileSync(
    path.join(project, 'app.py'),
    'def grow(items):\n    values = []\n    for item in items:\n        values = values + [item]\n    return values\n',
  );
  fs.writeFileSync(path.join(project, 'generated', 'nested', 'unfinished.py'), 'from (\n');
  const localConfig = path.join(project, 'loadwise.config.json');
  fs.writeFileSync(localConfig, JSON.stringify({ ...optIn, ignore: ['generated/**'] }));

  for (const pillar of ['perf', 'rel', 'sec']) {
    const run = spawnSync(
      process.execPath,
      [packagePath('dist/bin/loadwise.js'), pillar, 'polyglot', '.', '--loadwise-config', localConfig, '--json'],
      { cwd: project, encoding: 'utf8', windowsHide: true },
    );
    assert.equal(run.status, pillar === 'perf' ? 1 : 0, `${pillar}: ${run.stderr}`);
    const report = JSON.parse(run.stdout);
    assert.equal(report.scannedFiles, 1, pillar);
    if (pillar === 'perf') {
      assert.equal(report.findings[0].ruleId, 'python-copy-growing-list');
    }
  }

  const externalConfig = path.join(externalConfigDir, 'loadwise.config.json');
  fs.writeFileSync(externalConfig, JSON.stringify({ ...optIn, ignore: ['../project/generated/**'] }));
  const externalRun = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--loadwise-config', externalConfig, '--json'],
    { cwd: project, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(externalRun.status, 1, externalRun.stderr);
  assert.equal(JSON.parse(externalRun.stdout).scannedFiles, 1);

  fs.rmSync(localConfig);
  const unignored = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--json'],
    { cwd: project, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(unignored.status, 2);
});

test('standalone polyglot accepts reported rule IDs in project policy and file overrides', nativeOnly, (context) => {
  const source = `import re

def collect(items):
    values = []
    for item in items:
        values = values + [item]
        re.compile("item").search(item)
    return values
`;
  const copyRule = 'python-copy-growing-list';
  const regexRule = 'python-fixed-regex-in-loop';
  const configFile = 'loadwise.config.json';
  const config = {
    // The opt-in shows the rules hidden by default at their normal level.
    ...optIn,
    rules: { ...optIn.rules, [copyRule]: 'off' },
    overrides: [{ files: ['strict.py'], rules: { [copyRule]: 'warn' } }],
  };
  const root = fixture(context, { 'ordinary.py': source, 'strict.py': source, [configFile]: JSON.stringify(config) });
  const run = () =>
    spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--json'], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
    });
  const report = run();
  assert.equal(report.status, 1, report.stderr);
  const findings: { file: string; ruleId: string; level?: string }[] = JSON.parse(report.stdout).findings;
  assert.deepEqual(findings.map(({ file, ruleId, level }) => [file, ruleId, level]).sort(), [
    ['ordinary.py', regexRule, undefined],
    ['strict.py', copyRule, 'warn'],
    ['strict.py', regexRule, undefined],
  ]);
  fs.writeFileSync(path.join(root, configFile), JSON.stringify({ rules: { 'python-unknown-rule': 'off' } }));
  const invalid = run();
  assert.equal(invalid.status, 2, invalid.stderr);
  assert.match(invalid.stderr, /unknown rule id "python-unknown-rule"/);
});

test('polyglot applies ignore globs when the project is reached through a symlinked root', nativeOnly, (context) => {
  const root = fixture(context, {});
  const realProject = path.join(root, 'real-project');
  const linkedProject = path.join(root, 'linked-project');
  fs.mkdirSync(path.join(realProject, 'generated'), { recursive: true });
  fs.writeFileSync(path.join(realProject, 'app.py'), 'def grow(items):\n    return items\n');
  fs.writeFileSync(path.join(realProject, 'generated', 'unfinished.py'), 'from (\n');
  try {
    fs.symlinkSync(realProject, linkedProject, 'dir');
  } catch (error) {
    if (error instanceof Error && 'code' in error && error.code === 'EPERM')
      return context.skip('symlink creation is not permitted');
    throw error;
  }
  const config = path.join(linkedProject, 'loadwise.config.json');
  fs.writeFileSync(config, JSON.stringify({ ignore: ['generated/**'] }));
  const run = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', '.', '--loadwise-config', config, '--json'],
    { cwd: realProject, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(run.status, 0, run.stderr);
  assert.equal(JSON.parse(run.stdout).scannedFiles, 1);
});

test(
  'Go loop concatenation distinguishes direct string operands from numeric computations',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'loop.go': `package p
func scan(counts map[string]int, prefix string) {
  var total int
  var result string
  for {
    total = total + len("k")
    counts["k"] = counts["k"] + 1
    result = result + "next"
    result += "next"
    prefix = prefix + \`next\`
    prefix += "next"
  }
}`,
    });
    const result = await checkPolyglot([directory]);
    const actual = result.findings
      .filter(({ ruleId }) => ruleId === 'go-string-concat-in-loop')
      .map(({ ruleId, line }) => `${ruleId}:${line}`)
      .sort();
    assert.deepEqual(actual, [
      'go-string-concat-in-loop:10',
      'go-string-concat-in-loop:11',
      'go-string-concat-in-loop:8',
      'go-string-concat-in-loop:9',
    ]);
  },
);

test(
  'polyglot batches large ignored directories without ENAMETOOLONG and skips zero-arg Go Query()',
  nativeOnly,
  async (context) => {
    const longFiles: Record<string, string> = {};
    // Exceed the platform's command-line budget even when most entries are excluded.
    const fileCount = process.platform === 'win32' ? 400 : 1_600;
    for (let i = 0; i < fileCount; i++) {
      longFiles[`long_service_module_number_${String(i).padStart(4, '0')}_handler_implementation_file.py`] =
        i === 0 ? 'def skip_me():\n    pass\n' : `def fn_${i}():\n    return ${i}\n`;
    }
    const dir = fixture(context, longFiles);
    const res = await checkPolyglot([dir], 'performance', (_root, file) => file.includes('0000_handler'));
    assert.equal(res.scannedFiles, fileCount - 1);
    const names = Object.keys(longFiles);
    const kept = new Set(names.filter((_, index) => index % 20 === 0));
    fs.writeFileSync(path.join(dir, '.ignore'), names[0] + '\n');
    fs.writeFileSync(path.join(dir, names[0]), 'def broken(:');
    const filtered = await checkPolyglot([dir], 'performance', (_root, file) => !kept.has(path.basename(file)));
    assert.equal(filtered.scannedFiles, kept.size - 1);
    assert.equal(filtered.skippedFiles, 0);

    const goDir = fixture(context, {
      'handlers.go': `package p
func urls(reqs []*http.Request, db *sql.DB) int {
  total := 0
  for _, r := range reqs {
    q := r.URL.Query()
    total += len(q)
    _ = db.Query("select 1")
  }
  return total
}`,
    });
    const goRes = await checkPolyglot([goDir]);
    const sqlFindings = goRes.findings.filter(({ ruleId }) => ruleId === 'go-sql-query-in-loop');
    assert.deepEqual(
      sqlFindings.map(({ line }) => line),
      [7],
    );
  },
);
