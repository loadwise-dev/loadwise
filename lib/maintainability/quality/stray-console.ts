import { testPathKindInProject } from '../../shared/analysis/execution-context.js';
import ts from 'typescript';
import { strayConsoleMethods } from '../../shared/reporting/stray-console-methods.js';
import { searchNodes, walkNodes } from '../analysis/walk.js';
import type { WalkStep } from '../types/walk.js';
import { hasModifier } from './modifiers.js';
import { toolingConsoleContext } from './console-tooling.js';
import { isCliOnlyReachableHelper } from './cli-caller-reachability.js';
import { generatedSource } from './duplicates.js';
import { classifyExecutionContext, isVendoredMinified } from '../../shared/analysis/execution-context.js';
import {
  NO_CONSOLE_RULES,
  eslintDisabledLines,
  isBundledLibrary,
  isVendoredOrSamplePath,
} from '../analysis/source-exclusions.js';
import type { CallExpression, CompilerOptions, Expression, Node, SourceFile } from 'typescript';
import type { Finding } from '../../shared/types.js';
import type { SpecifierResolver } from '../types/module-resolver.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const CONSOLE_METHODS = new Set<string>(strayConsoleMethods);
// Output of these methods goes to stderr; the rest goes to stdout.
const STDERR_METHODS = new Set(['warn', 'error', 'trace']);

// Files that are run once by hand or by a tool, where printing is the point. Matched against the
// project-relative path the scan reports, so directories above the project root never count.
const NON_PRODUCTION_PATH =
  /(?:^|\/)(?:seeds?|seeders?|migrations?|scripts?|bin|cli|commands?|tools?|bench|benchmarks?|examples?|playground|stories)\/|(?:^|\/)benchmarks?\.[cm]?[jt]sx?$|\.stories\.[cm]?[jt]sx?$|\.config\.[cm]?[jt]sx?$|\.d\.[cm]?ts$/i;
// Frontend folders hold code that runs in a browser, which this rule leaves alone.
const FRONTEND_PATH = /(?:^|\/)(?:client|frontend|web|browser|public|static|ui|components|views|hooks|composables)\//i;
const BROWSER_GLOBALS = new Set(['window', 'document']);
const LOGGER_FILE_NAME = /^(?:logger|log|logging|[\w-]*[.-]logger)$/i;
const LOGGER_IMPLEMENTATION_NAME = /^(?:log|logger|createLogger|makeLogger|getLogger|\w*Logger)$/i;
const LAST_RESORT_EVENTS = new Set(['uncaughtException', 'unhandledRejection', 'uncaughtExceptionMonitor']);
const ERROR_BOUNDARY_METHODS = new Set(['componentDidCatch', 'getDerivedStateFromError']);

const DEV_WHEN_TRUE =
  /^(?:__DEV__|import\.meta\.env\.DEV|process\.env\.NODE_ENV!==?['"]production['"]|process\.env\.NODE_ENV===?['"](?:development|dev)['"])$/;
const DEV_WHEN_FALSE =
  /^(?:import\.meta\.env\.PROD|process\.env\.NODE_ENV===?['"]production['"]|process\.env\.NODE_ENV!==?['"](?:development|dev)['"])$/;

type DevPolarity = 'dev-when-true' | 'dev-when-false';

const FIXABLE_METHODS: Record<string, string> = {
  log: 'info',
  info: 'info',
  debug: 'debug',
  warn: 'warn',
  error: 'error',
};
const NEST_METHODS: Record<string, string> = { log: 'log', info: 'log', debug: 'debug', warn: 'warn', error: 'error' };

function bindingHasName(name: ts.BindingName, target: string): boolean {
  if (ts.isIdentifier(name)) return name.text === target;
  return name.elements.some((element) => !ts.isOmittedExpression(element) && bindingHasName(element.name, target));
}

function statementDeclaresName(statement: ts.Statement, target: string): boolean {
  if (BROWSER_GLOBALS.has(target) && hasModifier(statement, ts.SyntaxKind.DeclareKeyword)) return false;
  if (ts.isVariableStatement(statement)) {
    return statement.declarationList.declarations.some((declaration) => bindingHasName(declaration.name, target));
  }
  if ((ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) && statement.name) {
    return statement.name.text === target;
  }
  if (ts.isImportDeclaration(statement) && statement.importClause && !statement.importClause.isTypeOnly) {
    return valueBindingNames(statement.importClause).includes(target);
  }
  return false;
}

// Each hoisted name is visible throughout the scope.
const hoistedBindings = new WeakMap<Node, Map<string, boolean>>();

// `var` is hoisted to the enclosing function or file, even from a nested block. The walk keeps an
// explicit stack, since a function body can hold an operator chain thousands deep.
function declaresHoistedBinding(scope: Node, target: string): boolean {
  const bindings = hoistedBindings.get(scope) ?? new Map<string, boolean>();
  const cached = bindings.get(target);
  if (cached !== undefined) return cached;
  const declares = searchNodes(scope, (node): WalkStep => {
    if (node === scope) return undefined;
    if (ts.isFunctionLike(node) || ts.isClassStaticBlockDeclaration(node)) return 'skip-children';
    const hoistsTarget =
      ts.isVariableDeclaration(node) &&
      ts.isVariableDeclarationList(node.parent) &&
      !hasBitFlag(node.parent.flags, ts.NodeFlags.BlockScoped) &&
      !(BROWSER_GLOBALS.has(target) && hasModifier(node.parent.parent, ts.SyntaxKind.DeclareKeyword)) &&
      bindingHasName(node.name, target);
    return hoistsTarget ? 'stop' : undefined;
  });
  bindings.set(target, declares);
  hoistedBindings.set(scope, bindings);
  return declares;
}

function hasLocalBinding(node: Node, target: string, stopAt?: Node): boolean {
  const declares = (statement: ts.Statement) => statementDeclaresName(statement, target);
  for (let current: Node | undefined = node.parent; current && current !== stopAt; current = current.parent) {
    if ((ts.isFunctionExpression(current) || ts.isClassExpression(current)) && current.name?.text === target)
      return true;
    if (
      (ts.isFunctionLike(current) || ts.isClassStaticBlockDeclaration(current) || ts.isSourceFile(current)) &&
      declaresHoistedBinding(current, target)
    ) {
      return true;
    }
    if (
      (ts.isBlock(current) || ts.isModuleBlock(current) || ts.isSourceFile(current)) &&
      current.statements.some(declares)
    )
      return true;
    if (ts.isCaseBlock(current) && current.clauses.some((clause) => clause.statements.some(declares))) return true;
    if (ts.isFunctionLike(current) && current.parameters.some((parameter) => bindingHasName(parameter.name, target))) {
      return true;
    }
    if (
      ts.isCatchClause(current) &&
      current.variableDeclaration &&
      bindingHasName(current.variableDeclaration.name, target)
    ) {
      return true;
    }
    if (
      (ts.isForStatement(current) || ts.isForOfStatement(current) || ts.isForInStatement(current)) &&
      current.initializer &&
      ts.isVariableDeclarationList(current.initializer) &&
      current.initializer.declarations.some((declaration) => bindingHasName(declaration.name, target))
    ) {
      return true;
    }
  }
  return false;
}

function consoleMethodOf(node: Node): string | undefined {
  if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return;
  const { expression, name } = node.expression;
  if (!ts.isIdentifier(expression) || expression.text !== 'console') return;
  if (!CONSOLE_METHODS.has(name.text) || hasLocalBinding(node, 'console')) return undefined;
  return name.text;
}

function loggerCandidateName(node: Node): string | undefined {
  if (
    (ts.isFunctionDeclaration(node) ||
      ts.isFunctionExpression(node) ||
      ts.isClassDeclaration(node) ||
      ts.isClassExpression(node) ||
      ts.isMethodDeclaration(node) ||
      ts.isVariableDeclaration(node) ||
      ts.isPropertyAssignment(node) ||
      ts.isPropertyDeclaration(node)) &&
    node.name &&
    ts.isIdentifier(node.name)
  ) {
    return node.name.text;
  }
  return undefined;
}

// A file that defines a logger is the one place allowed to reach the console.
function definesLogger(sourceFile: SourceFile, file: string): boolean {
  const baseName =
    normalizeSlashes(file)
      .split('/')
      .pop()
      ?.replace(/\.[^.]+$/, '') ?? '';
  if (LOGGER_FILE_NAME.test(baseName)) return true;
  return sourceFile.statements.some((statement) => {
    if (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) {
      return LOGGER_IMPLEMENTATION_NAME.test(loggerCandidateName(statement) ?? '');
    }
    if (!ts.isVariableStatement(statement) || !hasModifier(statement, ts.SyntaxKind.ExportKeyword)) return false;
    return statement.declarationList.declarations.some((declaration) =>
      LOGGER_IMPLEMENTATION_NAME.test(loggerCandidateName(declaration) ?? ''),
    );
  });
}

function unwrapParentheses(expression: Expression): Expression {
  return ts.isParenthesizedExpression(expression) ? unwrapParentheses(expression.expression) : expression;
}

function isStaticReadonlyFalse(member: ts.ClassElement, name: string): boolean {
  return (
    ts.isPropertyDeclaration(member) &&
    ts.isIdentifier(member.name) &&
    member.name.text === name &&
    hasModifier(member, ts.SyntaxKind.StaticKeyword) &&
    hasModifier(member, ts.SyntaxKind.ReadonlyKeyword) &&
    member.initializer?.kind === ts.SyntaxKind.FalseKeyword
  );
}

// A logging switch fixed at `false` in this file (`const DEBUG = false`, `static readonly LOG = false`) never runs
// the code it guards. Neither form can be reassigned, so the literal is the value at every read.
function isConstantFalse(expression: Expression, sourceFile: SourceFile): boolean {
  if (ts.isIdentifier(expression)) {
    return (
      !hasLocalBinding(expression, expression.text, sourceFile) &&
      sourceFile.statements.some(
        (statement) =>
          ts.isVariableStatement(statement) &&
          hasBitFlag(statement.declarationList.flags, ts.NodeFlags.Const) &&
          statement.declarationList.declarations.some(
            (declaration) =>
              ts.isIdentifier(declaration.name) &&
              declaration.name.text === expression.text &&
              declaration.initializer?.kind === ts.SyntaxKind.FalseKeyword,
          ),
      )
    );
  }
  if (!ts.isPropertyAccessExpression(expression) || !ts.isIdentifier(expression.expression)) return false;
  const className = expression.expression.text;
  if (hasLocalBinding(expression.expression, className, sourceFile)) return false;
  return sourceFile.statements.some(
    (statement) =>
      ts.isClassDeclaration(statement) &&
      statement.name?.text === className &&
      statement.members.some((member) => isStaticReadonlyFalse(member, expression.name.text)),
  );
}

function devPolarity(condition: Expression, sourceFile: SourceFile): DevPolarity | undefined {
  const expression = unwrapParentheses(condition);
  if (ts.isPrefixUnaryExpression(expression) && expression.operator === ts.SyntaxKind.ExclamationToken) {
    const inner = devPolarity(expression.operand, sourceFile);
    if (!inner) return;
    return inner === 'dev-when-true' ? 'dev-when-false' : 'dev-when-true';
  }
  if (ts.isBinaryExpression(expression)) {
    const operator = expression.operatorToken.kind;
    const sides = [devPolarity(expression.left, sourceFile), devPolarity(expression.right, sourceFile)];
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken && sides.includes('dev-when-true')) return 'dev-when-true';
    if (operator === ts.SyntaxKind.BarBarToken && sides.includes('dev-when-false')) return 'dev-when-false';
    if (operator === ts.SyntaxKind.BarBarToken && sides.every((side) => side === 'dev-when-true'))
      return 'dev-when-true';
  }
  if (isConstantFalse(expression, sourceFile)) return 'dev-when-true';
  const text = expression.getText(sourceFile).replaceAll(/\s+/g, '');
  if (DEV_WHEN_TRUE.test(text)) return 'dev-when-true';
  return DEV_WHEN_FALSE.test(text) ? 'dev-when-false' : undefined;
}

function isInDevGuard(node: Node, sourceFile: SourceFile): boolean {
  for (let child = node, parent = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && child !== parent.expression) {
      const polarity = devPolarity(parent.expression, sourceFile);
      if (polarity === (child === parent.thenStatement ? 'dev-when-true' : 'dev-when-false')) return true;
    } else if (ts.isConditionalExpression(parent) && child !== parent.condition) {
      const polarity = devPolarity(parent.condition, sourceFile);
      if (polarity === (child === parent.whenTrue ? 'dev-when-true' : 'dev-when-false')) return true;
    } else if (
      ts.isBinaryExpression(parent) &&
      child === parent.right &&
      ((parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken &&
        devPolarity(parent.left, sourceFile) === 'dev-when-true') ||
        (parent.operatorToken.kind === ts.SyntaxKind.BarBarToken &&
          devPolarity(parent.left, sourceFile) === 'dev-when-false'))
    ) {
      return true;
    }
  }
  return false;
}

function isInsideLoggerImplementationOrBoundary(node: Node): boolean {
  for (let current = node.parent; current; current = current.parent) {
    const name = loggerCandidateName(current);
    if (name && (LOGGER_IMPLEMENTATION_NAME.test(name) || ERROR_BOUNDARY_METHODS.has(name))) return true;
  }
  return false;
}

function isProcessEventHandler(fn: Node): boolean {
  const call = fn.parent;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const { expression, name } = call.expression;
  if (!ts.isIdentifier(expression) || expression.text !== 'process') return false;
  if (!['on', 'once', 'addListener'].includes(name.text)) return false;
  const [event] = call.arguments;
  return Boolean(event && ts.isStringLiteralLike(event) && LAST_RESORT_EVENTS.has(event.text));
}

function unwrapStatementExpression(expression: Expression): Expression {
  const unwrapped = unwrapParentheses(expression);
  if (ts.isVoidExpression(unwrapped) || ts.isAwaitExpression(unwrapped)) {
    return unwrapStatementExpression(unwrapped.expression);
  }
  return unwrapped;
}

// `main().catch(error => console.error(error))` as a top-level statement reports why the program died.
function isProgramEntryCatch(node: Node, sourceFile: SourceFile): boolean {
  const catchCall = ts.findAncestor(
    node,
    (candidate): candidate is CallExpression =>
      ts.isCallExpression(candidate) &&
      ts.isPropertyAccessExpression(candidate.expression) &&
      candidate.expression.name.text === 'catch' &&
      candidate.arguments.some((argument) => argument.pos <= node.pos && node.end <= argument.end),
  );
  if (!catchCall) return false;
  const statement = ts.findAncestor(catchCall, (candidate) => candidate.parent === sourceFile);
  return Boolean(
    statement && ts.isExpressionStatement(statement) && unwrapStatementExpression(statement.expression) === catchCall,
  );
}

function isLastResortReport(node: Node, sourceFile: SourceFile): boolean {
  const handler = ts.findAncestor(node, (candidate) => ts.isFunctionLike(candidate));
  if (handler && isProcessEventHandler(handler)) return true;
  return isProgramEntryCatch(node, sourceFile);
}

function isServerCode(sourceFile: SourceFile, options: CompilerOptions): boolean {
  const { runtime } = classifyExecutionContext(sourceFile, { getCompilerOptions: () => options });
  // 'unknown' files give no sign of where the output goes, so they are left alone.
  return runtime === 'node-server';
}

function isProcessMember(node: Node, member: string): boolean {
  return (
    ts.isPropertyAccessExpression(node) &&
    ts.isIdentifier(node.expression) &&
    node.expression.text === 'process' &&
    node.name.text === member
  );
}

function isBrowserGlobalUse(node: Node): boolean {
  return (
    ts.isIdentifier(node) &&
    BROWSER_GLOBALS.has(node.text) &&
    ts.isPropertyAccessExpression(node.parent) &&
    node.parent.expression === node &&
    !hasLocalBinding(node, node.text)
  );
}

function isProcessExitStatement(statement: Node): boolean {
  return (
    ts.isExpressionStatement(statement) &&
    ts.isCallExpression(statement.expression) &&
    isProcessMember(statement.expression.expression, 'exit')
  );
}

function isProcessSignalRegistration(node: Node): boolean {
  if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
  const { expression, name } = node.expression;
  return (
    ts.isIdentifier(expression) && expression.text === 'process' && ['on', 'once', 'addListener'].includes(name.text)
  );
}

// An exit inside a branch only ends the process on some runs, so the server may stay up.
function isConditionalBranch(node: Node): boolean {
  return (
    ts.isIfStatement(node) ||
    ts.isConditionalExpression(node) ||
    (ts.isBinaryExpression(node) &&
      [ts.SyntaxKind.AmpersandAmpersandToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken].includes(
        node.operatorToken.kind,
      ))
  );
}

const promiseContinuations = new Set(['then', 'catch', 'finally']);

// A function that runs as the statement executes: an immediately invoked one, or the continuation of a promise the
// statement started. A callback handed to a timer or an event emitter may never run, so an exit inside it proves nothing.
function runsWithModuleBody(fn: Node): boolean {
  if (!ts.isFunctionLike(fn)) return false;
  let parent = fn.parent;
  while (ts.isParenthesizedExpression(parent)) parent = parent.parent;
  if (!ts.isCallExpression(parent)) return false;
  if (ts.skipOuterExpressions(parent.expression) === fn) return true;
  const callee = parent.expression;
  return ts.isPropertyAccessExpression(callee) && promiseContinuations.has(callee.name.text);
}

// A module that exports nothing and ends the process from its own top-level code (`main().then(code =>
// process.exit(code))`) is a program run from a terminal. A shutdown hook in a server entry does not count.
function exitsFromModuleBody(sourceFile: SourceFile): boolean {
  const exportsSomething = sourceFile.statements.some(
    (statement) =>
      ts.isExportDeclaration(statement) ||
      ts.isExportAssignment(statement) ||
      hasModifier(statement, ts.SyntaxKind.ExportKeyword),
  );
  if (exportsSomething) return false;
  return sourceFile.statements.some(
    (statement) =>
      ts.isExpressionStatement(statement) &&
      searchNodes(statement, (node): WalkStep => {
        if (isProcessSignalRegistration(node) || isConditionalBranch(node)) return 'skip-children';
        if (ts.isFunctionLike(node) && !runsWithModuleBody(node)) return 'skip-children';
        return ts.isCallExpression(node) && isProcessMember(node.expression, 'exit') ? 'stop' : undefined;
      }),
  );
}

// Shebangs and argument parsing mark a program run from a terminal, where printing is the
// point; DOM globals mark code that runs in a browser.
function hasNonServerBehaviour(sourceFile: SourceFile): boolean {
  if (sourceFile.text.startsWith('#!') || exitsFromModuleBody(sourceFile)) return true;
  let found = false;
  walkNodes(sourceFile, (node) => {
    if (!found && (isProcessMember(node, 'argv') || isBrowserGlobalUse(node))) found = true;
  });
  return found;
}

// A console call directly followed by `process.exit(...)`, or `console.error` followed by `throw`, reports why
// the program is stopping.
function isFailFastReport(node: Node, method: string): boolean {
  const statement = node.parent;
  if (!ts.isExpressionStatement(statement) || (!ts.isBlock(statement.parent) && !ts.isSourceFile(statement.parent))) {
    return false;
  }
  const siblings = statement.parent.statements;
  const next = siblings[siblings.indexOf(statement) + 1];
  if (!next) return false;
  return isProcessExitStatement(next) || (method === 'error' && ts.isThrowStatement(next));
}

function messageFor(method: string): string {
  const stream = STDERR_METHODS.has(method) ? 'stderr' : 'stdout';
  return `\`console.${method}\` in server code writes unstructured text to the process ${stream}, with no level, timestamp or request context, so production log tooling cannot filter or route it. Use the project's logger at the matching level, or remove the call if it was debugging output.`;
}

function valueBindingNames({ name, namedBindings }: ts.ImportClause): string[] {
  const names = name ? [name.text] : [];
  if (!namedBindings) return names;
  if (ts.isNamespaceImport(namedBindings)) return [...names, namedBindings.name.text];
  const valueElements = namedBindings.elements.filter((element) => !element.isTypeOnly);
  return [...names, ...valueElements.map((element) => element.name.text)];
}

function importedBindingNames(sourceFile: SourceFile): Set<string> {
  const names = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement) || !statement.importClause || statement.importClause.isTypeOnly) continue;
    for (const name of valueBindingNames(statement.importClause)) names.add(name);
  }
  return names;
}

function moduleLevelNames(sourceFile: SourceFile, call: Node): Set<string> {
  const names = importedBindingNames(sourceFile);
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (declaration.initializer && declaration.end <= call.pos && ts.isIdentifier(declaration.name))
        names.add(declaration.name.text);
    }
  }
  return names;
}

function usesMethodOn(sourceFile: SourceFile, objectName: string, methods: ReadonlySet<string>): boolean {
  let found = false;
  walkNodes(sourceFile, (node) => {
    if (
      !found &&
      ts.isPropertyAccessExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === objectName &&
      methods.has(node.name.text) &&
      !hasLocalBinding(node, objectName, sourceFile)
    ) {
      found = true;
    }
  });
  return found;
}

function plainLoggerName(sourceFile: SourceFile, call: Node, mappedMethod: string): string | undefined {
  const names = moduleLevelNames(sourceFile, call);
  const visible = (name: string) => names.has(name) && !hasLocalBinding(call, name, sourceFile);
  if (visible('logger')) return 'logger';
  // `log` may be a plain function, so it only counts when the file already calls the same method on it.
  const hasLog = visible('log') && usesMethodOn(sourceFile, 'log', new Set([mappedMethod]));
  return hasLog ? 'log' : undefined;
}

function isNestLoggerField(member: Node): boolean {
  return (
    ts.isPropertyDeclaration(member) &&
    ts.isIdentifier(member.name) &&
    member.name.text === 'logger' &&
    !hasModifier(member, ts.SyntaxKind.StaticKeyword) &&
    member.initializer !== undefined &&
    ts.isNewExpression(member.initializer) &&
    ts.isIdentifier(member.initializer.expression) &&
    member.initializer.expression.text === 'Logger'
  );
}

// A method or accessor of an object literal binds `this` to that object, not to a surrounding class.
function isObjectLiteralMember(node: Node): boolean {
  return (
    (ts.isMethodDeclaration(node) || ts.isGetAccessorDeclaration(node) || ts.isSetAccessorDeclaration(node)) &&
    ts.isObjectLiteralExpression(node.parent)
  );
}

// `this` only reaches the class from methods and arrow functions, not from nested `function`s, static
// members, static blocks or object-literal methods.
function enclosingNestClassHasLogger(callNode: Node): boolean {
  for (let current = callNode.parent; current; current = current.parent) {
    if (ts.isFunctionDeclaration(current) || ts.isFunctionExpression(current)) return false;
    if (ts.isClassStaticBlockDeclaration(current)) return false;
    if (ts.isClassElement(current) && hasModifier(current, ts.SyntaxKind.StaticKeyword)) return false;
    if (isObjectLiteralMember(current)) return false;
    if (ts.isPropertyDeclaration(current))
      return current.parent.members.some((member) => member.end <= current.pos && isNestLoggerField(member));
    if (ts.isClassLike(current)) return current.members.some(isNestLoggerField);
  }
  return false;
}

interface LoggerReplacement {
  /** Source text that replaces `console.<method>`. */
  replacement: string;
}

/**
 * The logger call a console call can become, when the file already has a logger in scope. Trace, dir
 * and table have no equivalent level, so they never get one.
 */
function loggerReplacement(sourceFile: SourceFile, callNode: Node): LoggerReplacement | undefined {
  const method = consoleMethodOf(callNode);
  if (!method) return;
  const plainMethod = FIXABLE_METHODS[method];
  if (!plainMethod) return;
  if (enclosingNestClassHasLogger(callNode)) return { replacement: `this.logger.${NEST_METHODS[method]}` };
  const loggerName = plainLoggerName(sourceFile, callNode, plainMethod);
  return loggerName ? { replacement: `${loggerName}.${plainMethod}` } : undefined;
}

// Read actual leading comment trivia so a directive embedded in a string cannot hide a console call.
function oxlintConsoleExceptions(sourceFile: SourceFile): Set<number> {
  const lines = new Set<number>();
  if (!sourceFile.text.includes('oxlint-disable-next-line')) return lines;
  walkNodes(sourceFile, (node) => {
    if (!ts.isStatement(node) && !ts.isCallExpression(node) && !ts.isMethodDeclaration(node)) return;
    for (const comment of ts.getLeadingCommentRanges(sourceFile.text, node.pos) ?? []) {
      if (comment.kind !== ts.SyntaxKind.SingleLineCommentTrivia) continue;
      const body = sourceFile.text.slice(comment.pos + 2, comment.end).split(/\s--?(?:\s|$)/, 1)[0];
      const rules = /^\s*oxlint-disable-next-line\s(.*)$/.exec(body)?.[1];
      if (rules?.split(/[\s,]+/).some((name) => name === 'no-console')) {
        lines.add(sourceFile.getLineAndCharacterOfPosition(comment.pos).line + 2);
      }
    }
  });
  return lines;
}

function isReportable(node: Node, sourceFile: SourceFile, method: string): boolean {
  return (
    !isInDevGuard(node, sourceFile) &&
    !isInsideLoggerImplementationOrBoundary(node) &&
    !(method === 'error' && isLastResortReport(node, sourceFile)) &&
    !isFailFastReport(node, method)
  );
}

function checkStrayConsole(
  sourceFile: SourceFile,
  file: string,
  options: CompilerOptions,
  allowedMethods: readonly string[] = [],
  scanResolver?: SpecifierResolver,
): Finding[] {
  const normalized = normalizeSlashes(file);
  if (
    testPathKindInProject(sourceFile.fileName, () => file) ||
    NON_PRODUCTION_PATH.test(normalized) ||
    FRONTEND_PATH.test(normalized) ||
    isVendoredOrSamplePath(normalized) ||
    isVendoredMinified(file) ||
    generatedSource(sourceFile, file)
  ) {
    return [];
  }
  if (!sourceFile.text.includes('console.') || isBundledLibrary(sourceFile)) return [];
  if (!isServerCode(sourceFile, options) || definesLogger(sourceFile, file)) return [];
  if (hasNonServerBehaviour(sourceFile)) return [];
  const isDisabled = eslintDisabledLines(sourceFile, NO_CONSOLE_RULES);
  const oxlintExceptions = oxlintConsoleExceptions(sourceFile);
  const isTooling = toolingConsoleContext(sourceFile);
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    const method = consoleMethodOf(node);
    if (!method || allowedMethods.includes(method) || !isReportable(node, sourceFile, method)) return;
    const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
    if (isDisabled(position.line + 1) || oxlintExceptions.has(position.line + 1) || isTooling(node)) return;
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId: 'stray-console',
      message: messageFor(method),
    });
  });
  if (findings.length > 0 && isCliOnlyReachableHelper(sourceFile, file, scanResolver)) return [];
  return findings;
}

export { checkStrayConsole, consoleMethodOf, loggerReplacement };
