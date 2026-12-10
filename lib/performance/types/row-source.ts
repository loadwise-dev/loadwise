import type { Expression, MemberName, ObjectLiteralExpression } from 'typescript';

/** A library whose list reads the row-materialization rules recognise. */
export type RowLibrary =
  | 'TypeORM'
  | 'Sequelize'
  | 'Mongoose'
  | 'MikroORM'
  | 'Knex'
  | 'Kysely'
  | 'Drizzle'
  | 'Objection'
  | 'MongoDB'
  | 'better-sqlite3';

/** One condition of a list read's filter, as far as the source shows it. */
export type FilterTerm =
  | { readonly kind: 'object'; readonly node: ObjectLiteralExpression }
  | { readonly kind: 'column'; readonly name: string; readonly equality: boolean; readonly value?: Expression }
  | { readonly kind: 'or' }
  | { readonly kind: 'opaque'; readonly readableAlternatives?: readonly ObjectLiteralExpression[] }
  | { readonly kind: 'null-predicate'; readonly column?: string; readonly notNull?: boolean };

/** A list read with no limit, offset, grouping or distinct, and what the rules need to know about it. */
export interface RowSource {
  readonly library: RowLibrary;
  /** The method name reported for first-row and count findings. */
  readonly method: MemberName;
  readonly filters: readonly FilterTerm[];
  /** The query selects explicit columns, so a field read later may not be loaded. */
  readonly projected: boolean;
  /** The query projection may include an aggregate expression that collapses rows. */
  readonly aggregated?: boolean;
  /** The query joins or populates relations, so its row count can differ from a plain count. */
  readonly joined: boolean;
}
