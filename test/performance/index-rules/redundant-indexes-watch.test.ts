import assert from 'node:assert/strict';
import test from 'node:test';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import type { SourceFile } from 'typescript';
import { withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { drizzle as drizzleStubs } from '../fixtures/schema/orm-stubs.js';
import { projectFiles } from '../index-rules-fixtures.js';
import { findSourceFile } from '../../types/source-files.js';

const onNativeEngine = process.env.PERF_CHECK_TEST_NATIVE === '1';

function redundantLines(findings: Finding[]) {
  return findings.filter((finding) => finding.ruleId === 'index-redundant-prefix').map(({ line }) => line);
}

// `perf --watch` keeps the SourceFile of an unchanged file, and the schema readers cache their
// tables on its nodes, so every refresh analyses the same nodes again.
test(
  'a redundant index is reported again when the same source file is analysed again',
  { skip: onNativeEngine },
  () => {
    const source = `import { pgTable, uuid, text, index } from 'drizzle-orm/pg-core';
export const orders = pgTable('orders', { tenantId: uuid(), status: text() }, (table) => [
  index('a_idx').on(table.tenantId),
  index('ab_idx').on(table.tenantId, table.status),
]);
`;
    const passes = withProgram(source, drizzleStubs, (program: ProgramAdapter, sourceFile: SourceFile) => [
      redundantLines(analyzeFile(program, sourceFile)),
      redundantLines(analyzeFile(program, sourceFile)),
    ]);
    assert.deepEqual(passes, [[3], [3]]);
  },
);

test('an index inherited from a base class is reported again on the next analysis', { skip: onNativeEngine }, () => {
  const base = `import { Column, Index, PrimaryGeneratedColumn } from 'typeorm';
export abstract class TenantBaseEntity {
  @PrimaryGeneratedColumn('uuid')
  id!: string;

  @Index()
  @Column()
  schoolId!: string;
}
`;
  const entities = `import { Column, Entity, Index } from 'typeorm';
import { TenantBaseEntity } from './base.entity';
@Entity('years')
@Index(['schoolId', 'status'])
export class AcademicYear extends TenantBaseEntity {
  @Column()
  status!: string;
}
`;
  const files = projectFiles('typeorm', { 'src/base.entity.ts': base, 'src/entities.ts': entities });
  const passes = withProgram('', files, (program: ProgramAdapter) => {
    const baseFile = findSourceFile(program, (file) => file.fileName.endsWith('src/base.entity.ts'));
    return [redundantLines(analyzeFile(program, baseFile)), redundantLines(analyzeFile(program, baseFile))];
  });
  assert.deepEqual(passes, [[8], [8]]);
});
