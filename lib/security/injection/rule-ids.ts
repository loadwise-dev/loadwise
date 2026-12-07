// Rule id -> { needs }: the weakest recognition the rule accepts ('syntax', 'import' or 'types';
// see bindings.cjs).
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
export default {
  'code-injection': { needs: 'syntax' },
  'command-injection': { needs: 'import' },
  'drizzle-sql-raw-dynamic': { needs: 'import' },
  'escape-replace-incomplete': { needs: 'types' },
  'insecure-deserialization': { needs: 'import' },
  'knex-raw-dynamic-text': { needs: 'import' },
  'kysely-sql-raw-dynamic': { needs: 'import' },
  'ldap-filter-injection': { needs: 'import' },
  'mikro-orm-dynamic-query-text': { needs: 'import' },
  'mysql-dynamic-query-text': { needs: 'import' },
  'mysql-object-placeholder-injection': { needs: 'import' },
  'nosql-operator-injection': { needs: 'import' },
  'prisma-operator-injection': { needs: 'import' },
  'prisma-raw-unsafe-dynamic': { needs: 'syntax' },
  'regex-catastrophic-backtracking': { needs: 'syntax' },
  'regex-from-input': { needs: 'syntax' },
  'request-selected-executable': { needs: 'import' },
  'sequelize-dynamic-query-text': { needs: 'import' },
  'sqlite-dynamic-query-text': { needs: 'import' },
  'template-injection': { needs: 'import' },
  'typeorm-dynamic-query-text': { needs: 'import' },
  'xpath-injection': { needs: 'import' },
};
