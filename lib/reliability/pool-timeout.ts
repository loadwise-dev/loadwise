// A `pg` pool or client created without `connectionTimeoutMillis`. node-postgres defaults it to 0, which waits for a
// connection forever, so a saturated pool or an unreachable database hangs every request instead of failing. Libraries
// whose defaults already time out (mysql2 and mysql `connectTimeout`, knex `acquireConnectionTimeout`, mongodb,
// ioredis, mssql, Sequelize, postgres.js) are deliberately left out. The pg pools TypeORM and Drizzle build are checked in
// pool-timeout-wrappers.ts.
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { isIgnoredSource } from './source-helpers.js';
import { checkWrappedPoolTimeouts } from './pool-timeout-wrappers.js';
import { isEffectivelySet, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import type { NewExpression, Node, SourceFile } from 'typescript';

const pgPackage = /[\\/]node_modules[\\/](?:@types[\\/])?pg(?:-pool)?[\\/]/;
const pgClassNames = new Set(['Pool', 'Client']);
const timeoutOption = 'connectionTimeoutMillis';

// The constructor is identified by the class it resolves to, so an import alias (`Pool as PgPool`) is still checked
// and an unrelated local class named `Pool` is not.
function pgConstructor(node: NewExpression, checker: CheckerAdapter): Node | undefined {
  const declaration = checker.getResolvedSignature(node)?.declaration;
  if (!declaration || !pgPackage.test(declaration.getSourceFile().fileName)) return;
  const owner = declaration.parent;
  if (ts.isClassLike(owner) && owner.name !== undefined && pgClassNames.has(owner.name.text)) return declaration;
}

function supportsTimeout(declaration: Node, checker: CheckerAdapter, budget: number): boolean {
  if (!ts.isConstructorDeclaration(declaration)) return false;
  const [config] = declaration.parameters;
  if (!config) return false;
  const configType = checker.getNonNullableType(checker.getTypeAtLocation(config));
  const declarations = configType.getProperty(timeoutOption)?.declarations;
  // Several declarations can describe different budgets in a union or intersection.
  if (declarations?.length !== 1) return false;
  const [property] = declarations;
  if (!ts.isPropertySignature(property) && !ts.isPropertyDeclaration(property)) return false;
  const type = checker.getTypeAtLocation(property.name);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.some(
    (member) => Boolean(member.flags & ts.TypeFlags.Number) || (member.isNumberLiteral() && member.value === budget),
  );
}

// Whether the configuration visibly lacks the option. The last write decides, and a falsy value such as `0` or
// `undefined` is pg's default, so it does not bound the wait. A configuration held elsewhere (a variable, a spread of
// one, a dynamic key) may set it. A connection string never sets it: pg reads the timer from the
// `connectionTimeoutMillis` property of the argument, so a query parameter in the URL does not enable it.
function lacksTimeout(node: NewExpression, checker: CheckerAdapter): boolean {
  const [config] = node.arguments ?? [];
  if (config === undefined) return true;
  const expression = unwrapExpression(config);
  if (ts.isStringLiteralLike(expression)) return true;
  if (!ts.isObjectLiteralExpression(expression))
    return !!(checker.getTypeAtLocation(expression).flags & ts.TypeFlags.StringLike);
  return isEffectivelySet(expression, timeoutOption, checker) === false;
}

function checkPoolTimeout(
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  configuredTimeout?: unknown,
): Finding[] {
  if (isIgnoredSource(sourceFile, file)) return [];
  const findings = checkWrappedPoolTimeouts(sourceFile, file, checker);
  if (!sourceFile.text.includes('new ')) return findings;
  walkNodes(sourceFile, (node) => {
    if (!ts.isNewExpression(node)) return;
    const declaration = pgConstructor(node, checker);
    if (!declaration || !lacksTimeout(node, checker)) return;
    const canPreview =
      typeof configuredTimeout === 'number' && supportsTimeout(declaration, checker, configuredTimeout);
    const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId: 'pool-without-connection-timeout',
      message:
        'This pg connection is created without connectionTimeoutMillis, whose default of 0 waits forever. Choose a timeout that fits the caller’s connection acquisition budget.',
      ...(canPreview && { configuredTimeout, fixSelectionKey: `${timeoutOption}=${configuredTimeout}` }),
    });
  });
  return findings;
}

export { checkPoolTimeout };
