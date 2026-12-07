// count-then-page-serial pairs whose page is not one options object: a Mongoose or MongoDB
// `countDocuments(filter)` with `find(filter).skip().limit()`, and a MikroORM `count(where)` with
// `find(where, { limit, offset })`.
import type { Expression, Node } from 'typescript';
import type { CountedCall, PageCountMatch } from '../types/page-count-pair.js';
import type * as TypeScriptModule from 'typescript';

type Syntax = typeof TypeScriptModule;

// Cursor and query steps that only shape or load the page, so the page counts the same documents.
const MONGO_PAGE_STEPS = new Set(['skip', 'limit', 'sort', 'select', 'project', 'lean', 'populate', 'exec', 'toArray']);
const MONGO_PAGING = new Set(['skip', 'limit']);
// `find` options that only shape the page; any other option may change which rows match.
const MIKRO_ORM_PAGE_OPTIONS = new Set(['limit', 'offset', 'orderBy', 'populate', 'fields', 'exclude']);
const MIKRO_ORM_PAGING = new Set(['limit', 'offset']);

function createLibraryPairs(ts: Syntax, isPlainReference: (node: Node) => boolean) {
  function textOf(node: Node | undefined): string {
    return node ? node.getText() : '';
  }

  function countFirst(first: CountedCall, second: CountedCall, countMethod: string) {
    if (first.method.text === countMethod) return [first, second] as const;
    if (second.method.text === countMethod) return [second, first] as const;
  }

  function sameReceiver(count: CountedCall, receiver: Expression): boolean {
    return isPlainReference(count.receiver) && textOf(count.receiver) === textOf(receiver);
  }

  // `Model.find(filter).skip(s).limit(n)` -> the `find(filter)` call, when the chain pages.
  function pagedFind(rows: Expression) {
    let current = rows;
    let paged = false;
    while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
      const name = current.expression.name.text;
      if (name === 'find') return paged ? { call: current, receiver: current.expression.expression } : undefined;
      if (!MONGO_PAGE_STEPS.has(name)) return;
      paged ||= MONGO_PAGING.has(name);
      current = current.expression.expression;
    }
  }

  function mongoPair(first: CountedCall, second: CountedCall): PageCountMatch | undefined {
    const found = countFirst(first, second, 'countDocuments');
    if (!found) return;
    const [count, rows] = found;
    const find = pagedFind(rows.call);
    if (!find || !sameReceiver(count, find.receiver)) return;
    if (count.call.arguments.length > 1 || find.call.arguments.length > 2) return;
    if (textOf(count.call.arguments[0]) !== textOf(find.call.arguments[0])) return;
    return { kind: 'mongo', count, rows, receiver: count.receiver };
  }

  // `{ limit, offset, orderBy }`: shapes the page only, and does page.
  function isPageOptions(options: Expression | undefined): boolean {
    if (!options || !ts.isObjectLiteralExpression(options)) return false;
    const names = options.properties.map((property) =>
      (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
      ts.isIdentifier(property.name)
        ? property.name.text
        : '',
    );
    return names.every((name) => MIKRO_ORM_PAGE_OPTIONS.has(name)) && names.some((name) => MIKRO_ORM_PAGING.has(name));
  }

  // `em.count(Entity, where)` with `em.find(Entity, where, options)`, or the repository forms
  // without the entity.
  function mikroOrmPair(first: CountedCall, second: CountedCall): PageCountMatch | undefined {
    const found = countFirst(first, second, 'count');
    if (!found) return;
    const [count, rows] = found;
    if (rows.method.text !== 'find' || !sameReceiver(count, rows.receiver)) return;
    const filters = count.call.arguments;
    const rowArguments = rows.call.arguments;
    if (filters.length === 0 || rowArguments.length !== filters.length + 1) return;
    if (filters.some((filter, index) => textOf(filter) !== textOf(rowArguments[index]))) return;
    if (!isPageOptions(rowArguments[filters.length])) return;
    return { kind: 'mikro-orm', count, rows, receiver: count.receiver };
  }

  return { mongoPair, mikroOrmPair };
}

export { createLibraryPairs };
