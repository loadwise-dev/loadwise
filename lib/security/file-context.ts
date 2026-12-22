import path from 'node:path';
import { ts } from '../shared/analysis/compiler.js';
import { isSeedSource, relativeToProject } from '../performance/analysis/review-context.js';
import { classifyExecutionContext } from '../shared/analysis/execution-context.js';
import { testPathKind, testPathKindInProject, workspaceScopedPath } from '../shared/test-paths.js';
import type { Expression, Node, SourceFile } from 'typescript';

// Fixtures, mocks, examples and stories hold sample values on purpose, so security findings there
// are contextual.
const sampleSourcePattern = /(?:^|[/\\])(?:mocks?|examples?)[/\\]/i;
const ambiguousTestDirectory = /(?:^|\/)(?:specs?|cypress)(?=\/)/gi;
const cypressSupportDirectory = /(?:^|\/)cypress\/(?:support|component|integration)\//i;
const storySourcePattern = /\.stories\.[cm]?[jt]sx?$/i;
const testSourceReason = 'Test or example source.';

// Relative to the folder Loadwise runs in, so a project that itself sits in an `examples/` folder
// keeps its findings while an example app inside the checked repository stays contextual. A file
// outside that folder is taken relative to its own project.
function relativeToCheckedFolder(file: string) {
  const relative = path.relative(process.cwd(), path.resolve(file));
  return relative.startsWith('..') || path.isAbsolute(relative) ? relativeToProject(file) : relative;
}

function isTestSource(file: string) {
  const kind = testPathKindInProject(file);
  return (
    (kind !== undefined && !directoryLabelOnly(file, kind)) ||
    isSeedSource(file) ||
    testPathKind(relativeToCheckedFolder(file)) === 'fixture' ||
    sampleSourcePattern.test(relativeToCheckedFolder(file)) ||
    sampleSourcePattern.test(workspaceScopedPath(file)) ||
    storySourcePattern.test(file)
  );
}

// Specs and Cypress can be application directory names. Preserve contextual reporting when
// the path contains other test evidence or a conventional Cypress support directory.
function directoryLabelOnly(file: string, kind = testPathKindInProject(file)): boolean {
  if (kind !== 'test-directory' && kind !== 'e2e') return false;
  const scoped = workspaceScopedPath(file);
  const withoutLabel = scoped.replaceAll(ambiguousTestDirectory, '');
  return withoutLabel !== scoped && !testPathKind(withoutLabel) && !cypressSupportDirectory.test(scoped);
}

const nonProductionNames = /^(?:isDev|isDevelopment|isTest|isLocal|debug|DEBUG)$/;

// `process.env.NODE_ENV !== 'production'`, `NODE_ENV === 'development'` or a dev flag such as
// `isDev`.
function isNonProductionCondition(condition: Expression): boolean {
  const expression = ts.skipOuterExpressions(condition);
  if (ts.isIdentifier(expression) || ts.isPropertyAccessExpression(expression)) {
    const name = ts.isIdentifier(expression) ? expression.text : expression.name.text;
    return nonProductionNames.test(name);
  }
  if (!ts.isBinaryExpression(expression)) return false;
  const operator = expression.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken)
    return isNonProductionCondition(expression.left) || isNonProductionCondition(expression.right);
  const equality = operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken;
  const inequality =
    operator === ts.SyntaxKind.ExclamationEqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsToken;
  if (!equality && !inequality) return false;
  const [environment, literal] = ts.isStringLiteralLike(expression.right)
    ? [expression.left, expression.right]
    : [expression.right, expression.left];
  if (!ts.isStringLiteralLike(literal) || !environment.getText().endsWith('NODE_ENV')) return false;
  return inequality ? literal.text === 'production' : literal.text !== 'production';
}

// True when `node` only runs on the branch of an if/conditional whose condition says the process is
// not production.
function underNonProductionGuard(node: Node) {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) || ts.isConditionalExpression(parent)) {
      const [condition, thenBranch] = ts.isIfStatement(parent)
        ? [parent.expression, parent.thenStatement]
        : [parent.condition, parent.whenTrue];
      if (child === thenBranch && isNonProductionCondition(condition)) return true;
    }
    if (ts.isFunctionLike(parent)) return false;
  }
  return false;
}

// A prefixed workspace may also be an application. Require a local test dependency
// before classifying its supporting services as end-to-end fixtures.
function isEndToEndHelper(sourceFile: SourceFile) {
  if (!/(?:^|\/)e2e-[^/]+\//i.test(workspaceScopedPath(sourceFile.fileName))) return false;
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      !statement.importClause?.isTypeOnly &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      /^\.\/(?:tests?|mocks?|fixtures?)[-./]/i.test(statement.moduleSpecifier.text),
  );
}

function createFileContext(sourceFile: SourceFile) {
  let testSource: boolean | undefined;
  const resolveTestSource = (): boolean =>
    (testSource ??=
      isTestSource(sourceFile.fileName) ||
      isEndToEndHelper(sourceFile) ||
      (classifyExecutionContext(sourceFile).runtime === 'test-fixture' &&
        !directoryLabelOnly(path.resolve(sourceFile.fileName))));
  return {
    get isTestSource() {
      return resolveTestSource();
    },
    get testSourceReason() {
      return resolveTestSource() ? testSourceReason : undefined;
    },
    underNonProductionGuard,
  };
}

export { createFileContext, isTestSource, testSourceReason };
