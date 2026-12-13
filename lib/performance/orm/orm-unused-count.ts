// orm-unused-count: the Sequelize, MikroORM and Objection counterparts of typeorm-unused-count. A
// rows-plus-total call runs a second COUNT query, but the awaited destructuring keeps only the rows.
import { ts } from '../../shared/analysis/compiler.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { MIKRO_ORM_PACKAGES } from './mikro-orm-packages.js';
import { SEQUELIZE_PACKAGES } from './sequelize-packages.js';
import type { BindingName, CallExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'orm-unused-count';
const OBJECTION = ['objection'];

/** Where a library puts the rows in its rows-plus-total result, and what to call instead. */
interface CountingMethod {
  library: string;
  packages: readonly string[];
  // A tuple index for `[rows, total]`, a property name for `{ rows, count }`-style objects.
  rowsSlot: number | string;
  replacement: string;
}

const METHODS = new Map<string, CountingMethod>([
  [
    'findAndCountAll',
    { library: 'Sequelize', packages: SEQUELIZE_PACKAGES, rowsSlot: 'rows', replacement: '`findAll`' },
  ],
  ['findAndCount', { library: 'MikroORM', packages: MIKRO_ORM_PACKAGES, rowsSlot: 0, replacement: '`find`' }],
  [
    'page',
    {
      library: 'Objection',
      packages: OBJECTION,
      rowsSlot: 'results',
      replacement: '`.limit(pageSize).offset(page * pageSize)`',
    },
  ],
  [
    'range',
    { library: 'Objection', packages: OBJECTION, rowsSlot: 'results', replacement: '`.limit()` and `.offset()`' },
  ],
]);

// True when the pattern names only the rows: `[rows]`, `[rows, ,]` or `{ rows }`, never a rest
// element or a default that could hide a later use of the total.
function keepsOnlyRows(name: BindingName, rowsSlot: number | string): boolean {
  if (ts.isArrayBindingPattern(name)) {
    if (typeof rowsSlot !== 'number') return false;
    const named = name.elements.filter((element) => ts.isBindingElement(element));
    const rows = name.elements[rowsSlot];
    return named.length === 1 && named[0] === rows && !rows.dotDotDotToken;
  }
  if (!ts.isObjectBindingPattern(name) || typeof rowsSlot !== 'string') return false;
  const [rows, ...others] = name.elements;
  if (!rows || others.length > 0 || rows.dotDotDotToken) return false;
  const key = rows.propertyName ?? rows.name;
  return ts.isIdentifier(key) && key.text === rowsSlot;
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || ts.isOptionalChain(call)) return;
  const method = METHODS.get(access.name.text);
  const awaited = method && awaitedResult(call);
  if (!method || !awaited) return;
  const initializer = outsideWrappers(awaited);
  const binding = initializer.parent;
  if (!ts.isVariableDeclaration(binding) || binding.initializer !== initializer) return;
  if (!keepsOnlyRows(binding.name, method.rowsSlot)) return;
  if (!declaredInPackage(access.name, context.checker, method.packages)) return;
  context.report(
    access.name,
    RULE_ID,
    `${method.library} \`${access.name.text}\` runs a second query for the total, but this destructuring only keeps the rows. Use ${method.replacement} with the same filter and paging to skip the count.`,
  );
}

export { check };
