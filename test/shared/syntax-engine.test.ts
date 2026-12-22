import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, test } from 'node:test';
import { resetEngineSession } from '../../lib/performance/engine/engine-session.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { resolveEngineBinary } from '../../lib/shared/system/engine-binary.js';
import { syntaxBatch, syntaxOperation } from '../../lib/shared/system/syntax-engine.js';

const isBuilt = Boolean(resolveEngineBinary({ packageRoot, environment: process.env, cwd: process.cwd() }));
const needsEngine = { skip: !isBuilt && 'no Go engine binary' };
const project = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-syntax-')));
after(() => {
  resetEngineSession();
  fs.rmSync(project, { recursive: true, force: true });
});

function write(name: string, text: string): string {
  const file = path.join(project, name);
  fs.writeFileSync(file, text);
  return file;
}

test('each operation of a batch gets its own answer in order', needsEngine, () => {
  const answers = syntaxBatch('diagnostics', [
    { file: 'a.ts', text: 'const value = 1;' },
    { file: 'b.ts', text: 'const = ;' },
  ]);
  assert.deepEqual(
    answers.map((answer) => !(answer instanceof Error) && answer.syntax.length > 0),
    [false, true],
  );
});

test('a failing operation reports its error without failing the batch', needsEngine, () => {
  const [failed, combined] = syntaxBatch('combineBindings', [
    // @ts-expect-error -- the engine must answer a rule it does not combine with an error
    { ruleId: 'other', before: '', afters: [] },
    {
      ruleId: 'unused-import',
      before: "import { first, second, third } from 'x';",
      afters: ["import { second, third } from 'x';", "import { first, third } from 'x';"],
    },
  ]);
  assert.ok(failed instanceof Error && /no binding combination/.test(failed.message));
  assert.deepEqual(combined, { after: "import { third } from 'x';" });
});

test('import offsets count UTF-16 code units', needsEngine, () => {
  const text = "// \u{1F600}\nimport { first } from 'x';\n";
  const { textEdits } = syntaxOperation('mergeImports', {
    file: 'a.ts',
    text,
    edits: [{ moduleSpecifier: 'x', named: ['second'] }],
  });
  assert.equal(text.slice(textEdits[0]?.start, textEdits[0]?.end), "import { first } from 'x';");
});

test('types refuses new errors, also in importers of a lost export, across requests of one run', needsEngine, () => {
  write('tsconfig.json', '{"compilerOptions":{"strict":true,"noEmit":true},"include":["*.ts"]}');
  const original = 'export const count: number = 1;\n';
  const library = write('library.ts', original);
  const consumer = write('consumer.ts', "import { count } from './library.js';\nconsole.log(count);\n");
  const trial = (candidate: string) =>
    syntaxOperation('types', {
      directory: project,
      originals: [{ file: library, text: original }],
      candidates: [{ file: library, text: candidate }],
      run: 'test',
    });
  assert.deepEqual(trial('export const count: number = 2;\n'), { refusals: [], unchecked: [] });
  assert.match(trial("export const count: number = 'two';\n").refusals[0]?.diagnostic ?? '', /^TS2322: /);
  const lost = trial('export const total: number = 1;\n').refusals[0]?.diagnostic ?? '';
  assert.ok(lost.startsWith('TS2305: ') && lost.endsWith(consumer.replaceAll('\\', '/')), lost);
});
