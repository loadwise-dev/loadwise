// Auto-fix builders for frontend performance rules.
import {
  requireReview,
  ts,
  ancestor,
  calleeCall,
  freshName,
  replaceNode,
  addOptionsArgument,
  addProperty,
  lineStart,
  indentationAt,
  mentionsIdentifier,
} from './helpers.js';
import { listenerCapture } from '../frontend/effect-cleanup.js';
import { defaultSubpathPackages } from '../frontend/barrel-subpaths.js';
import { vueRule } from '../frontend/template-tracking.js';
import { angularTrackingFix, vueTrackingFix } from './template-tracking-fixes.js';
import { isRecord } from '../../shared/system/is-record.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  ConstructorDeclaration,
  Expression,
  FunctionExpression,
  ImportSpecifier,
  Node,
  SourceFile,
  TypeNode,
} from 'typescript';
import type { FixResult, SiteFixInput, TextEdit } from '../../shared/types.js';

const PASSIVE_CAPABLE_EVENTS = new Set(['wheel', 'touchmove', 'touchstart']);

// True when the handler can call preventDefault(), which a passive listener would silently ignore.
function mayPreventDefault(handler: Node): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      found ||= node.expression.name.text === 'preventDefault';
    }
    ts.forEachChild(node, visit);
  })(handler);
  return found;
}

// True when the handler hands its event to other code (an argument, an assignment, a return), which
// may call preventDefault() where this handler does not show it.
function passesEventOn(handler: ArrowFunction | FunctionExpression): boolean {
  // `arguments[0]` is the event in a function expression; an arrow's `arguments` belongs to the
  // enclosing function, not to the handler.
  if (ts.isFunctionExpression(handler) && mentionsIdentifier(handler.body, 'arguments')) return true;
  // A TypeScript `this` parameter only types the receiver, so the event is the next parameter.
  const eventParameter = handler.parameters.find(
    (parameter) => !ts.isIdentifier(parameter.name) || parameter.name.text !== 'this',
  );
  if (!eventParameter || !ts.isIdentifier(eventParameter.name)) return false;
  const eventName = eventParameter.name.text;
  let passed = false;
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node.text === eventName && node !== eventParameter.name) {
      const { parent } = node;
      passed ||= !(ts.isPropertyAccessExpression(parent) && parent.expression === node);
    }
    ts.forEachChild(node, visit);
  })(handler.body);
  return passed;
}

// Adds `{ passive: true }` to `addEventListener('wheel' | 'touchmove' | 'touchstart',
// inlineHandler)` when the handler visibly never calls preventDefault(); any other handler could
// depend on cancelling the event, so no edit is offered.
function passiveListenerFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const call = calleeCall(node);
  if (!call || call.arguments.length !== 2) return;
  const [eventArg, handler] = call.arguments;
  if (!ts.isStringLiteralLike(eventArg) || !PASSIVE_CAPABLE_EVENTS.has(eventArg.text)) return;
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return;
  if (mayPreventDefault(handler) || passesEventOn(handler)) return;
  return {
    edits: [{ start: handler.end, end: handler.end, text: ', { passive: true }' }],
    note: 'Added `{ passive: true }` so the browser does not block scrolling waiting for preventDefault().',
  };
}

const CHANGE_DETECTION_ENUM = 'ChangeDetectionStrategy';

// A type-only binding cannot be used as a value, and importing the name again would be a duplicate
// declaration.
function bindsEnumTypeOnly(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      statement.importClause?.isTypeOnly &&
      statement.importClause.getText(sourceFile).includes(CHANGE_DETECTION_ENUM),
  );
}

// The edits that make `ChangeDetectionStrategy` available: none when a `@angular/core` import
// already has it, undefined when no named import from `@angular/core` can take it (so the caller
// offers no fix).
function changeDetectionImportEdits(sourceFile: SourceFile): TextEdit[] | undefined {
  const named = sourceFile.statements.flatMap((statement): ImportSpecifier[] => {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteralLike(statement.moduleSpecifier)) return [];
    const clause = statement.importClause;
    const bindings = clause?.namedBindings;
    const fromAngularCore = statement.moduleSpecifier.text === '@angular/core' && clause && !clause.isTypeOnly;
    return fromAngularCore && bindings && ts.isNamedImports(bindings) ? [...bindings.elements] : [];
  });
  if (bindsEnumTypeOnly(sourceFile)) return;
  const existing = named.find((element) => (element.propertyName ?? element.name).text === CHANGE_DETECTION_ENUM);
  if (existing) return existing.propertyName || existing.isTypeOnly ? undefined : [];
  const last = named.at(-1);
  return last ? [{ start: last.end, end: last.end, text: `, ${CHANGE_DETECTION_ENUM}` }] : undefined;
}

// Inserts `changeDetection: ChangeDetectionStrategy.OnPush` into the `@Component({ ... })` metadata
// object and imports the enum from `@angular/core`.
function angularOnPushFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const decorator = ancestor(node, ts.isDecorator);
  if (!decorator || !ts.isCallExpression(decorator.expression)) return;
  const metadata = decorator.expression.arguments[0];
  if (!metadata || !ts.isObjectLiteralExpression(metadata)) return;
  const importEdits = changeDetectionImportEdits(metadata.getSourceFile());
  if (!importEdits) return;
  const insertAt = metadata.getStart(metadata.getSourceFile()) + 1;
  const property = ` changeDetection: ${CHANGE_DETECTION_ENUM}.OnPush${metadata.properties.length > 0 ? ',' : ' '}`;
  return {
    edits: [...importEdits, { start: insertAt, end: insertAt, text: property }],
    note: 'Enabled `ChangeDetectionStrategy.OnPush`.',
  };
}

// `.aborted` is deliberately not recognised: the fixer adds a fresh controller, so an existing
// `signal.aborted` check never reflects the abort that cleanup performs.
function isCancellationAwareText(text: string): boolean {
  return /\bAbortError\b/.test(text);
}

function containsThrow(node: Node): boolean {
  let found = false;
  function visit(current: Node): void {
    if (found) return;
    if (ts.isFunctionLike(current)) return;
    if (ts.isThrowStatement(current)) {
      found = true;
      return;
    }
    ts.forEachChild(current, visit);
  }
  if (ts.isFunctionLike(node) && 'body' in node && node.body) visit(node.body);
  else visit(node);
  return found;
}

function isNegatedCancellationCondition(expression: Expression): boolean {
  const unwrapped = ts.skipOuterExpressions(expression);
  if (ts.isPrefixUnaryExpression(unwrapped) && unwrapped.operator === ts.SyntaxKind.ExclamationToken) return true;
  if (!ts.isBinaryExpression(unwrapped)) return false;
  const op = unwrapped.operatorToken.kind;
  return op === ts.SyntaxKind.ExclamationEqualsToken || op === ts.SyntaxKind.ExclamationEqualsEqualsToken;
}

function isCancellationSafeBody(node: Node, sourceFile: SourceFile): boolean {
  const body =
    ts.isArrowFunction(node) || ts.isFunctionExpression(node) ? node.body : ts.isCatchClause(node) ? node.block : node;
  if (!body) return false;
  if (!isCancellationAwareText(body.getText(sourceFile))) return false;
  if (!containsThrow(body)) return true;
  if (!ts.isBlock(body)) return false;
  for (let index = 0; index < body.statements.length; index++) {
    const statement = body.statements[index];
    if (ts.isIfStatement(statement) && isCancellationAwareText(statement.expression.getText(sourceFile))) {
      const negated = isNegatedCancellationCondition(statement.expression);
      const cancelBranch = negated ? statement.elseStatement : statement.thenStatement;
      if (cancelBranch && containsThrow(cancelBranch)) return false;
      const tailHasThrow = body.statements.slice(index + 1).some(containsThrow);
      if (!negated && tailHasThrow) {
        const returnsOrExits =
          ts.isReturnStatement(statement.thenStatement) ||
          (ts.isBlock(statement.thenStatement) &&
            statement.thenStatement.statements.some((inner) => ts.isReturnStatement(inner)));
        return returnsOrExits;
      }
      if (negated && tailHasThrow) return false;
      return true;
    }
    if (containsThrow(statement)) return false;
  }
  return false;
}

// A safe catch only covers the chain when nothing chained after it can reject on the fulfilled
// `undefined` it produces.
function isTerminalChainCall(chainCall: Node): boolean {
  let current = chainCall;
  while (current.parent && ts.isParenthesizedExpression(current.parent)) current = current.parent;
  return !(ts.isPropertyAccessExpression(current.parent) && current.parent.expression === current);
}

function isNullishArgument(argument: Expression | undefined): boolean {
  if (!argument) return false;
  const unwrapped = ts.skipOuterExpressions(argument);
  return unwrapped.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(unwrapped) && unwrapped.text === 'undefined');
}

function hasCancellationAwareHandler(fetchCall: CallExpression, effectCallback: Node, sourceFile: SourceFile): boolean {
  let current: Node = fetchCall;
  while (current.parent && current.parent !== effectCallback) {
    const parent = current.parent;
    if (ts.isParenthesizedExpression(parent)) {
      current = parent;
      continue;
    }
    if (
      ts.isPropertyAccessExpression(parent) &&
      parent.expression === current &&
      ts.isCallExpression(parent.parent) &&
      parent.parent.expression === parent
    ) {
      const chainCall = parent.parent;
      const method = parent.name.text;
      if (
        method === 'catch' &&
        chainCall.arguments[0] &&
        isCancellationSafeBody(ts.skipOuterExpressions(chainCall.arguments[0]), sourceFile) &&
        isTerminalChainCall(chainCall)
      )
        return true;
      // The rejection callback of `.then(onFulfilled, onRejected)` does not cover a rejection from
      // `onFulfilled` (e.g. an aborted body read), so only `.then(undefined, onRejected)` is safe.
      if (
        method === 'then' &&
        isNullishArgument(chainCall.arguments[0]) &&
        chainCall.arguments[1] &&
        isCancellationSafeBody(ts.skipOuterExpressions(chainCall.arguments[1]), sourceFile) &&
        isTerminalChainCall(chainCall)
      )
        return true;
      current = chainCall;
      continue;
    }
    if (ts.isAwaitExpression(parent)) return isAwaitCaughtByCancellationSafeCatch(parent, effectCallback, sourceFile);
    break;
  }
  return false;
}

function isAwaitCaughtByCancellationSafeCatch(awaitNode: Node, effectCallback: Node, sourceFile: SourceFile): boolean {
  let child: Node = awaitNode;
  for (
    let ancestorNode: Node | undefined = awaitNode.parent;
    ancestorNode && ancestorNode !== effectCallback;
    child = ancestorNode, ancestorNode = ancestorNode.parent
  ) {
    if (ts.isFunctionLike(ancestorNode)) return false;
    if (ts.isTryStatement(ancestorNode) && ancestorNode.tryBlock === child && ancestorNode.catchClause) {
      // An intervening catch may rewrap the error, so the outer catch no longer sees AbortError.
      return isCancellationSafeBody(ancestorNode.catchClause, sourceFile);
    }
  }
  return false;
}

// A return inside a try or catch block still runs the `finally` block, which can start the target.
function returnEntersFinallyAfter(node: Node, root: Node, targetStart: number): boolean {
  for (let child = node, parent = node.parent; child !== root && parent; child = parent, parent = parent.parent) {
    if (
      ts.isTryStatement(parent) &&
      child !== parent.finallyBlock &&
      parent.finallyBlock &&
      parent.finallyBlock.end >= targetStart
    )
      return true;
  }
  return false;
}

function hasEffectExitSince(root: Node, targetStart: number): boolean {
  let exits = false;
  function visit(node: Node): void {
    if (exits || (node !== root && ts.isFunctionLike(node))) return;
    if (ts.isReturnStatement(node) && (node.end >= targetStart || returnEntersFinallyAfter(node, root, targetStart))) {
      exits = true;
      return;
    }
    ts.forEachChild(node, visit);
  }
  visit(root);
  return exits;
}

function effectCleanup(body: Block, cleanup: string): TextEdit {
  const { text } = body.getSourceFile();
  const close = body.end - 1;
  const eol = text.includes('\r\n') ? '\r\n' : '\n';
  const inline = text.slice(lineStart(text, close), close).trim();
  const indent = indentationAt(text, close);
  const prefix = inline ? eol + indent : '';
  return { start: close, end: close, text: `${prefix}  return () => ${cleanup};${eol}${indent}` };
}

function reactFetchAbortFix({ node, sourceFile, text }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile || text === undefined) return;
  const fetchCall = calleeCall(node);
  if (!fetchCall || fetchCall.arguments.length === 0 || fetchCall.arguments.length > 2) return;
  const effectCall = ts.findAncestor(
    fetchCall,
    (candidate): candidate is CallExpression =>
      ts.isCallExpression(candidate) &&
      ts.isIdentifier(candidate.expression) &&
      candidate.expression.text === 'useEffect',
  );
  const callback = effectCall?.arguments[0];
  if (!callback || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) || !ts.isBlock(callback.body))
    return;
  // A fetch inside a nested function may run at any point, so any effect-level return can precede it.
  const fetchInNestedFunction = ts.findAncestor(fetchCall, ts.isFunctionLike) !== callback;
  if (
    hasEffectExitSince(callback.body, fetchInNestedFunction ? 0 : fetchCall.getStart(sourceFile)) ||
    /\bAbortController\b/.test(callback.body.getText(sourceFile))
  )
    return;
  const controller = freshName(sourceFile, 'controller');
  if (!controller) return;
  const signal = `signal: ${controller}.signal`;
  const edits: TextEdit[] = [];
  const openBrace = callback.body.getStart(sourceFile) + 1;
  edits.push({ start: openBrace, end: openBrace, text: `\n  const ${controller} = new AbortController();` });
  if (fetchCall.arguments.length === 1) {
    edits.push(addOptionsArgument(fetchCall, signal, text));
  } else {
    const opts = ts.skipOuterExpressions(fetchCall.arguments[1]);
    if (
      !ts.isObjectLiteralExpression(opts) ||
      opts.properties.some(
        (property) =>
          ts.isSpreadAssignment(property) ||
          ts.isComputedPropertyName(property.name) ||
          ((ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
            property.name.text === 'signal'),
      )
    )
      return;
    edits.push(addProperty(opts, signal, text));
  }
  edits.push(effectCleanup(callback.body, `${controller}.abort()`));
  const cancellationAware = hasCancellationAwareHandler(fetchCall, callback, sourceFile);
  return {
    edits,
    ...(cancellationAware ? {} : { requiresReview: true }),
    note: cancellationAware
      ? 'Creates an `AbortController`, passes `controller.signal` to `fetch()`, and aborts on unmount.'
      : 'Creates an `AbortController`, passes `controller.signal` to `fetch()`, and aborts on unmount. Aborting rejects with `AbortError`; verify rejection handling so unmount does not trigger unhandled rejections.',
  };
}

function containsReturn(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  return ts.isReturnStatement(node) || (ts.forEachChild(node, (child) => containsReturn(child) || undefined) ?? false);
}

function domListenerCleanupFix({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const call = calleeCall(node);
  if (!call || !ts.isPropertyAccessExpression(call.expression) || call.expression.name.text !== 'addEventListener')
    return;
  const [eventArg, handlerArg] = call.arguments;
  const target = call.expression.expression;
  if (
    !eventArg ||
    !ts.isStringLiteralLike(eventArg) ||
    !handlerArg ||
    !ts.isIdentifier(handlerArg) ||
    !ts.isIdentifier(target) ||
    !['window', 'document', 'globalThis'].includes(target.text)
  )
    return;
  const capture = listenerCapture(call.arguments[2]);
  if (capture === undefined) return;
  const effectCall = ts.findAncestor(
    call,
    (candidate): candidate is CallExpression =>
      ts.isCallExpression(candidate) &&
      ts.isIdentifier(candidate.expression) &&
      candidate.expression.text === 'useEffect',
  );
  const callback = effectCall?.arguments[0];
  if (!callback || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) || !ts.isBlock(callback.body))
    return;
  if (
    !ts.isExpressionStatement(call.parent) ||
    call.parent.parent !== callback.body ||
    callback.body.statements.some(containsReturn)
  )
    return;
  const receiver = call.expression.expression.getText(sourceFile);
  return {
    edits: [
      effectCleanup(
        callback.body,
        `${receiver}.removeEventListener(${eventArg.getText(sourceFile)}, ${handlerArg.text}${capture ? ', true' : ''})`,
      ),
    ],
    note: 'Adds a cleanup function that calls `removeEventListener` on unmount.',
  };
}

function takeUntilDestroyedLocalName(sourceFile: SourceFile): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement) || statement.importClause?.isTypeOnly) continue;
    if (!ts.isStringLiteral(statement.moduleSpecifier)) continue;
    if (statement.moduleSpecifier.text !== '@angular/core/rxjs-interop') continue;
    const named = statement.importClause?.namedBindings;
    if (!named || !ts.isNamedImports(named)) continue;
    for (const spec of named.elements) {
      if (spec.isTypeOnly) continue;
      if ((spec.propertyName ?? spec.name).text === 'takeUntilDestroyed') return spec.name.text;
    }
  }
  return undefined;
}

function destroyRefLocalName(sourceFile: SourceFile): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    if (statement.moduleSpecifier.text !== '@angular/core') continue;
    const named = statement.importClause?.namedBindings;
    if (!named || !ts.isNamedImports(named)) continue;
    for (const spec of named.elements) {
      if ((spec.propertyName ?? spec.name).text === 'DestroyRef') return spec.name.text;
    }
  }
  return undefined;
}

function isDestroyRefType(typeNode: TypeNode | undefined, destroyRefName: string): boolean {
  return Boolean(
    typeNode &&
    ts.isTypeReferenceNode(typeNode) &&
    ts.isIdentifier(typeNode.typeName) &&
    typeNode.typeName.text === destroyRefName,
  );
}

function isInjectDestroyRefCall(expr: Expression | undefined, destroyRefName: string): boolean {
  if (!expr || !ts.isCallExpression(expr)) return false;
  if (!ts.isIdentifier(expr.expression) || expr.expression.text !== 'inject') return false;
  return expr.arguments.length === 1 && ts.isIdentifier(expr.arguments[0]) && expr.arguments[0].text === destroyRefName;
}

function findDestroyRefParameterProperty(
  constructor: ConstructorDeclaration,
  destroyRefName: string,
): string | undefined {
  for (const param of constructor.parameters) {
    if (!ts.isParameterPropertyDeclaration(param, constructor)) continue;
    if (!ts.isIdentifier(param.name) || !isDestroyRefType(param.type, destroyRefName)) continue;
    return param.name.text;
  }
  return undefined;
}

function findDestroyRefMember(call: Node, destroyRefName: string): string | undefined {
  const cls = ancestor(call, ts.isClassLike);
  if (!cls) return undefined;
  for (const member of cls.members) {
    if (
      ts.isPropertyDeclaration(member) &&
      ts.isIdentifier(member.name) &&
      !member.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword) &&
      (isInjectDestroyRefCall(member.initializer, destroyRefName) ||
        (isDestroyRefType(member.type, destroyRefName) && !member.questionToken && member.initializer !== undefined))
    ) {
      return member.name.text;
    }
    if (!ts.isConstructorDeclaration(member)) continue;
    const parameterName = findDestroyRefParameterProperty(member, destroyRefName);
    if (parameterName) return parameterName;
  }
  return undefined;
}

function isStaticClassMember(node: Node): boolean {
  let current: Node | undefined = node.parent;
  while (current) {
    if (ts.isPropertyDeclaration(current) || ts.isMethodDeclaration(current) || ts.isAccessor(current)) {
      return Boolean(current.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword));
    }
    if (ts.isClassLike(current)) return false;
    current = current.parent;
  }
  return false;
}

function hasLexicalClassReceiver(node: Node): boolean {
  let current: Node | undefined = node.parent;
  while (current) {
    if (ts.isFunctionDeclaration(current) || ts.isFunctionExpression(current)) return false;
    if (
      ts.isMethodDeclaration(current) ||
      ts.isConstructorDeclaration(current) ||
      ts.isPropertyDeclaration(current) ||
      ts.isAccessor(current)
    ) {
      return !current.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword);
    }
    if (ts.isClassLike(current)) return false;
    current = current.parent;
  }
  return false;
}

function isInAngularInjectionContext(call: Node): boolean {
  let current: Node | undefined = call.parent;
  while (current) {
    if (ts.isConstructorDeclaration(current)) return true;
    if (ts.isPropertyDeclaration(current)) {
      return !current.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword);
    }
    if (
      ts.isMethodDeclaration(current) ||
      ts.isFunctionDeclaration(current) ||
      ts.isArrowFunction(current) ||
      ts.isFunctionExpression(current) ||
      ts.isGetAccessorDeclaration(current) ||
      ts.isSetAccessorDeclaration(current)
    ) {
      return false;
    }
    current = current.parent;
  }
  return false;
}

const MAX_TYPED_PIPE_OPERATORS = 9;

function angularSubscribeCleanupFix({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const localTakeUntilDestroyed = takeUntilDestroyedLocalName(sourceFile);
  if (!localTakeUntilDestroyed) return;
  const call = calleeCall(node);
  if (!call || !ts.isPropertyAccessExpression(call.expression) || call.expression.name.text !== 'subscribe') return;
  if (isStaticClassMember(call)) return;

  let destroyRefArg = '';
  if (!isInAngularInjectionContext(call)) {
    if (!hasLexicalClassReceiver(call)) return;
    const destroyRefName = destroyRefLocalName(sourceFile);
    const memberName = destroyRefName ? findDestroyRefMember(call, destroyRefName) : undefined;
    if (!memberName) return;
    destroyRefArg = `this.${memberName}`;
  }
  const operatorCall = `${localTakeUntilDestroyed}(${destroyRefArg})`;
  const receiver = call.expression.expression;
  if (
    !call.expression.questionDotToken &&
    ts.isCallExpression(receiver) &&
    ts.isPropertyAccessExpression(receiver.expression) &&
    receiver.expression.name.text === 'pipe'
  ) {
    // RxJS types pipe() with 9 operators precisely; a 10th falls back to Observable<unknown>.
    if (receiver.arguments.length >= MAX_TYPED_PIPE_OPERATORS) {
      return {
        edits: [{ start: receiver.end, end: receiver.end, text: `.pipe(${operatorCall})` }],
        note: `Pipes through \`${operatorCall}\` so the subscription completes when the component is destroyed.`,
      };
    }
    const insertPos =
      receiver.arguments.length > 0 ? receiver.arguments[receiver.arguments.length - 1].end : receiver.end - 1;
    const prefix = receiver.arguments.length > 0 ? ', ' : '';
    return {
      edits: [{ start: insertPos, end: insertPos, text: `${prefix}${operatorCall}` }],
      note: `Pipes through \`${operatorCall}\` so the subscription completes when the component is destroyed.`,
    };
  }
  return {
    edits: [
      replaceNode(
        receiver,
        `${receiver.getText(sourceFile)}${call.expression.questionDotToken ? '?.' : '.'}pipe(${operatorCall})`,
      ),
    ],
    note: `Pipes through \`${operatorCall}\` so the subscription completes when the component is destroyed.`,
  };
}

function barrelHeavyImportFix({ node, sourceFile, finding }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const decl = ancestor(node, ts.isImportDeclaration);
  if (!decl || !ts.isStringLiteral(decl.moduleSpecifier)) return;
  const pkg = decl.moduleSpecifier.text;
  const named = decl.importClause?.namedBindings;
  if (
    !named ||
    !ts.isNamedImports(named) ||
    decl.importClause?.name ||
    decl.importClause?.isTypeOnly ||
    decl.attributes
  )
    return;
  const evidence = finding.barrelPreview;
  const original = decl.getText(sourceFile);
  if (!isRecord(evidence) || evidence.before !== original || !isRecord(evidence.subpaths)) return;
  const comments: string[] = [];
  const scanner = ts.createScanner(ts.ScriptTarget.Latest, false, ts.LanguageVariant.Standard, original);
  for (let token = scanner.scan(); token !== ts.SyntaxKind.EndOfFileToken; token = scanner.scan()) {
    if (token !== ts.SyntaxKind.SingleLineCommentTrivia && token !== ts.SyntaxKind.MultiLineCommentTrivia) continue;
    const comment = scanner.getTokenText();
    if (/@ts-|eslint|prettier-ignore|biome-ignore|webpack|vite-ignore/.test(comment)) return;
    comments.push(comment);
  }
  const quote = decl.moduleSpecifier.getText(sourceFile)[0];
  const imports: string[] = [];
  for (const spec of named.elements) {
    const imported = (spec.propertyName ?? spec.name).text;
    const local = spec.name.getText(sourceFile);
    const namedImport = spec.propertyName ? `${spec.propertyName.getText(sourceFile)} as ${local}` : local;
    if (spec.isTypeOnly) {
      imports.push(`import type { ${namedImport} } from ${quote}${pkg}${quote};`);
      continue;
    }
    const destination = evidence.subpaths[imported];
    if (destination !== `${pkg}/${imported}` && destination !== `${pkg}/${imported}.js`) return;
    const binding = defaultSubpathPackages.has(pkg) ? local : `{ ${namedImport} }`;
    imports.push(`import ${binding} from ${quote}${destination}${quote};`);
  }
  const offset = decl.getStart(sourceFile);
  const prefix = sourceFile.text.slice(sourceFile.text.lastIndexOf('\n', offset - 1) + 1, offset);
  const indent = /^\s*$/.test(prefix) ? prefix : '';
  return {
    edits: [replaceNode(decl, [...comments, ...imports].join('\n' + indent))],
    note: 'The project resolves every subpath to the same export. Review the import change in the client build.',
    requiresReview: true,
  };
}

export default {
  'dom-unthrottled-scroll-resize': passiveListenerFix,
  'angular-default-change-detection': requireReview(
    'OnPush skips change detection for @Input() objects mutated in place; confirm inputs are immutable or signal/observable-driven.',
    angularOnPushFix,
  ),
  'react-fetch-in-effect-no-abort': reactFetchAbortFix,
  'dom-listener-without-cleanup': domListenerCleanupFix,
  'angular-subscribe-without-cleanup': requireReview(
    'Confirm `takeUntilDestroyed()` is called inside an injection context (constructor or field initializer).',
    angularSubscribeCleanupFix,
  ),
  'frontend-barrel-heavy-import': barrelHeavyImportFix,
  'angular-ngfor-missing-trackby': angularTrackingFix,
  [vueRule]: vueTrackingFix,
};
