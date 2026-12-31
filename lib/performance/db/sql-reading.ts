// The engine reads all SQL text. A request answers for as many statements as the caller has, and a failure throws, so
// nothing is explained without its verdict.
import { requestEngineScan } from '../../shared/system/engine-scan.js';
import type { ExplainCandidate, ParseErrorInfo } from '../types/pg-statements.js';

export interface PostgresStatement {
  text: string;
  line: number;
  column: number;
  kind: string | null;
  error?: ParseErrorInfo;
  candidate?: ExplainCandidate;
}

export interface MysqlCheck {
  select: boolean;
  /** Why the statement may not be explained, or ''. */
  refusal: string;
}

export interface MysqlQuery extends MysqlCheck {
  text: string;
  line: number;
  column: number;
}

export interface SqliteStatement {
  text: string;
  line: number;
  column: number;
  select: boolean;
  filteredTable?: string;
}

// Verdicts already answered in this run, by exact statement text.
const postgresCandidates = new Map<string, ExplainCandidate>();
const mysqlChecks = new Map<string, MysqlCheck>();

function ask<Result>(operation: string, payload: object): Result {
  const answer = requestEngineScan<Result>('evidence', operation, { operation, ...payload }, 'session');
  if ('error' in answer) throw new TypeError(answer.error);
  return answer.result;
}

function prepare<Verdict>(engine: 'postgres' | 'mysql', verdicts: Map<string, Verdict>, statements: readonly string[]) {
  const unknown = [...new Set(statements)].filter((sql) => !verdicts.has(sql));
  if (!unknown.length) return;
  const answers = ask<Verdict[]>('explainChecks', { engine, statements: unknown });
  for (const [position, sql] of unknown.entries()) verdicts.set(sql, answers[position]);
}

function verdictOf<Verdict>(engine: 'postgres' | 'mysql', verdicts: Map<string, Verdict>, sql: string): Verdict {
  prepare(engine, verdicts, [sql]);
  const verdict = verdicts.get(sql);
  if (verdict === undefined) throw new TypeError('The engine did not answer for a statement.');
  return verdict;
}

/** Ask about every statement that is going to be explained in one request. */
export function preparePostgresChecks(statements: readonly string[]): void {
  prepare('postgres', postgresCandidates, statements);
}

export function prepareMysqlChecks(statements: readonly string[]): void {
  prepare('mysql', mysqlChecks, statements);
}

export function postgresCandidate(sql: string): ExplainCandidate {
  return verdictOf('postgres', postgresCandidates, sql);
}

export function mysqlCheck(sql: string): MysqlCheck {
  return verdictOf('mysql', mysqlChecks, sql);
}

export function postgresStatements(script: string): PostgresStatement[] {
  const statements = ask<PostgresStatement[]>('postgresStatements', { sql: script });
  for (const { text, candidate } of statements) if (candidate) postgresCandidates.set(text, candidate);
  return statements;
}

export function mysqlQueries(script: string): MysqlQuery[] {
  const queries = ask<MysqlQuery[]>('mysqlQueries', { sql: script });
  for (const { text, select, refusal } of queries) if (select) mysqlChecks.set(text, { select, refusal });
  return queries;
}

export function sqliteStatements(script: string): SqliteStatement[] {
  return ask('sqliteStatements', { sql: script });
}
