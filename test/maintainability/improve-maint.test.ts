import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { spawnSync } from 'node:child_process';
import type { TestContext } from 'node:test';
import type { Finding, FixChange } from '../../lib/shared/types.js';
import type { FileMap } from '../types/project-files.js';
const cli = path.join(import.meta.dirname, '../../bin/loadwise.js');

function project(context: TestContext, files: FileMap) {
  const directory = tempDirectory(context, 'loadwise-improve-maint-');
  for (const [name, content] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), content);
  }
  return directory;
}

function ruleFindings(directory: string, ruleId: string) {
  const result = spawnSync(process.execPath, [cli, 'maint', '--json', '--include-contextual'], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout).findings.filter((finding: Finding) => finding.ruleId === ruleId);
}

// Points a finding at the first occurrence of `marker` in `file`, the way the scanner reports a
// declaration name.

// The loop below is deep enough that the fix extracts it as `this.processMembers(...)`.
const tallyClass = (heading: readonly string[], signature = '  run(groups: Group[], out: Map<string, string>) {') =>
  [
    ...heading,
    signature,
    '    for (const group of groups) {',
    '      if (group.enabled) {',
    '        for (const member of group.members) {',
    '          if (member.id) {',
    "            out.set(member.id, 'seen');",
    '          }',
    "          out.set('member', member.id);",
    '        }',
    "        out.set('group', 'seen');",
    '      }',
    "      out.set('last', 'seen');",
    '    }',
    '  }',
    '}',
    '',
  ].join('\n');
const groupType = 'type Group = { enabled: boolean; members: { id: string }[] };';

test('extracted method is withheld when an imported base class may define its name', (context) => {
  const directory = project(context, {
    'base.ts': 'export class Base {\n  processMembers() {\n    return 1;\n  }\n}\n',
    'tally.ts': tallyClass(["import { Base } from './base';", groupType, 'export class Tally extends Base {']),
  });
  const [finding] = ruleFindings(directory, 'deep-control-flow');
  assert.ok(finding, 'expected the deep loop to be reported');
  assert.equal(finding.fix, undefined);
});

// A JavaScript file is not type-checked after the rewrite, so only the member check keeps the base
// method intact.
test('extracted method avoids a name a base class declares as a string member', (context) => {
  const base = ['class Base {', "  'processMembers'() {", '    return 1;', '  }', '}'];
  const tally = tallyClass([...base, 'export class Tally extends Base {'], '  run(groups, out) {');
  const directory = project(context, { 'tally.mjs': tally });
  const [finding] = ruleFindings(directory, 'deep-control-flow');
  assert.ok(finding, 'expected the deep loop to be reported');
  const added = (finding.fix?.changes ?? []).map((change: FixChange) => change.after).join('\n');
  assert.doesNotMatch(added, /processMembers/);
});

test('extracted method still applies under a base class whose members are known', (context) => {
  const base = ['class Base {', '  label = 1;', '}'];
  const directory = project(context, {
    'tally.ts': tallyClass([groupType, ...base, 'export class Tally extends Base {']),
  });
  const [finding] = ruleFindings(directory, 'deep-control-flow');
  assert.ok(finding?.fix, 'expected a fix when the base class is in the file');
  assert.match(finding.fix.changes.map((change: FixChange) => change.after).join('\n'), /private processMembers\(/);
});

const enumCycle = {
  'a.ts': "import { Color } from './b';\nexport const red = Color.Red;\nexport const one = 1;\n",
  'b.ts': "import { one } from './a';\nexport const enum Color {\n  Red = 1,\n}\nexport const twice = one * 2;\n",
};

test('dependency-cycle ignores an import of a const enum that TypeScript inlines', (context) => {
  const directory = project(context, { ...enumCycle, 'tsconfig.json': '{ "compilerOptions": { "strict": true } }' });
  assert.deepEqual(ruleFindings(directory, 'dependency-cycle'), []);
});

test('dependency-cycle still reports a const enum import that isolated modules keep', (context) => {
  const variants = [{ isolatedModules: true }, { verbatimModuleSyntax: true }, { preserveValueImports: true }];
  for (const compilerOptions of variants) {
    const directory = project(context, { ...enumCycle, 'tsconfig.json': JSON.stringify({ compilerOptions }) });
    assert.equal(ruleFindings(directory, 'dependency-cycle').length, 1, JSON.stringify(compilerOptions));
  }
});

test('dependency-cycle still reports a regular enum, a mixed import and a re-exported const enum', (context) => {
  const variants = {
    regular: { ...enumCycle, 'b.ts': enumCycle['b.ts'].replace('const enum', 'enum') },
    mixed: {
      ...enumCycle,
      'a.ts':
        "import { Color, twice } from './b';\nexport const red = Color.Red;\nexport const one = 1;\nexport const both = twice;\n",
    },
    reexported: {
      ...enumCycle,
      'a.ts': enumCycle['a.ts'].replace("'./b'", "'./c'"),
      'c.ts': "export { Color } from './b';\n",
    },
  };
  for (const [name, files] of Object.entries(variants)) {
    const directory = project(context, files);
    assert.equal(ruleFindings(directory, 'dependency-cycle').length, 1, name);
  }
});
