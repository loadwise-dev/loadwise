import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const postgresFiles = {
  'node_modules/postgres/index.d.ts': `export interface Helper { readonly helper: true }
  export interface Sql {
    <T extends readonly any[] = any[]>(template: TemplateStringsArray, ...values: unknown[]): Promise<T>;
    (value: string): Helper;
  }
  export default function postgres(url?: string): Sql;`,
};

test('postgres.js tagged query results get the pg materialization rules', () => {
  const source = `import postgres from 'postgres';
    const sql = postgres();
    declare const other: (template: TemplateStringsArray, ...values: unknown[]) => Promise<any[]>;
    declare const conditions: ReturnType<typeof sql>[];
    export async function reads(org: string, table: string) {
      const count = (await sql\`select id from users where org = \${org}\`).length;
      const first = (await sql\`select * from users where org = \${org} order by created_at\`)[0];
      const [latest] = await sql\`select * from users order by created_at desc\`;
      const [user] = await sql\`select * from users where email = \${org}\`;
      const [byId] = await sql\`select * from users where id = \${org} order by id\`;
      const helper = (await sql\`select * from \${sql(table)}\`)[0];
      const limited = (await sql\`select * from users limit 1\`)[0];
      const active = (await sql\`select id, status from users\`).filter((row) => row.status === 'active');
      const top = (await sql\`select id, score from users\`).sort((a, b) => b.score - a.score).slice(0, 3);
      const typedTop = (await sql<{ id: number; score: number }[]>\`select id, score from users\`).sort((a, b) => b.score - a.score).slice(0, 3);
      const lexical = (await sql<{ scoreText: string }[]>\`select score_text from users\`).sort((a, b) => b.scoreText - a.scoreText).slice(0, 3);
      const fragments = (await sql\`select * from users where \${conditions} order by id\`)[0];
      const unknown = (await other\`select * from users order by id\`)[0];
    }`;
  assert.deepEqual(
    lint(source, postgresFiles)
      .filter((finding: Finding) => finding.ruleId.startsWith('pg-'))
      .map(({ line, ruleId }) => [line, ruleId]),
    [
      [6, 'pg-count-materialization'],
      [7, 'pg-first-materialization'],
      [8, 'pg-first-materialization'],
      [13, 'pg-filter-materialization'],
      // A top-k sort needs numeric operands: `top` is untyped and `lexical` compares text.
      [15, 'pg-top-k-materialization'],
    ],
  );
});
