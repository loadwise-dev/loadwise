import assert from 'node:assert/strict';
import test from 'node:test';
import { tempProject } from '../../shared/temp-project.js';
import { scanDirectory } from '../cli/scan-project.js';

const clientImport = "import { PrismaClient } from '@prisma/client';\nconst prisma = new PrismaClient();\n";

test('ungenerated Prisma client: schema.prisma confirms model names when it exists', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['index.ts'] }),
    'prisma/schema.prisma': 'model User {\n  id String @id\n}\n',
    'index.ts': `${clientImport}export async function load(ids: string[]) {
  for (const id of ids) {
    await prisma.user.findUnique({ where: { id } });
    await prisma.ghost.findUnique({ where: { id } });
  }
}
`,
  });
  const lines = scanDirectory(directory)
    .filter((finding) => finding.ruleId === 'prisma-query-in-loop')
    .map((finding) => finding.line);
  assert.deepEqual(lines, [5]);
});

test('a schema without models does not make an unlisted delegate a model', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': JSON.stringify({ include: ['index.ts'] }),
    'prisma/schema.prisma': 'datasource db {\n  provider = "postgresql"\n  url = env("DATABASE_URL")\n}\n',
    'index.ts': `${clientImport}export async function load(ids: string[]) {
  for (const id of ids) {
    await prisma.ghost.findUnique({ where: { id } });
  }
}
`,
  });
  const lines = scanDirectory(directory)
    .filter((finding) => finding.ruleId === 'prisma-query-in-loop')
    .map((finding) => finding.line);
  assert.deepEqual(lines, []);
});
