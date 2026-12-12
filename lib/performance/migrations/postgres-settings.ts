import type { SelectStmt, VariableSetStmt } from '@pgsql/types';
import type { OperationInit } from '../types/migration-operations.js';
import type { PgStatementNode } from '../types/pg-statements.js';

type Settings = Pick<OperationInit, 'lockTimeout' | 'changesSearchPath'>;
type LockTimeout = NonNullable<OperationInit['lockTimeout']>;

const MILLISECONDS_PER_UNIT: Record<string, number> = {
  us: 0.001,
  ms: 1,
  s: 1000,
  min: 60000,
  h: 3600000,
  d: 86400000,
};

const NEXT_SMALLER_UNIT_MS: Record<string, number | undefined> = {
  ms: MILLISECONDS_PER_UNIT.us,
  s: MILLISECONDS_PER_UNIT.ms,
  min: MILLISECONDS_PER_UNIT.s,
  h: MILLISECONDS_PER_UNIT.min,
  d: MILLISECONDS_PER_UNIT.h,
};
const MAX_POSTGRES_INTEGER = 2_147_483_647;

function roundToEven(value: number): number {
  const floor = Math.floor(value);
  return value - floor === 0.5 && floor % 2 === 0 ? floor : Math.round(value);
}

function timeoutValue(node: PgStatementNode | undefined): LockTimeout['value'] {
  const constant = node?.A_Const;
  const value = constant?.sval?.sval ?? constant?.fval?.fval ?? (constant?.ival ? String(constant.ival.ival ?? 0) : '');
  const duration = /^([+-]?\d+(?:\.\d+)?)\s*(us|ms|s|min|h|d)?$/.exec(value.trim());
  if (!duration) return 'unknown';
  const unit = duration[2];
  const milliseconds = Number(duration[1]) * MILLISECONDS_PER_UNIT[unit ?? 'ms'];
  const smallerUnit = unit && NEXT_SMALLER_UNIT_MS[unit];
  const converted = smallerUnit ? roundToEven(milliseconds / smallerUnit) * smallerUnit : milliseconds;
  const timeout = roundToEven(converted);
  if (timeout === 0) return 'disabled';
  return timeout > 0 && timeout <= MAX_POSTGRES_INTEGER ? 'enabled' : 'unknown';
}

export function variableSettings(statement: VariableSetStmt): Settings {
  const changesSearchPath =
    statement.name === 'search_path' || statement.name === 'role' || statement.kind === 'VAR_RESET_ALL';
  if (statement.name !== 'lock_timeout' && statement.kind !== 'VAR_RESET_ALL') return { changesSearchPath };
  const argument: PgStatementNode | undefined = statement.args?.[0];
  return {
    changesSearchPath,
    lockTimeout: {
      value: statement.kind === 'VAR_SET_VALUE' ? timeoutValue(argument) : 'unknown',
      scope: statement.is_local ? 'local' : 'session',
    },
  };
}

function directSetConfig(target: PgStatementNode): PgStatementNode[] | undefined {
  const expression: PgStatementNode | undefined = target.ResTarget?.val;
  const call = expression?.FuncCall;
  const parts: PgStatementNode[] | undefined = call?.funcname;
  const names = parts?.map((name) => name.String?.sval).join('.');
  if (names === 'set_config' || names === 'pg_catalog.set_config') return call?.args;
}

export function selectedSettings(statement: SelectStmt): Settings {
  const targets: PgStatementNode[] = statement.targetList ?? [];
  const calls = targets.map(directSetConfig);
  const setting = calls.find((args) => args?.[0]?.A_Const?.sval?.sval === 'lock_timeout');
  const changesSearchPath = calls.some((args) => args?.[0]?.A_Const?.sval?.sval === 'search_path');
  if (!setting) return { changesSearchPath };
  const local = setting[2]?.A_Const?.boolval;
  const unconditional =
    targets.length === 1 &&
    !statement.fromClause &&
    !statement.whereClause &&
    !statement.withClause &&
    !statement.limitCount &&
    !statement.limitOffset;
  return {
    changesSearchPath,
    lockTimeout: {
      value: unconditional ? timeoutValue(setting[1]) : 'unknown',
      scope: local ? (local.boolval ? 'local' : 'session') : 'unknown',
    },
  };
}
