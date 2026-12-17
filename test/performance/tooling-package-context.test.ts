import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../lib/performance/analyze.js';
import { tempProject } from '../shared/temp-project.js';

const loopSource = `import { PrismaClient } from '@prisma/client';
const prisma = new PrismaClient();
export async function migrate(ids: string[]) {
  for (const id of ids) {
    await prisma.user.update({ where: { id }, data: { plan: 'free' } });
  }
}`;

function contextualReasons(root: string, files: string[], ruleId: string): (string | undefined)[] {
  const absolute = files.map((file) => path.join(root, file));
  const program = ts.createProgram(absolute, { module: ts.ModuleKind.NodeNext, types: [] });
  return absolute.map((file) => {
    const parsed = program.getSourceFile(file);
    assert.ok(parsed);
    const findings = analyzeFile(program, parsed).filter((finding) => finding.ruleId === ruleId);
    assert.equal(findings.length, 1);
    return findings[0].contextualReason;
  });
}

test('a query loop in a workspace package named scripts is operator tooling', (context) => {
  const toolingFile = 'packages/scripts/src/migrate.ts';
  const serviceFile = 'packages/billing/src/migrate.ts';
  const root = tempProject(context, {
    '.git/HEAD': 'ref: refs/heads/main\n',
    'packages/scripts/package.json': '{"name":"scripts"}',
    'packages/billing/package.json': '{"name":"billing"}',
    [toolingFile]: loopSource,
    [serviceFile]: loopSource,
  });
  const [toolingReason, serviceReason] = contextualReasons(root, [toolingFile, serviceFile], 'prisma-query-in-loop');
  assert.match(toolingReason ?? '', /in operator tooling/);
  assert.equal(serviceReason, undefined);
});
