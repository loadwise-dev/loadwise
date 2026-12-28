import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { checkSecurityPolyglot, javaDesModeEvidenceRule } from '../../lib/security/polyglot.js';
import { runSecurityPolyglot } from '../../lib/security/polyglot-command.js';
import { resolveAstGrepBinary, scanPolyglot } from '../../lib/performance/polyglot.js';
import { loadSettings } from '../../lib/shared/config.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { reviewFirstOptInConfig, withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const nativeOnly = { skip: !(await resolveAstGrepBinary()) && 'optional ast-grep binary is absent' };

test(
  'a wildcard JCA import resolves Cipher unless an explicit import takes precedence',
  nativeOnly,
  async (context) => {
    const root = optedInProject(context, {
      'Imported.java': `import javax.crypto.*;
class Imported {
  void read() throws Exception {
    Cipher selected = Cipher.getInstance("DES");
    selected.init(Cipher.DECRYPT_MODE, key);
  }
}
`,
      'Local.java': `import javax.crypto.*;
import vendor.Cipher;
class Local {
  void read() throws Exception { Cipher.getInstance("DES"); }
}
`,
    });
    const result = await checkSecurityPolyglot([root]);
    assert.deepEqual(
      result.findings.map(({ file, contextualReason }) => [path.basename(file), Boolean(contextualReason)]),
      [['Imported.java', true]],
    );
  },
);

test(
  'Java DES mode evidence survives unrelated work but stops at a new binding or prior use',
  nativeOnly,
  async (context) => {
    const root = optedInProject(context, {
      'DelayedMode.java': `import javax.crypto.Cipher;
class DelayedMode {
  void read() throws Exception {
    Cipher same = Cipher.getInstance("DES");
    var key = loadKey();
    same.init(Cipher.DECRYPT_MODE, key);
    Cipher replaced = Cipher.getInstance("DES");
    replaced = Cipher.getInstance("AES");
    replaced.init(Cipher.DECRYPT_MODE, key);
    Cipher used = Cipher.getInstance("DES");
    process(used);
    used.init(Cipher.DECRYPT_MODE, key);
  }
}
`,
    });
    const report = await checkSecurityPolyglot([root]);
    const findings = report.findings.filter(({ ruleId }) => ruleId === 'java-des-cipher');
    assert.deepEqual(
      findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
      [
        [4, true],
        [7, false],
        [10, false],
      ],
    );
  },
);

test(
  'Java DES review requires a JCA Cipher factory and distinguishes a known encryption mode',
  nativeOnly,
  async (context) => {
    const root = optedInProject(context, {
      'CipherUse.java': [
        'import javax.crypto.Cipher;',
        'import java.util.zip.CRC32;',
        'class CipherUse {',
        '  void migrate() throws Exception {',
        '    Cipher old = (Cipher.getInstance("DES/CBC/PKCS5Padding"));',
        '    old.init(Cipher.DECRYPT_MODE, key);',
        '    Cipher next = javax.crypto.Cipher.getInstance("DES");',
        '    next.init(Cipher.ENCRYPT_MODE, key);',
        '    Cipher strong = Cipher.getInstance("AES/GCM/NoPadding");',
        '    CRC32 checksum = new CRC32();',
        '    String label = "DES";',
        '    Cipher selected = select(Cipher.getInstance("DES"));',
        '    selected.init(Cipher.DECRYPT_MODE, key);',
        '    String transformation = "DES";',
        '    Cipher.getInstance(transformation);',
        '    Cipher assigned;',
        '    assigned = Cipher.getInstance("DES");',
        '    assigned.init(Cipher.ENCRYPT_MODE, key);',
        '  }',
        '  Cipher select(Cipher ignored) throws Exception { return Cipher.getInstance("AES/GCM/NoPadding"); }',
        '}',
      ].join('\n'),
      'Lookalike.java':
        'class Cipher { static void getInstance(String spec) {} void use() { Cipher.getInstance("DES"); } }',
    });
    const result = await checkSecurityPolyglot([root]);
    const selected = result.findings.filter(({ ruleId }) => ruleId === 'java-des-cipher');
    assert.deepEqual(
      selected.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
      [
        [5, true],
        [7, false],
        [12, false],
        [17, false],
      ],
    );
    assert.match(selected[0]?.contextualReason ?? '', /initializes this cipher for decryption/i);
    assert.match(selected[2]?.message ?? '', /operation mode is not visible/i);
    assert.match(selected[3]?.message ?? '', /operation mode is not visible/i);
  },
);

test(
  'Java DES review keeps qualified package and imported type bindings distinct from shadows',
  nativeOnly,
  async (context) => {
    const root = optedInProject(context, {
      'Qualified.java': [
        'class Qualified {',
        '  void parameter(Services javax) { javax.crypto.Cipher.getInstance("DES"); }',
        '  void local() { Services javax = services(); javax.crypto.Cipher.getInstance("DES"); }',
        '  void real() throws Exception { javax.crypto.Cipher.getInstance("DES"); }',
        '}',
        'class FieldShadow {',
        '  Services javax;',
        '  void field() { javax.crypto.Cipher.getInstance("DES"); }',
        '}',
      ].join('\n'),
      'EnumShadow.java': [
        'import javax.crypto.Cipher;',
        'class EnumShadow {',
        '  enum Cipher { SAMPLE; static void getInstance(String name) {} }',
        '  void use() { Cipher.getInstance("DES"); }',
        '}',
      ].join('\n'),
      'RecordShadow.java': [
        'import javax.crypto.Cipher;',
        'class RecordShadow {',
        '  record Cipher(String spec) { static void getInstance(String name) {} }',
        '  void use() { Cipher.getInstance("DES"); }',
        '}',
      ].join('\n'),
      'CatchShadow.java': [
        'import javax.crypto.Cipher;',
        'class CatchShadow {',
        '  static class FactoryFailure extends RuntimeException { Object getInstance(String name) { return name; } }',
        '  void use() throws Exception {',
        '    try { throw new FactoryFailure(); }',
        '    catch (FactoryFailure Cipher) { if (ready()) Cipher.getInstance("DES"); }',
        '    catch (RuntimeException other) { Cipher.getInstance("DES"); }',
        '  }',
        '  void otherMethod() throws Exception { Cipher.getInstance("DES"); }',
        '}',
      ].join('\n'),
      'LoopShadow.java': [
        'import javax.crypto.Cipher;',
        'class LoopShadow {',
        '  static class Factory { void getInstance(String name) {} }',
        '  void use(Factory[] factories) throws Exception {',
        '    for (Factory Cipher : factoriesFor(Cipher.getInstance("DES"))) {',
        '      if (ready()) Cipher.getInstance("DES");',
        '    }',
        '    Cipher.getInstance("DES");',
        '  }',
        '}',
      ].join('\n'),
      'ModeShadow.java': [
        'import javax.crypto.Cipher;',
        'class ModeShadow {',
        '  void use(Services javax) throws Exception {',
        '    Cipher selected = Cipher.getInstance("DES");',
        '    selected.init(javax.crypto.Cipher.ENCRYPT_MODE, key);',
        '  }',
        '}',
      ].join('\n'),
      'RecordModeShadow.java': [
        'import javax.crypto.Cipher;',
        'class RecordModeShadow {',
        '  record Cipher(String spec) { static final int ENCRYPT_MODE = 7; }',
        '  void use() throws Exception {',
        '    javax.crypto.Cipher selected = javax.crypto.Cipher.getInstance("DES");',
        '    selected.init(Cipher.ENCRYPT_MODE, key);',
        '  }',
        '}',
      ].join('\n'),
      'Varargs.java': [
        '@java.lang.annotation.Target(java.lang.annotation.ElementType.TYPE_USE) @interface Nullable {}',
        'class Varargs {',
        '  void use(String @Nullable ... values) throws Exception {',
        '    javax.crypto.Cipher.getInstance("DES");',
        '  }',
        '}',
      ].join('\n'),
    });
    const report = await checkSecurityPolyglot([root]);
    assert.deepEqual(report.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]).sort(), [
      ['CatchShadow.java', 7, 'java-des-cipher'],
      ['CatchShadow.java', 9, 'java-des-cipher'],
      ['LoopShadow.java', 5, 'java-des-cipher'],
      ['LoopShadow.java', 8, 'java-des-cipher'],
      ['ModeShadow.java', 4, 'java-des-cipher'],
      ['Qualified.java', 4, 'java-des-cipher'],
      ['RecordModeShadow.java', 5, 'java-des-cipher'],
      ['Varargs.java', 4, 'java-des-cipher'],
    ]);
    assert.ok(
      report.findings.every(({ contextualReason, message }) => !contextualReason && message.includes('not visible')),
    );
  },
);

test(
  'the native Java DES mode helper only runs for DES and honors global rule disable',
  nativeOnly,
  async (context) => {
    const root = optedInProject(context, {
      'CipherUse.java': [
        'import javax.crypto.Cipher;',
        '@java.lang.annotation.Target(java.lang.annotation.ElementType.TYPE_USE) @interface Nullable {}',
        'class CipherUse {',
        '  void use(String @Nullable ... values) throws Exception {',
        '    Cipher legacy = Cipher.getInstance("DES");',
        '    legacy.init(Cipher.ENCRYPT_MODE, key);',
        '    Cipher modern = Cipher.getInstance("AES/GCM/NoPadding");',
        '    modern.init(Cipher.ENCRYPT_MODE, key);',
        '    Runtime.getRuntime().exec(command);',
        '  }',
        '}',
      ].join('\n'),
      'loadwise.config.json': JSON.stringify({ rules: { 'java-des-cipher': 'off' } }),
      // The rule is hidden by default, so the default-level config opts in.
      'with-defaults.json': reviewFirstOptInConfig,
      'Plain.java': 'class Plain { void use() throws Exception { javax.crypto.Cipher.getInstance("DES"); } }',
      'with-override.json': JSON.stringify({
        rules: { 'java-des-cipher': 'off' },
        overrides: [{ files: ['CipherUse.java'], rules: { 'java-des-cipher': 'warn' } }],
      }),
    });
    const raw = await scanPolyglot(packagePath('polyglot/security/sgconfig.yml'), [root]);
    assert.deepEqual(
      raw.findings.filter(({ ruleId }) => ruleId === javaDesModeEvidenceRule).map(({ line }) => line),
      [5],
    );
    const disabled = loadSettings({ directory: root });
    const scanOff = await checkSecurityPolyglot([root], disabled.isIgnored, disabled.isRuleOffEverywhere);
    assert.deepEqual(
      scanOff.findings.map(({ ruleId, line }) => [ruleId, line]),
      [['java-runtime-exec', 9]],
    );
    const override = loadSettings({ directory: root, explicit: path.join(root, 'with-override.json') });
    const scanOverride = await checkSecurityPolyglot([root], override.isIgnored, override.isRuleOffEverywhere);
    const enabled = override.apply(scanOverride.findings, process.cwd());
    assert.deepEqual(
      enabled.map(({ ruleId, level }) => [ruleId, level]),
      [
        ['java-des-cipher', 'warn'],
        ['java-runtime-exec', undefined],
      ],
    );
    const logged = context.mock.method(console, 'log', () => {});
    const runPlain = (config: string) =>
      runSecurityPolyglot(['--json', '--loadwise-config', path.join(root, config), path.join(root, 'Plain.java')]);
    assert.equal(await runPlain('with-defaults.json'), 1);
    assert.match(String(logged.mock.calls.at(-1)?.arguments[0]), /The operation mode is not visible here/);
    assert.equal(await runPlain('loadwise.config.json'), 0);
    assert.deepEqual(JSON.parse(String(logged.mock.calls.at(-1)?.arguments[0])).findings, []);
  },
);
