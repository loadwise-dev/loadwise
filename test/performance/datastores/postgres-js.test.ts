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

test('postgres.js scalar arrays are bound as values while arrays that may contain fragments stay quiet', () => {
  const source = `import postgres from 'postgres';
    const sql = postgres();
    declare const ids: number[];
    declare const statuses: readonly ('active' | 'pending')[];
    declare const pair: readonly [number, number];
    declare const fragments: ReturnType<typeof sql>[];
    declare const dynamic: number[] | ReturnType<typeof sql>[];
    declare const opaque: unknown[];
    declare const tuple: readonly [ReturnType<typeof sql>, ReturnType<typeof sql>];
    declare const helper: number[] | ReturnType<typeof sql>;
    export async function reads() {
      const byId = (await sql\`select * from users where id = any(\${ids}) order by id\`)[0];
      const count = (await sql\`select id from users where status = any(\${statuses})\`).length;
      const byPair = (await sql\`select * from users where group_id = any(\${pair}) order by id\`)[0];
      const limited = (await sql\`select * from users where group_id = any(\${ids}) limit 1\`)[0];
      const appended = (await sql\`select * from users where status = \${fragments} order by id\`)[0];
      const maybeLimited = (await sql\`select * from users where status = \${dynamic} order by id\`)[0];
      const unknown = (await sql\`select * from users where status = \${opaque} order by id\`)[0];
      const fragmentTuple = (await sql\`select * from users where status = \${tuple} order by id\`)[0];
      const maybeHelper = (await sql\`select * from users where status = \${helper} order by id\`)[0];
      const either = (await sql\`select * from users where id = \${1} or status = \${'active'} order by id\`)[0];
      const bounded = (await sql\`select * from users where id = \${1} or status = \${'active'} limit 1\`)[0];
    }`;
  assert.deepEqual(
    lint(source, postgresFiles)
      .filter((finding: Finding) => finding.ruleId.startsWith('pg-'))
      .map(({ line, ruleId }) => [line, ruleId]),
    [
      [12, 'pg-first-materialization'],
      [13, 'pg-count-materialization'],
      [14, 'pg-first-materialization'],
      [21, 'pg-first-materialization'],
    ],
  );
});

test('postgres.js recognizes grouped alternate filters and scalar enum arrays without reporting scalar key reads', () => {
  const source = `import postgres from 'postgres';
    const sql = postgres();
    enum Status { Active = 'active', Pending = 'pending' }
    declare const statuses: Status[];
    export async function reads() {
      const [literalKey] = await sql\`select * from users where id = 42 order by id\`;
      const [literalTextKey] = await sql\`select * from users where id = 'this or that' order by id\`;
      const [commentedKey] = await sql\`select * from users where id = \${1} /* or elsewhere */ order by id\`;
      const [literalWithOtherFilter] = await sql\`select * from users where (id = \${1} and name = 'this or that') order by id\`;
      const [either] = await sql\`select * from users where (id = \${1} or active = \${true}) order by id\`;
      const [status] = await sql\`select * from users where status = any(\${statuses}) order by id\`;
      const [boundedByKey] = await sql\`select * from users where (id = \${1} and active = \${true}) order by id\`;
      const [bounded] = await sql\`select * from users where (id = \${1} or active = \${true}) order by id limit 1\`;
    }`;
  assert.deepEqual(
    lint(source, postgresFiles)
      .filter((finding: Finding) => finding.ruleId === 'pg-first-materialization')
      .map(({ line }) => line),
    [10, 11],
  );
});

test('postgres.js distinguishes branded fragment arrays from bound timestamp and branded scalar arrays', () => {
  const source = `import postgres from 'postgres';
    const sql = postgres();
    type Brand = { readonly brand: unique symbol };
    declare const fragments: ReturnType<typeof sql>[] & Brand;
    declare const ids: (number & Brand)[];
    declare const timestamps: Date[];
    declare const shadowedDates: { year: number }[];
    export async function reads() {
      const quiet = (await sql\`select * from users where status = \${fragments} order by id\`)[0];
      const branded = (await sql\`select * from users where id = any(\${ids}) order by id\`)[0];
      const dateExists = (await sql\`select * from users where created_at = any(\${timestamps}) order by id\`)[0];
      const object = (await sql\`select * from users where created_at = any(\${shadowedDates}) order by id\`)[0];
    }`;
  assert.deepEqual(
    lint(source, postgresFiles)
      .filter((finding: Finding) => finding.ruleId === 'pg-first-materialization')
      .map(({ line }) => line),
    [10, 11],
  );
});
