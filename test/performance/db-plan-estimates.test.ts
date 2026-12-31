import assert from 'node:assert/strict';
import test from 'node:test';
import type { SchemaModel, TableModel } from '../../lib/performance/types/db-model.js';
import type { PlanNode, PlanRoot } from '../../lib/performance/types/db-plan.js';
import {
  filterColumns,
  seqScanCandidates,
  totalCost,
  planUsesIndex,
  describeQuery,
  planFinding,
  mysqlFullScans,
} from '../../lib/performance/db/plan-estimates.js';

function tableModel(overrides: Partial<TableModel> = {}): SchemaModel {
  const orders: TableModel = {
    schema: 'public',
    name: 'orders',
    rowEstimate: 2_400_000,
    columns: ['id', 'customer_id', 'status', 'created_at', 'email'],
    indexes: [{ name: 'orders_pkey', keys: [{ column: 'id' }], unique: true, primary: true, method: 'btree' }],
    foreignKeys: [],
    ...overrides,
  };
  return new Map([['public.orders', orders]]);
}

function genericPlan(filter: string | undefined, extra: Partial<PlanNode> = {}): PlanRoot[] {
  return [
    {
      Plan: {
        'Node Type': 'Limit',
        'Total Cost': 48_210.5,
        Plans: [{ 'Node Type': 'Seq Scan', 'Relation Name': 'orders', Filter: filter, 'Plan Rows': 12, ...extra }],
      },
    },
  ];
}

test('reads equality columns before range columns from a plan filter, skipping function-wrapped ones', () => {
  assert.deepEqual(filterColumns('((customer_id = $1) AND (created_at > $2))'), {
    equality: ['customer_id'],
    range: ['created_at'],
  });
  assert.deepEqual(filterColumns("((status)::text = 'paid'::text)"), { equality: ['status'], range: [] });
  assert.deepEqual(filterColumns('("customerId" = ANY ($1))'), { equality: ['customerId'], range: [] });
  assert.deepEqual(filterColumns("(lower(email) = 'a'::text)"), { equality: [], range: [] });
  assert.deepEqual(filterColumns('(total <> 0)'), { equality: [], range: [] });
  assert.deepEqual(filterColumns("('quoted = 7'::public.status_code = status)"), { equality: [], range: [] });
  assert.deepEqual(
    filterColumns("((status)::public.order_status = 'fake = 7 and ''other > 1''') AND (id::int4 >= 1)"),
    {
      equality: ['status'],
      range: ['id'],
    },
  );
});

test('columns joined by OR are no index candidates, while AND terms beside them still are', () => {
  assert.deepEqual(filterColumns('((status = 1) or (kind = 2))'), { equality: [], range: [] });
  assert.deepEqual(filterColumns("((status = 'open'::text) OR (kind = 'rush'::text))"), { equality: [], range: [] });
  assert.deepEqual(filterColumns("((customer_id = $1) AND ((status = 'open'::text) OR (created_at > $2)))"), {
    equality: ['customer_id'],
    range: [],
  });
  assert.deepEqual(filterColumns('((status = \'a OR b\'::text) AND ("x OR y" = 1))'), {
    equality: ['status', 'x OR y'],
    range: [],
  });
  const model = tableModel({ columns: ['id', 'status', 'kind'] });
  assert.deepEqual(seqScanCandidates(genericPlan("((status = 'open'::text) OR (kind = 'rush'::text))"), model), []);
});

test('a filtered seq scan on a large table yields an equality-then-range candidate', () => {
  const [candidate, ...rest] = seqScanCandidates(
    genericPlan('((created_at > $2) AND (customer_id = $1) AND (unknown_col = 1))'),
    tableModel(),
  );
  assert.deepEqual(rest, []);
  assert.deepEqual(candidate.columns, ['customer_id', 'created_at']);
  assert.equal(candidate.table.name, 'orders');
  assert.equal(totalCost(genericPlan('')), 48_210.5);
});

test('an unqualified scan cannot pick the index target when multiple schemas own the name', () => {
  const model = tableModel();
  const orders = model.get('public.orders');
  assert.ok(orders);
  model.set('tenant.orders', { ...orders, schema: 'tenant' });
  const filter = '(customer_id = $1)';
  assert.deepEqual(seqScanCandidates(genericPlan(filter), model), []);
  for (const schema of ['public', 'tenant']) {
    const candidates = seqScanCandidates(genericPlan(filter, { Schema: schema }), model);
    assert.deepEqual(
      candidates.map(({ table }) => table.schema),
      [schema],
    );
  }
});

test('no candidate for small tables, unfiltered scans or columns that already lead an index', () => {
  assert.deepEqual(seqScanCandidates(genericPlan('(customer_id = $1)'), tableModel({ rowEstimate: 9_999 })), []);
  assert.deepEqual(seqScanCandidates(genericPlan(undefined), tableModel()), []);
  const indexed = tableModel({
    indexes: [
      {
        name: 'orders_customer_idx',
        keys: [{ column: 'customer_id' }],
        unique: false,
        primary: false,
        method: 'btree',
      },
    ],
  });
  assert.deepEqual(seqScanCandidates(genericPlan('(customer_id = $1)'), indexed), []);
  assert.deepEqual(seqScanCandidates(genericPlan('((customer_id = $1) AND (created_at > $2))'), indexed)[0].columns, [
    'customer_id',
    'created_at',
  ]);
  const orders = indexed.get('public.orders');
  assert.ok(orders);
  orders.indexes[0].usable = false;
  assert.equal(seqScanCandidates(genericPlan('(customer_id = $1)'), indexed).length, 1);
  assert.deepEqual(
    seqScanCandidates(genericPlan('(customer_id = $1)', { 'Relation Name': 'other' }), tableModel()),
    [],
  );
});

test('finds an index by name anywhere in a plan and truncates long query text', () => {
  const plan = [
    { Plan: { 'Node Type': 'Limit', Plans: [{ 'Node Type': 'Index Scan', 'Index Name': '<13>btree_orders' }] } },
  ];
  assert.equal(planUsesIndex(plan, '<13>btree_orders'), true);
  assert.equal(planUsesIndex(plan, 'other'), false);
  const long = describeQuery('SELECT\n  ' + 'x, '.repeat(200));
  assert.equal(long.length, 300);
  assert.ok(long.endsWith('...'));
});

test('without validation a candidate is a slow-plan finding with no impact numbers', () => {
  const [candidate] = seqScanCandidates(genericPlan('(customer_id = $1)'), tableModel());
  const finding = planFinding({
    subject: '`SELECT * FROM orders WHERE customer_id = $1` (1,204 calls, mean 41 ms measured by pg_stat_statements)',
    candidate,
    takenNames: new Set(),
  });
  assert.equal(finding.ruleId, 'db-slow-query-plan');
  assert.equal(finding.target, 'public.orders');
  assert.equal(finding.impact, undefined);
  assert.match(finding.message, /about 2,400,000 rows, estimated\) filtering on `customer_id`\. Add `CREATE INDEX/);
});

test('a HypoPG-validated candidate is a missing-index finding with an estimated cost impact', () => {
  const [candidate] = seqScanCandidates(genericPlan('(customer_id = $1)'), tableModel());
  const finding = planFinding({
    subject: 'This query',
    location: { file: 'queries.sql', line: 3, column: 1 },
    candidate,
    takenNames: new Set(),
    hypothetical: { before: 48_210.5, after: 8.44, used: true },
  });
  assert.equal(finding.ruleId, 'db-missing-index');
  assert.deepEqual(
    { file: finding.file, line: finding.line, target: finding.target },
    { file: 'queries.sql', line: 3, target: undefined },
  );
  assert.deepEqual(finding.impact, {
    kind: 'estimated',
    before: 48_211,
    after: 8,
    unit: 'planner cost',
    method: 'HypoPG hypothetical index, planner cost estimate',
  });
  assert.match(finding.message, /cost 48,211 -> 8, estimated by HypoPG/);
  const unused = planFinding({
    subject: 'This query',
    candidate,
    takenNames: new Set(),
    hypothetical: { before: 5, after: 5, used: false },
  });
  assert.equal(unused.ruleId, 'db-slow-query-plan');
  assert.match(unused.message, /did not change the plan/);
});

test('a missing HypoPG cost stays unknown across the engine session', () => {
  const [candidate] = seqScanCandidates(genericPlan('(customer_id = $1)'), tableModel());
  const finding = planFinding({
    subject: 'This query',
    candidate,
    takenNames: new Set(),
    hypothetical: { before: undefined, after: 0, used: true },
  });
  assert.equal(finding.impact?.before, Number.NaN);
  assert.equal(finding.impact?.after, 0);
  assert.match(finding.message, /cost NaN -> 0, estimated by HypoPG/);
});

test('a measured index must lower the median time even when HypoPG selected it', () => {
  const [candidate] = seqScanCandidates(genericPlan('(customer_id = $1)'), tableModel());
  const location = { file: 'queries.sql', line: 3, column: 1 };
  const fix = 'CREATE INDEX CONCURRENTLY "orders_customer_id_idx" ON "public"."orders" ("customer_id");';
  const measured = { kind: 'measured' as const, before: 5, after: 4.999, unit: 'ms', method: 'median' };
  const request = { subject: 'This query', location, candidate, takenNames: new Set<string>() };
  const faster = planFinding({ ...request, measured });
  assert.equal(faster.ruleId, 'db-missing-index');
  assert.equal(faster.suggestion, fix);
  assert.deepEqual(faster.impact, measured);

  for (const after of [measured.before, 10]) {
    const impact = { ...measured, after };
    const finding = planFinding({
      ...request,
      measured: impact,
      hypothetical: { before: 100, after: 10, used: true },
    });
    assert.equal(finding.ruleId, 'db-slow-query-plan');
    assert.equal(finding.file, location.file);
    assert.equal(finding.suggestion, undefined);
    assert.deepEqual(finding.impact, impact);
    assert.match(finding.message, /did not reduce the median execution time/);
    assert.doesNotMatch(finding.message, /confirmed the gain|Add it|CREATE INDEX/);
  }
});

test('MySQL full scans of large tables are read from nested FORMAT=JSON plans', () => {
  const model = tableModel();
  const plan: PlanRoot = {
    query_block: {
      cost_info: { query_cost: '24120.50' },
      ordering_operation: {
        nested_loop: [
          {
            table: {
              table_name: 'orders',
              access_type: 'ALL',
              rows_examined_per_scan: 2_390_000,
              attached_condition: "(`shop`.`orders`.`status` = 'paid')",
            },
          },
          { table: { table_name: 'orders', access_type: 'ALL', rows_examined_per_scan: 2_390_000 } },
          { table: { table_name: 'customers', access_type: 'eq_ref' } },
        ],
      },
    },
  };
  const { scans, queryCost } = mysqlFullScans(plan, model);
  assert.equal(queryCost, 24120.5);
  assert.deepEqual(
    scans.map((scan) => [scan.table.name, scan.rowsPerScan]),
    [['orders', 2_390_000]],
  );
  assert.deepEqual(mysqlFullScans(plan, tableModel({ rowEstimate: 50 })).scans, []);
});

test('a MySQL plan that names a table by its alias resolves it through the statement', () => {
  const scanOf = (tableName: string): PlanRoot => ({
    query_block: {
      table: {
        table_name: tableName,
        access_type: 'ALL',
        rows_examined_per_scan: 2_390_000,
        attached_condition: `(\`shop\`.\`${tableName}\`.\`status\` = 'paid')`,
      },
    },
  });
  const model = tableModel();
  for (const sql of [
    "SELECT o.id FROM orders o WHERE o.status = 'paid'",
    "SELECT o.id FROM `public`.`orders` AS o WHERE o.status = 'paid'",
    "SELECT o.id FROM customers c, orders o WHERE o.status = 'paid'",
    "SELECT o.id FROM customers c JOIN orders AS o ON o.customer_id = c.id WHERE o.status = 'paid'",
    'SELECT o.id FROM orders o UNION ALL SELECT o.id FROM orders o',
  ]) {
    assert.deepEqual(
      mysqlFullScans(scanOf('o'), model, sql).scans.map((scan) => scan.table.name),
      ['orders'],
      sql,
    );
  }
  assert.deepEqual(mysqlFullScans(scanOf('o'), model, "SELECT id FROM orders WHERE status = 'paid'").scans, []);
  assert.deepEqual(mysqlFullScans(scanOf('o'), model, 'SELECT o.id FROM other.orders o WHERE o.x = 1').scans, []);
  const reused = 'SELECT o.id FROM customers o UNION ALL SELECT o.id FROM orders o';
  assert.deepEqual(mysqlFullScans(scanOf('o'), model, reused).scans, []);
  const shadowed = 'SELECT orders.id FROM orders UNION ALL SELECT orders.id FROM customers orders';
  assert.deepEqual(mysqlFullScans(scanOf('orders'), model, shadowed).scans, []);
});

test('MySQL plans report expensive nested sort and temporary-table operators with row evidence', () => {
  const plan: PlanRoot = {
    query_block: {
      cost_info: { query_cost: '48022.0' },
      grouping_operation: {
        using_temporary_table: true,
        using_filesort: false,
        ordering_operation: {
          using_filesort: true,
          cost_info: { sort_cost: '37000' },
          table: { table_name: 'orders', access_type: 'range', rows_produced_per_join: 50_000 },
        },
      },
      nested_loop: [
        {
          ordering_operation: {
            using_filesort: true,
            table: { table_name: 'orders', access_type: 'ref', rows_produced_per_join: 12 },
          },
        },
        {
          ordering_operation: {
            using_filesort: false,
            table: { table_name: 'orders', access_type: 'index', rows_produced_per_join: 80_000 },
          },
        },
        { grouping_operation: { using_temporary_table: true } },
      ],
    },
  };
  assert.deepEqual(mysqlFullScans(plan, tableModel()), {
    scans: [],
    queryCost: 48022,
    operators: [
      { kind: 'temporary table', estimatedRows: 50_000, cost: undefined },
      { kind: 'filesort', estimatedRows: 50_000, cost: 37_000 },
    ],
  });
});

test('MySQL operator row estimates stay within their query block and use the final join prefix', () => {
  const plan: PlanRoot = {
    query_block: {
      ordering_operation: {
        using_filesort: true,
        cost_info: { sort_cost: '50' },
        nested_loop: [
          { table: { table_name: 'orders', access_type: 'range', rows_produced_per_join: 45_000 } },
          {
            table: {
              table_name: '<derived2>',
              access_type: 'ref',
              rows_produced_per_join: 10,
              materialized_from_subquery: {
                query_block: {
                  ordering_operation: {
                    using_filesort: true,
                    cost_info: { sort_cost: '49000' },
                    table: { table_name: 'items', access_type: 'range', rows_produced_per_join: 50_000 },
                  },
                },
              },
            },
          },
        ],
      },
    },
  };
  assert.deepEqual(mysqlFullScans(plan, tableModel()).operators, [
    { kind: 'filesort', estimatedRows: 50_000, cost: 49_000 },
  ]);
});
