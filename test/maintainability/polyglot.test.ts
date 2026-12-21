import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { analyzePolyglot } from '../../lib/maintainability/polyglot.js';
import { CliUsageError, isExpectedCliError } from '../../lib/shared/system/sentry.js';
import type { Finding } from '../../lib/shared/types.js';
import { relatedFilesOf, type CliJsonReport } from '../types/polyglot-report.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';

function fixture(context: TestContext) {
  const root = tempDirectory(context, 'maintainability-polyglot-');
  const files: string[] = [];
  return {
    root,
    files,
    write(name: string, source: string) {
      fs.writeFileSync(path.join(root, name), source);
      files.push(name);
    },
  };
}

const braced = (prefix: string, decision: string, work: string, suffix: string) => (depth: number) =>
  [prefix, ...Array(depth).fill(decision + ' {'), work, ...Array(depth).fill('}'), suffix].join('\n');

test(
  'Python reports production debugger stops and excludes shadows and development entrypoints',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    write('service.py', 'import pdb\n\ndef serve():\n    breakpoint()\n    pdb.set_trace()\n');
    write('shadow.py', 'import pdb\ndef simulate(pdb, breakpoint):\n    breakpoint()\n    pdb.set_trace()\n');
    write('nested.py', 'def init():\n    import pdb\ndef serve():\n    pdb.set_trace()\n');
    write('hooks.py', 'def breakpoint():\n    return None\n');
    write('hooked.py', 'from hooks import *\nimport pdb\n\ndef serve():\n    breakpoint()\n    pdb.set_trace()\n');
    write('test_service.py', 'breakpoint()\n');
    fs.mkdirSync(path.join(root, 'test_services'));
    write('test_services/api.py', 'breakpoint()\n');
    write('test_services/test_api.py', 'breakpoint()\n');
    write('cli.py', 'if __name__ == "__main__":\n    breakpoint()\n');
    const { findings } = await analyzePolyglot({ root, files });
    assert.deepEqual(
      findings
        .filter(({ ruleId }) => ruleId === 'python-interactive-debugger')
        .map(({ file, line }) => `${file}:${line}`)
        .sort(),
      ['hooked.py:6', 'service.py:4', 'service.py:5', 'test_services/api.py:1'],
    );
  },
);

test('Python debugger imports respect function boundaries and attribute names', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write(
    'service.py',
    `def inspect():
    import pdb
    pdb.set_trace()
    render(breakpoint=theme.breakpoint)
    breakpoint()
def direct():
    from pdb import set_trace
    set_trace()
def unrelated():
    set_trace()
    pdb.set_trace()
`,
  );
  const { findings } = await analyzePolyglot({ root, files });
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'python-interactive-debugger').map(({ line }) => line),
    [3, 5, 8],
  );
});

test(
  'oversized Go scans retain findings at the end of the file and reject partial matches on syntax errors',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    // ast-grep skips a file only when both its byte count and line count exceed its limits.
    const lines = 201_000;
    const prefix = 'package demo\n' + '// generated filler\n'.repeat(lines);
    const nested = braced('func inspect() {', 'if true', 'return', '}')(4);
    write('clean.go', prefix);
    write('large.go', prefix + nested);
    write('broken.go', prefix + nested + '\nfunc broken( {');
    const { findings, unparsable } = await analyzePolyglot({ root, files });
    assert.deepEqual(
      findings.map(({ file, ruleId, line }) => [file, ruleId, line]),
      [['large.go', 'deep-control-flow', lines + 6]],
    );
    assert.deepEqual(
      unparsable.map(({ file }) => file),
      ['broken.go'],
    );
    assert.match(unparsable[0].parseError, /invalid or unsupported syntax/);
  },
);

test(
  'Go retries retain wide signatures despite inspection output and discard capped results',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    const filler = '// generated filler\n'.repeat(201_000);
    // JSON would repeat the entire signature for each parameter before writing stdout.
    const parameters = Array.from({ length: 1_000 }, (_, index) => 'p' + index).join(',');
    const signature = 'package demo\nfunc inspect(' + parameters + ' int) {}\n';
    write('wide.go', signature + filler);
    // Each use of new is a grammar candidate. A truncated run must discard the earlier finding.
    write('capped.go', signature + 'var _ = new(int)\n'.repeat(66_000) + filler);
    const hugeList = Array.from({ length: 20_000 }, (_, index) => 'p' + index).join(',');
    write('extreme.go', 'package demo\nfunc inspect(' + hugeList + ' int) {}\n' + filler);
    const { findings, unparsable } = await analyzePolyglot({ root, files });
    assert.deepEqual(
      findings.map(({ file, ruleId }) => [file, ruleId]),
      [['wide.go', 'long-parameter-list']],
    );
    assert.match(findings[0].message, /1000 parameters/);
    assert.deepEqual(unparsable.map(({ file }) => file).sort(), ['capped.go', 'extreme.go']);
  },
);

test('an input path over the parser command limit is an expected CLI error', nativeOnly, async (context) => {
  const { root } = fixture(context);
  const longName = 'a'.repeat(15000) + '.py';
  await assert.rejects(analyzePolyglot({ root, files: [longName] }), (error: unknown) => {
    assert.ok(error instanceof CliUsageError);
    assert.ok(isExpectedCliError(error));
    return true;
  });
});

test('oversized Go retries share a deadline across batches and reset for a new scan', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  let now = 0;
  context.mock.method(performance, 'now', () => now);
  const source = 'package demo\nfunc inspect(value int) {}\n' + '// generated filler\n'.repeat(201_000);
  write('first.go', source);
  // The next oversized file must be handled by a separate parser batch.
  for (let i = 0; i < 399; i++) write('small' + i + '.go', 'package demo\n');
  write('next.go', source);
  const { unparsable } = await analyzePolyglot({
    root,
    files,
    parameterLimit(file) {
      if (file === 'first.go') now += 45_000;
      return 5;
    },
  });
  assert.deepEqual(unparsable, [
    { file: 'next.go', parseError: 'next.go: The file exceeds the Go parser size limit.' },
  ]);
  const fresh = await analyzePolyglot({ root, files: ['next.go'] });
  assert.deepEqual(fresh.unparsable, []);
});

test('maintainability reports the cause when Go exceeds the whole-file retry budget', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write('generated.go', 'package demo\n' + ('//' + 'x'.repeat(128) + '\n').repeat(201_000));
  const { findings, unparsable } = await analyzePolyglot({ root, files });
  assert.deepEqual(findings, []);
  assert.deepEqual(unparsable, [
    { file: 'generated.go', parseError: 'generated.go: The file exceeds the Go parser size limit.' },
  ]);
});

test('Python debugger calls in the alternatives to a script guard still run on import', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write(
    'service.py',
    [
      'if (("__main__") == (__name__)):',
      '    breakpoint()',
      'elif enabled:',
      '    breakpoint()',
      'else:',
      '    breakpoint()',
    ].join('\n'),
  );
  const { findings, unparsable } = await analyzePolyglot({ root, files });
  assert.deepEqual(unparsable, []);
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'python-interactive-debugger').map(({ line }) => line),
    [4, 6],
  );
});

test('Python recognizes equivalent string literals in script guards', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  for (const [file, literal] of [
    ['raw.py', 'r"__main__"'],
    ['triple-single.py', "'''__main__'''"],
    ['triple-double.py', 'R"""__main__"""'],
    ['unicode.py', 'U"__main__"'],
    ['formatted.py', 'rF"__main__"'],
    ['bytes.py', 'b"__main__"'],
  ]) {
    write(file, `if __name__ == ${literal}:\n    breakpoint()\n`);
  }
  write('service.py', 'breakpoint()\n');
  const { findings, unparsable } = await analyzePolyglot({ root, files });
  assert.deepEqual(unparsable, []);
  assert.deepEqual(
    findings
      .filter(({ ruleId }) => ruleId === 'python-interactive-debugger')
      .map(({ file, line }) => `${file}:${line}`)
      .sort(),
    ['bytes.py:2', 'service.py:1'],
  );
});

test(
  'Python distinguishes project-local pdb modules and packages from the standard library',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    for (const directory of ['unshadowed', 'local-module', 'local-package/pdb']) {
      fs.mkdirSync(path.join(root, directory), { recursive: true });
    }
    const source = 'import pdb\npdb.set_trace()\nbreakpoint()\n';
    write('unshadowed/service.py', source);
    write('local-module/service.py', source);
    write('local-package/service.py', source);
    // Local import resolution is relevant even when a shadowing file is outside the selected scan.
    fs.writeFileSync(path.join(root, 'local-module/pdb.py'), 'def set_trace(): return None\n');
    fs.writeFileSync(path.join(root, 'local-package/pdb/__init__.py'), 'def set_trace(): return None\n');
    const { findings, unparsable } = await analyzePolyglot({ root, files });
    assert.deepEqual(unparsable, []);
    assert.deepEqual(
      findings
        .filter(({ ruleId }) => ruleId === 'python-interactive-debugger')
        .map(({ file, line }) => `${file}:${line}`)
        .sort(),
      ['local-module/service.py:3', 'local-package/service.py:3', 'unshadowed/service.py:2', 'unshadowed/service.py:3'],
    );
  },
);

test('oversized Python debugger evidence leaves other scan findings available', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write('crowded.py', 'breakpoint()\n'.repeat(130));
  write('normal.py', 'breakpoint()\n');
  const warning = context.mock.method(process.stderr, 'write', () => true);
  const { findings, unparsable } = await analyzePolyglot({ root, files });
  assert.deepEqual(unparsable, []);
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'python-interactive-debugger').map(({ file }) => file),
    ['normal.py'],
  );
  assert.ok(warning.mock.calls.some(({ arguments: args }) => String(args[0]).includes('per-file limit for 1 file')));
});

test('mixed-case extensions retain debugger and caller-visible parameter checks', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write(
    'service.Py',
    `def run():
    breakpoint()
def injected(a,b,c,d,e,db=Depends(connection)): pass
def keywords(a,b,c,*,d,e,f): pass
@api.route("/")
def handler(a,b,c,d,e,f): pass
def plain(a,b,c,d,e,f): pass
`,
  );
  write('Controller.JAVA', 'class Controller { void read(@RequestParam int a,int b,int c,int d,int e,int f) {} }');
  write('Binding.cS', 'class Binding { void Read([FromQuery] int a,int b,int c,int d,int e,int f) {} }');
  write('bridge.RS', '/* outer /* nested */\nGenerated by a tool\n*/\nfn skip(a:i32,b:i32,c:i32,d:i32,e:i32,f:i32) {}');
  const { findings, unparsable } = await analyzePolyglot({ root, files });
  assert.deepEqual(unparsable, []);
  assert.deepEqual(findings.map(({ file, line, ruleId }) => [file, line, ruleId]).sort(), [
    ['service.Py', 2, 'python-interactive-debugger'],
    ['service.Py', 7, 'long-parameter-list'],
  ]);
});

test('polyglot parameter counts use the caller-visible signature threshold', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write(
    'service.py',
    'def below(a,b,c,d): return 1\ndef equal(a,b,c,d,e): return 2\ndef above(a,b,c,d,e,f): return 3\n',
  );
  write(
    'service.go',
    'package service\nfunc below(a,b,c,d int) {}\nfunc equal(a,b,c,d,e int) {}\nfunc above(a,b,c,d,e,f int) {}\n',
  );
  write(
    'Service.java',
    'class Service {\nvoid below(int a,int b,int c,int d) {}\nvoid equal(int a,int b,int c,int d,int e) {}\nvoid above(int a,int b,int c,int d,int e,int f) {}\n}\n',
  );
  write(
    'Service.cs',
    'class Service {\nvoid Below(int a,int b,int c,int d) {}\nvoid Equal(int a,int b,int c,int d,int e) {}\nvoid Above(int a,int b,int c,int d,int e,int f) {}\n}\n',
  );
  write(
    'service.rs',
    'struct Service; impl Service {\nfn below(&self, a:i32,b:i32,c:i32,d:i32) {}\nfn equal(&self, a:i32,b:i32,c:i32,d:i32,e:i32) {}\nfn typed_equal(self: &Self, a:i32,b:i32,c:i32,d:i32,e:i32) {}\nfn above(&self, a:i32,b:i32,c:i32,d:i32,e:i32,f:(i32,i32)) {}\n}\n',
  );
  write('api.go', '// Code generated from api.yaml; DO NOT EDIT.\npackage service\nfunc skip(a,b,c,d,e,f int) {}\n');
  write(
    'doc_generated.java',
    '/** @generated */\nclass DocGenerated { void skip(int a,int b,int c,int d,int e,int f) {} }\n',
  );
  write(
    'doc_plain.java',
    '/** Ordinary service. */\nclass DocPlain { void report(int a,int b,int c,int d,int e,int f) {} }\n',
  );
  write(
    'nested_comment.rs',
    '/* License /* notice */ */\n// @generated\nfn skip(a:i32,b:i32,c:i32,d:i32,e:i32,f:i32) {}\n',
  );
  write('generated.go', '// Code generated by a tool. DO NOT EDIT.\npackage service\nfunc skip(a,b,c,d,e,f int) {}\n');
  write('Generated.py', '# @generated\ndef skip(a,b,c,d,e,f): return True\n');
  write(
    'Generated.java',
    '// Generated by a tool\nclass Generated { void skip(int a,int b,int c,int d,int e,int f) {} }\n',
  );
  write('Generated.cs', '// <auto-generated>\nclass Generated { void Skip(int a,int b,int c,int d,int e,int f) {} }\n');
  write('generated.rs', '// Generated by a tool\nfn skip(a:i32,b:i32,c:i32,d:i32,e:i32,f:i32) {}\n');
  write(
    'Lead.java',
    '/*\n * Copyright Example\n * @generated\n */\nclass Lead { void skip(int a,int b,int c,int d,int e,int f) {} }\n',
  );
  write('long_header.py', '# license\n'.repeat(250) + '# @generated\ndef skip(a,b,c,d,e,f): return True\n');
  const boundaryHeader = '// ' + 'x'.repeat(2043) + '\n';
  const sixParameterClass = 'class Boundary { void skip(int a,int b,int c,int d,int e,int f) {} }\n';
  write('BoundaryGenerated.java', boundaryHeader + '// @generated\n' + sixParameterClass);
  write('BoundaryPlain.java', boundaryHeader + '// plain\n' + sixParameterClass);
  write('nested_fn.rs', 'fn outer(x: [u8; {\n fn helper(a:u8,b:u8,c:u8,d:u8,e:u8,f:u8) {}\n 1\n}]) {}\n');
  write('Interface.java', 'interface Boundary { void skip(int a,int b,int c,int d,int e,int f); }\n');
  write('Interface.cs', 'interface Boundary { void Skip(int a,int b,int c,int d,int e,int f); }\n');
  write('interface.go', 'package service\ntype Boundary interface { Skip(a,b,c,d,e,f int) }\n');
  write('interface.rs', 'trait Boundary {fn skip(&self, a:i32,b:i32,c:i32,d:i32,e:i32,f:i32);}\n');
  const sixRustParameters = '(a:i32,b:i32,c:i32,d:i32,e:i32,f:i32) {}\n';
  write(
    'ffi.rs',
    [
      'pub extern "C" fn skip_extern' + sixRustParameters,
      'pub unsafe extern "system" fn Java_app_Native_skip' + sixRustParameters,
      '#[no_mangle]\n// exported\npub fn skip_no_mangle' + sixRustParameters,
      '#[unsafe(no_mangle)]\n#[inline]\npub fn skip_unsafe_no_mangle' + sixRustParameters,
      '#[export_name = "skip"]\npub fn skip_export_name' + sixRustParameters,
      '#[inline]\npub fn report' + sixRustParameters,
      '#[no_mangle]\npub fn exported() {}\nstruct Gap;\npub fn after_gap' + sixRustParameters,
    ].join(''),
  );

  const { findings } = await analyzePolyglot({ root, files });
  assert.deepEqual(
    findings
      .filter(({ ruleId }) => ruleId === 'long-parameter-list')
      .map(({ file, line }) => [file, line])
      .sort(),
    [
      ['BoundaryPlain.java', 3],
      ['Service.cs', 4],
      ['Service.java', 4],
      ['doc_plain.java', 2],
      ['ffi.rs', 12],
      ['ffi.rs', 16],
      ['nested_fn.rs', 2],
      ['service.go', 4],
      ['service.py', 3],
      ['service.rs', 5],
    ],
  );
});

test(
  'polyglot parameter counts leave out test files and framework-supplied parameters',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    for (const directory of ['tests', 'pkg']) fs.mkdirSync(path.join(root, directory));
    const sixFixtures = 'def test_checkout(client, db, user, cart, mailer, monkeypatch):\n    assert client\n';
    write('tests/test_checkout.py', sixFixtures);
    write('test_orders.py', sixFixtures);
    write('conftest.py', '@pytest.fixture\ndef order(client, db, user, cart, mailer, monkeypatch):\n    return 1\n');
    write('pkg/service_test.go', 'package pkg\nfunc helper(a,b,c,d,e,f int) {}\n');
    write(
      'api.py',
      [
        '@router.get("/items")',
        'def list_items(q: str = None, skip: int = 0, limit: int = 10, db: Session = Depends(get_db), user: User = Depends(current_user), sort: str = "id"):',
        '    return []',
        '',
        '@click.command()',
        '@click.option("--name")',
        '# a comment between decorator and function',
        'async def cli(a, b, c, d, e, f):',
        '    return 1',
        '',
        '@app.route(',
        '    "/x",',
        ')',
        'def routed(a, b, c, d, e, f):',
        '    return 1',
        '',
        'def current_user(token: str = Depends(scheme), db: Session = Depends(get_db), a=1, b=2, c=3, d=4):',
        '    return 1',
        '',
        'def train(model, data, *, lr=0.1, epochs=10, batch_size=32, seed=0):',
        '    return 1',
        '',
        'def gather(a, b, c, *args, flag=False, **kwargs):',
        '    return 1',
        '',
        'value = compute(',
        '    1,',
        ')',
        'def plain(a, b, c, d, e, f):',
        '    return 1',
      ].join('\n') + '\n',
    );
    write(
      'Controller.java',
      [
        'class Controller {',
        'Object list(@RequestParam String a, @RequestParam String b, @PathVariable long c, @RequestParam int d, @RequestParam int e, @RequestHeader String f) { return null; }',
        'Object mixed(@RequestParam String a, int b, int c, int d, int e, int f, int g) { return null; }',
        'Object check(@Nullable String a, @Valid String b, int c, int d, int e, int f) { return null; }',
        '}',
      ].join('\n') + '\n',
    );
    write(
      'Controller.cs',
      [
        'class Controller {',
        'object List([FromQuery] int a, [FromQuery] int b, [FromQuery] int c, [FromRoute] int d, [FromServices] object e, [FromQuery] int f) { return null; }',
        'object Mixed([FromQuery] int a, int b, int c, int d, int e, int f, int g) { return null; }',
        'object Check([NotNull] string a, int b, int c, int d, int e, int f) { return null; }',
        '}',
      ].join('\n') + '\n',
    );

    const { findings } = await analyzePolyglot({ root, files });
    assert.deepEqual(
      findings
        .filter(({ ruleId }) => ruleId === 'long-parameter-list')
        .map(({ file, line }) => [file, line])
        .sort(),
      [
        ['Controller.cs', 3],
        ['Controller.cs', 4],
        ['Controller.java', 3],
        ['Controller.java', 4],
        ['api.py', 29],
      ],
    );
  },
);

test(
  'a comment before a bare * still marks the Python parameters after it as keyword-only',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    write(
      'train.py',
      [
        'def train(',
        '    # options (with "quotes", brackets [ and a * star)',
        '    *, a, b, c, d, e, f',
        '):',
        '    return 1',
        '',
        'def plain(',
        '    # options',
        '    a, b, c, d, e, f',
        '):',
        '    return 1',
      ].join('\n') + '\n',
    );
    const { findings } = await analyzePolyglot({ root, files });
    assert.deepEqual(
      findings.filter(({ ruleId }) => ruleId === 'long-parameter-list').map(({ file, line }) => [file, line]),
      [['train.py', 7]],
    );
  },
);

test('quoted Python defaults keep the keyword-only separator outside the string', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write(
    'train.py',
    [
      'def train(text="""say "hello""", *, a, b, c, d, e, f): return text',
      "def plain(text='''one ', * marker''', a=1, b=2, c=3, d=4, e=5): return text",
    ].join('\n'),
  );
  const { findings } = await analyzePolyglot({ root, files });
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'long-parameter-list').map(({ line }) => line),
    [2],
  );
});

test('Rust duplicates include substantial functions with implicit returns', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  const body = [
    '    let mut subtotal = count * price;',
    '    if count > 10 {',
    '        subtotal -= discount;',
    '    }',
    '    subtotal',
  ].join('\n');
  const signature = '(count: i32, price: i32, discount: i32) -> i32';
  write('orders.rs', `fn total${signature} {\n${body}\n}\nfn amount${signature} {\n${body}\n}\n`);
  const { findings } = await analyzePolyglot({ root, files });
  assert.equal(findings.filter(({ ruleId }) => ruleId === 'duplicate-implementation').length, 1);
});

test('maintainability applies a config-relative polyglot parameter limit override', nativeOnly, (context) => {
  const { root, write } = fixture(context);
  write('narrow.py', 'def narrow(a, b, c): return 1\n');
  write('wide.py', 'def wide(a, b, c): return 2\n');
  write(
    'loadwise.config.json',
    JSON.stringify({
      rules: { 'long-parameter-list': { level: 'warn', options: { maxParams: 4 } } },
      overrides: [
        {
          files: ['narrow.py'],
          rules: { 'long-parameter-list': { level: 'warn', options: { maxParams: 2 } } },
        },
      ],
    }),
  );
  const run = spawnSync(
    process.execPath,
    [path.join(import.meta.dirname, '../../bin/loadwise.js'), 'maint', '.', '--json'],
    { cwd: root, encoding: 'utf8', windowsHide: true },
  );
  assert.equal(run.status, 0, run.stderr);
  const report: CliJsonReport = JSON.parse(run.stdout);
  assert.deepEqual(
    report.findings?.map(({ file, ruleId }) => [file, ruleId]),
    [['narrow.py', 'long-parameter-list']],
  );
});

test('polyglot compares original C# bodies after retrying conditional assignments', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  const body = `{
    var count = total + 1;
    if (count > limit) {
      owner?.Value = count;
      return count - limit;
    }
    return count;
  }`;
  write('First.cs', `class First { int Run() ${body} }`);
  write('Second.cs', `class Second { int Run() ${body} }`);
  write('Plain.cs', `class Plain { int Run() ${body.replace('owner?.Value', 'owner .Value')} }`);
  const { findings, languageCounts } = await analyzePolyglot({ root, files });
  assert.deepEqual(languageCounts, { 'C#': 3 });
  const duplicates = findings.filter(({ ruleId }) => ruleId === 'duplicate-implementation');
  assert.equal(duplicates.length, 1);
  assert.deepEqual([duplicates[0].file, ...relatedFilesOf(duplicates[0])], ['First.cs', 'Second.cs']);
});

test(
  'a C# assignment with no right-hand side is reported as unparsable, valid conditional assignment is not',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    write('Broken.cs', 'class Probe { void Run() { target?.Value = ; } }\n');
    write('Valid.cs', 'class Probe { object target; void Run() { target?.Value = 1; } }\n');
    const { unparsable } = await analyzePolyglot({ root, files });
    const reported = unparsable.map(({ file, parseError }) => [file, /invalid or unsupported syntax/.test(parseError)]);
    assert.deepEqual(reported, [['Broken.cs', true]]);
  },
);
type DepthSource = (depth: number) => string;

const fixtures: [language: string, extension: string, source: DepthSource][] = [
  [
    'Python',
    '.py',
    (depth: number) =>
      [
        'def f(ok):',
        ...Array.from({ length: depth }, (_, i) => '    '.repeat(i + 1) + 'if ok:'),
        '    '.repeat(depth + 1) + 'pass',
      ].join('\n'),
  ],
  ['Go', '.go', braced('package sample\nfunc test(ok bool) {', 'if ok', 'return', '}')],
  ['Java', '.java', braced('class Sample { void test(boolean ok) {', 'if (ok)', 'return;', '} }')],
  ['C#', '.cs', braced('class Sample { void Test(bool ok) {', 'if (ok)', 'return;', '} }')],
  ['Rust', '.rs', braced('fn test(ok: bool) {', 'if ok', 'return;', '}')],
  ['PHP', '.php', braced('<?php function sample($ok) {', 'if ($ok)', 'return;', '}')],
  [
    'Ruby',
    '.rb',
    (depth: number) =>
      ['def test(ok)', ...Array(depth).fill('if ok'), 'return', ...Array(depth + 1).fill('end')].join('\n'),
  ],
  ['Kotlin', '.kt', braced('fun test(ok: Boolean) {', 'if (ok)', 'return', '}')],
  ['C', '.c', braced('void test(int ok) {', 'if (ok)', 'return;', '}')],
  ['C++', '.cpp', braced('void test(bool ok) {', 'if (ok)', 'return;', '}')],
];

for (const [language, extension, source] of fixtures) {
  test(
    language + ' counts four nested control bodies once and leaves shallower code clean',
    nativeOnly,
    async (context) => {
      const { root, files, write } = fixture(context);
      write('deep sample' + extension, source(6));
      write('shallow' + extension, source(3));
      const { findings, languageCounts } = await analyzePolyglot({ root, files });
      assert.deepEqual(languageCounts, { [language]: 2 });
      assert.deepEqual(
        findings.map((item) => [item.file, item.ruleId, item.line]),
        [[files[0], 'deep-control-flow', language === 'Go' ? 6 : 5]],
      );
    },
  );
}

test(
  'else-if chains, literal source text, and nested callables do not accumulate depth',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    write(
      'Branch.java',
      'class Branch { void f(boolean x) { if (x) {} else if (x) {} else if (x) {} else if (x) {} else if (x) {} } }',
    );
    write('nested.py', 'def f(x):\n if x:\n  if x:\n   if x:\n    def inner(y):\n     if y:\n      pass\n');
    write('text.rs', 'fn main() { let _ = "if a { if b { if c { if d {"; }');
    assert.deepEqual((await analyzePolyglot({ root, files })).findings, []);
  },
);

test('an else suite shares the enclosing decision depth across grammar wrappers', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  write('alternative.py', 'def f(x):\n if x:\n  return\n else:\n  if x:\n   if x:\n    if x:\n     pass\n');
  write(
    'alternative.rb',
    'def f(x)\n if x\n  return\n else\n  if x\n   if x\n    if x\n     return\n    end\n   end\n  end\n end\nend\n',
  );
  write('alternative.php', '<?php function f($x) { if ($x) {} elseif ($x) { if ($x) { if ($x) { if ($x) {} } } } }');
  write('alternative.rs', 'fn f(x: bool) { if x {} else { if x { if x { if x {} } } } }');
  for (const extension of ['c', 'cpp']) {
    write('alternative.' + extension, 'void f(int x) { if (x) {} else { if (x) { if (x) { if (x) {} } } } }');
  }
  const { findings } = await analyzePolyglot({ root, files });
  assert.deepEqual(findings.map((finding) => finding.file).sort(), [...files].sort());
});

test('explicit files are accounted for and unparsable files are returned for skipping', nativeOnly, async (context) => {
  const { root, write } = fixture(context);
  write('empty.py', '');
  assert.deepEqual((await analyzePolyglot({ root, files: ['empty.py', 'empty.py'] })).languageCounts, { Python: 1 });
  write('invalid.py', 'def @@@:\n');
  const { findings, unparsable } = await analyzePolyglot({ root, files: ['invalid.py'] });
  assert.deepEqual(findings, []);
  assert.equal(unparsable.length, 1);
  assert.equal(unparsable[0].file, 'invalid.py');
  assert.match(unparsable[0].parseError, /^invalid\.py:1:\d+ /);
  await assert.rejects(analyzePolyglot({ root, files: ['absent.py'] }), /absent.py/);
});

test('skipped files are listed in input order across languages', nativeOnly, async (context) => {
  const { root, files, write } = fixture(context);
  for (let index = 20; index > 0; index--) {
    write('broken' + index + '.py', 'def @@@:\n'.repeat(index));
    write('clean' + index + '.py', 'pass\n');
    write('broken' + index + '.go', 'package main\n\nfunc broken( {\n\tif {{{\n');
  }
  const { unparsable } = await analyzePolyglot({ root, files });
  assert.deepEqual(
    unparsable.map(({ file }) => file),
    files.filter((file) => file.startsWith('broken')),
  );
});

test(
  'explicit selection supports header extensions, scripts, uppercase names and multiple input batches',
  nativeOnly,
  async (context) => {
    const { root, files, write } = fixture(context);
    function implementation(name: string) {
      return (
        'def ' +
        name +
        '(values):\n' +
        [
          '    total = 0',
          '    for value in values:',
          '        if value > 0:',
          '            total += value * 2',
          '    normalized = total + len(values)',
          '    return normalized',
        ].join('\n') +
        '\n'
      );
    }
    for (let i = 0; i < 401; i++) {
      const source = i === 0 || i === 400 ? implementation('calculate_' + i) : 'pass\n';
      write('job' + i + '.py', source);
    }
    write('MODULE.PY', 'pass\n');
    write('driver.h', 'int read_count(void);\n');
    for (const extension of ['cc', 'cxx', 'hh', 'hpp', 'hxx']) write('decl.' + extension, 'class Job {};\n');
    write('script.kts', 'val enabled = true\n');
    const { findings, languageCounts } = await analyzePolyglot({ root, files });
    assert.equal(findings.length, 1);
    assert.equal(findings[0].ruleId, 'duplicate-implementation');
    assert.deepEqual(languageCounts, { Python: 402, C: 1, 'C++': 5, Kotlin: 1 });
  },
);

test(
  'an unparsable non-JavaScript file is skipped and listed while other findings are reported',
  nativeOnly,
  (context) => {
    const { root, write } = fixture(context);
    write('invalid.py', 'def @@@:\n');
    write('deep.py', 'def f(x):\n if x:\n  if x:\n   if x:\n    if x:\n     if x:\n      if x:\n       pass\n');
    const result = spawnSync(
      process.execPath,
      [path.join(import.meta.dirname, '../../bin/loadwise.js'), 'maint', '--json'],
      {
        cwd: root,
        encoding: 'utf8',
      },
    );
    assert.equal(result.status, 2, result.stderr);
    const report: CliJsonReport = JSON.parse(result.stdout);
    assert.deepEqual(
      report.skippedFiles.map((skipped) => skipped.file),
      ['invalid.py'],
    );
    assert.deepEqual([...new Set(report.findings.map((finding: Finding) => finding.file))], ['deep.py']);
  },
);

test(
  'a Go file the parser cannot verify is skipped and listed while the valid file is reported',
  nativeOnly,
  (context) => {
    const { root, write } = fixture(context);
    write('invalid.go', 'package main\n\nfunc broken( {\n\tif {{{\n');
    write(
      'deep.go',
      'package main\n\nfunc deep(x int) {\n\tif x > 0 {\n\t\tif x > 1 {\n\t\t\tif x > 2 {\n\t\t\t\tif x > 3 {\n\t\t\t\t\tif x > 4 {\n\t\t\t\t\t\tif x > 5 {\n\t\t\t\t\t\t\t_ = x\n\t\t\t\t\t\t}\n\t\t\t\t\t}\n\t\t\t\t}\n\t\t\t}\n\t\t}\n\t}\n}\n',
    );
    const result = spawnSync(
      process.execPath,
      [path.join(import.meta.dirname, '../../bin/loadwise.js'), 'maint', '--json'],
      {
        cwd: root,
        encoding: 'utf8',
      },
    );
    assert.equal(result.status, 2, result.stderr);
    const report: CliJsonReport = JSON.parse(result.stdout);
    assert.deepEqual(
      report.skippedFiles.map((skipped) => skipped.file),
      ['invalid.go'],
    );
    assert.deepEqual([...new Set(report.findings.map((finding: Finding) => finding.file))], ['deep.go']);
  },
);

test('a parser binary that cannot start marks its batch unparsed instead of failing the scan', async (t) => {
  const { scanBatchOrSkip } = await import('../../lib/maintainability/polyglot.js');
  const { createDuplicateIndex } = await import('../../lib/maintainability/polyglot-duplicates.js');
  const root = tempDirectory(t, 'loadwise-missing-parser-');
  const unparsable: { file: string; parseError: string }[] = [];
  await scanBatchOrSkip(
    path.join(root, 'missing', 'ast-grep.exe'),
    { args: ['scan'], language: 'Python', rules: '' },
    {
      root,
      files: ['app.py'],
      findings: [],
      duplicates: createDuplicateIndex(),
      unparsable,
      parameterLimit: () => 5,
      retryLargeGo: async () => undefined,
    },
  );
  assert.equal(unparsable.length, 1);
  assert.equal(unparsable[0].file, 'app.py');
  assert.match(unparsable[0].parseError, /could not start the ast-grep parser .*ENOENT/);
});
