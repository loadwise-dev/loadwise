import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import { constInitializer, staticMemberName, symbolOf, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { exportOf, maxDepth, outermost } from './parse-failure-paths.js';
import { findingAt, isAccess, isIgnoredSource } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { CheckerAdapter, Finding, TypeAdapter } from '../shared/types.js';
import type {
  Block,
  CallExpression,
  Expression,
  ExpressionStatement,
  Identifier,
  SourceFile,
  VariableDeclaration,
} from 'typescript';

interface WriteDispatch {
  checker: CheckerAdapter;
  strictNullChecks: boolean;
  otherHandleUses(): WeakSet<VariableDeclaration>;
  changedWriteSync(): boolean;
  changedOpen(): boolean;
}

const maxBufferBaseEdges = 128;
const bufferTypes = new WeakMap<CheckerAdapter, WeakMap<TypeAdapter, boolean>>();

function proveByteBuffer(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const pending = [{ type, depth: 0 }];
  const visited = new Set([type]);
  let remainingEdges = maxBufferBaseEdges;
  // Check shallow bases first and cap the edges examined even when a type has many direct bases.
  for (const { type: candidate, depth } of pending) {
    const symbol = candidate.getSymbol();
    if (!symbol?.declarations?.length) continue;
    if (
      symbol.name === 'Uint8Array' &&
      symbol.declarations.some((node) => isDefaultLibrary(checker, node.getSourceFile()))
    )
      return true;
    if (
      !remainingEdges ||
      depth + 1 >= maxDepth ||
      !symbol.declarations.some((node) => ts.isClassDeclaration(node) || ts.isInterfaceDeclaration(node))
    )
      continue;
    const bases = checker.getBaseTypes(candidate);
    for (let index = 0; index < bases.length && remainingEdges > 0; index++) {
      remainingEdges--;
      const base = bases[index];
      if (visited.has(base)) continue;
      visited.add(base);
      pending.push({ type: base, depth: depth + 1 });
    }
  }
  return false;
}

function byteBuffer(type: TypeAdapter, checker: CheckerAdapter): boolean {
  let known = bufferTypes.get(checker);
  if (!known) bufferTypes.set(checker, (known = new WeakMap()));
  const cached = known.get(type);
  if (cached !== undefined) return cached;
  const result = proveByteBuffer(type, checker);
  known.set(type, result);
  return result;
}

function writableNodeFile(
  expression: Expression | undefined,
  scan: WriteDispatch,
  kind: 'descriptor' | 'handle',
): boolean {
  const { checker } = scan;
  const receiver = unwrapExpression(expression);
  if (!receiver || !ts.isIdentifier(receiver)) return false;
  let origin = unwrapExpression(constInitializer(receiver, checker));
  if (kind === 'handle') {
    if (!origin || !ts.isAwaitExpression(origin)) return false;
    origin = unwrapExpression(origin.expression);
  }
  if (!origin || !ts.isCallExpression(origin)) return false;
  const callee = unwrapExpression(origin.expression);
  const opened = exportOf(callee, checker);
  const flags = unwrapExpression(origin.arguments[1]);
  if (!flags || !ts.isStringLiteralLike(flags) || !/^(?:[aw]x?\+?|r\+)$/.test(flags.text)) return false;
  return kind === 'descriptor'
    ? opened?.module === 'fs' && opened.name === 'openSync'
    : opened?.module === 'fs/promises' && opened.name === 'open' && (!isAccess(callee) || !scan.changedOpen());
}

function neverReturns(expression: Expression | undefined, { checker, strictNullChecks }: WriteDispatch): boolean {
  const value = unwrapExpression(expression);
  if (!value) return false;
  const call = ts.isAwaitExpression(value) ? unwrapExpression(value.expression) : value;
  return (
    ts.isCallExpression(call) &&
    // Without strict null checking both compilers erase the undefined result of a skipped call.
    (strictNullChecks || !ts.isOptionalChain(call)) &&
    (checker.getTypeAtLocation(value).flags & ts.TypeFlags.Never) !== 0
  );
}

function isStraightLine(block: Block, scan: WriteDispatch, checked: WeakMap<Block, boolean>): boolean {
  const saved = checked.get(block);
  if (saved !== undefined) return saved;
  const result = block.statements.every((statement) => {
    if (ts.isExpressionStatement(statement)) return !neverReturns(statement.expression, scan);
    if (ts.isVariableStatement(statement))
      return statement.declarationList.declarations.every(({ initializer }) => !neverReturns(initializer, scan));
    return ts.isEmptyStatement(statement);
  });
  checked.set(block, result);
  return result;
}

function loopItem(
  statement: ExpressionStatement,
  scan: WriteDispatch,
  checked: WeakMap<Block, boolean>,
): Identifier | undefined {
  const body = statement.parent;
  const loop = ts.isBlock(body) ? body.parent : body;
  const initializer = ts.isForOfStatement(loop) ? loop.initializer : undefined;
  if (!initializer || !ts.isVariableDeclarationList(initializer)) return;
  if ((initializer.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return;
  if (ts.isBlock(body) && !isStraightLine(body, scan, checked)) return;
  const [binding] = initializer.declarations;
  return binding && ts.isIdentifier(binding.name) ? binding.name : undefined;
}

function isDirectHandleUse(reference: Identifier): boolean {
  const receiver = outermost(reference);
  const member = receiver.parent;
  if (!isAccess(member) || member.expression !== receiver) return false;
  const accessed = outermost(member);
  const call = accessed.parent;
  const name = staticMemberName(member);
  return (name === 'write' || name === 'close') && ts.isCallExpression(call) && call.expression === accessed;
}

function collectOtherHandleUses(sourceFile: SourceFile, checker: CheckerAdapter): WeakSet<VariableDeclaration> {
  const names = new Set<string>();
  walkNodes(sourceFile, (node) => {
    if (!ts.isVariableDeclaration(node) || !ts.isIdentifier(node.name)) return;
    const initializer = unwrapExpression(node.initializer);
    if (initializer && ts.isAwaitExpression(initializer)) names.add(node.name.text);
  });
  const otherUses = new WeakSet<VariableDeclaration>();
  // These local const bindings can only be referenced within their declaring block. Index uses
  // of all candidates together and let each write query the binding once.
  walkNodes(sourceFile, (node) => {
    if (!ts.isIdentifier(node) || !names.has(node.text) || isDirectHandleUse(node)) return;
    for (const declaration of symbolOf(node, checker)?.declarations ?? []) {
      if (ts.isVariableDeclaration(declaration) && declaration.name !== node) otherUses.add(declaration);
    }
  });
  return otherUses;
}

function hasModuleMemberAssignment(
  sourceFile: SourceFile,
  checker: CheckerAdapter,
  module: string,
  name: string,
): boolean {
  let changed = false;
  walkNodes(sourceFile, (node) => {
    if (
      isAccess(node) &&
      staticMemberName(node) === name &&
      ts.isAssignmentTarget(node) &&
      exportOf(node, checker)?.module === module
    ) {
      changed = true;
      return true;
    }
  });
  return changed;
}

function hasLocalHandleDispatch(expression: Expression, scan: WriteDispatch): boolean {
  const receiver = unwrapExpression(expression);
  if (!ts.isIdentifier(receiver) || !writableNodeFile(receiver, scan, 'handle')) return false;
  const declaration = scan.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return false;
  return !scan.otherHandleUses().has(declaration);
}

function isNodeWrite(call: CallExpression, awaited: boolean, scan: WriteDispatch): boolean {
  if (awaited) {
    const member = unwrapExpression(call.expression);
    return (
      call.arguments.length === 1 &&
      isAccess(member) &&
      staticMemberName(member) === 'write' &&
      hasLocalHandleDispatch(member.expression, scan)
    );
  }
  const callee = unwrapExpression(call.expression);
  const target = exportOf(callee, scan.checker);
  return (
    call.arguments.length === 2 &&
    target?.module === 'fs' &&
    target.name === 'writeSync' &&
    writableNodeFile(call.arguments[0], scan, 'descriptor') &&
    (!isAccess(callee) || !scan.changedWriteSync())
  );
}

function discardedChunk(
  statement: ExpressionStatement,
  scan: WriteDispatch,
  checked: WeakMap<Block, boolean>,
): boolean {
  const { checker } = scan;
  const item = loopItem(statement, scan, checked);
  if (!item) return false;
  const value = unwrapExpression(statement.expression);
  const awaited = ts.isAwaitExpression(value);
  const call = awaited ? unwrapExpression(value.expression) : value;
  if (!ts.isCallExpression(call)) return false;
  const chunk = unwrapExpression(call.arguments[awaited ? 0 : 1]);
  if (!chunk || !ts.isIdentifier(chunk)) return false;
  const binding = checker.getSymbolAtLocation(item);
  return (
    !!binding &&
    checker.getSymbolAtLocation(chunk) === binding &&
    isNodeWrite(call, awaited, scan) &&
    byteBuffer(checker.getTypeAtLocation(chunk), checker)
  );
}

function checkDiscardedWriteCounts(
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  strictNullChecks: boolean,
): Finding[] {
  if (
    (!sourceFile.text.includes('writeSync') && !sourceFile.text.includes('open')) ||
    isIgnoredSource(sourceFile, file)
  )
    return [];
  let otherHandleUses: WeakSet<VariableDeclaration> | undefined;
  let changedWriteSync: boolean | undefined;
  let changedOpen: boolean | undefined;
  const scan: WriteDispatch = {
    checker,
    strictNullChecks,
    otherHandleUses: () => (otherHandleUses ??= collectOtherHandleUses(sourceFile, checker)),
    changedWriteSync: () => (changedWriteSync ??= hasModuleMemberAssignment(sourceFile, checker, 'fs', 'writeSync')),
    changedOpen: () => (changedOpen ??= hasModuleMemberAssignment(sourceFile, checker, 'fs/promises', 'open')),
  };
  const findings: Finding[] = [];
  const checked = new WeakMap<Block, boolean>();
  walkNodes(sourceFile, (node) => {
    if (ts.isExpressionStatement(node) && discardedChunk(node, scan, checked))
      findings.push(
        findingAt(
          sourceFile,
          file,
          node,
          'discarded-file-write-count',
          'This low-level write can transfer fewer bytes than requested. The loop discards the returned count and advances to the next chunk, which can lose data.',
        ),
      );
  });
  return findings;
}

export { checkDiscardedWriteCounts };
