import assert from 'node:assert/strict';
import test from 'node:test';
import { tempProject } from '../../shared/temp-project.js';
import { scanDirectory } from '../cli/scan-project.js';

const ruleId = 'orm-unfiltered-write';

const prismaFiles = {
  'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
  updateMany(args: { where?: object; data: object }): Promise<{ count: number }>;
  deleteMany(args?: { where?: object }): Promise<{ count: number }>;
}
export declare class PrismaClient { user: UserDelegate }`,
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
};

test('Prisma without a generated client needs a verified @prisma/client import, not a name and schema', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['index.ts'] }),
    'prisma/schema.prisma': 'model User {\n  id String @id\n}\n',
    'index.ts': `import { PrismaClient } from '@prisma/client';
const client = new PrismaClient();
export async function wipe(prisma: any) {
  await prisma.user.deleteMany({});
  await client.user.deleteMany({});
}
`,
  });
  const lines = scanDirectory(directory, 'rel')
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => finding.line);
  assert.deepEqual(lines, [5]);
});

test('Prisma strictUndefinedChecks does not report explicit undefined where filters', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['src/cleanup.ts'] }),
    'prisma/schema.prisma': `generator client {
  provider = "prisma-client-js"
  previewFeatures = ["strictUndefinedChecks"]
}
model User {
  id Int @id
}`,
    ...prismaFiles,
    'src/cleanup.ts': `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
export async function run() {
  await prisma.user.deleteMany({ where: undefined });
  await prisma.user.deleteMany({});
  await prisma.user.deleteMany();
}`,
  });
  const lines = scanDirectory(directory, 'rel')
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => finding.line);
  assert.deepEqual(lines, [5, 6]);
});
