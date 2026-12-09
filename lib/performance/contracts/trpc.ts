import ts from 'typescript';
import type { ContractFinding, ContractSide, ModuleReader } from '../types/contract-findings.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type ObjectField = { value: Validator; optional: boolean };
type Validator = { type: string; literal?: string; minimum?: number; fields?: Map<string, ObjectField> };
type Procedure = { node: ts.Node; kind: string; input: Validator | null | undefined };
type Inventory = { procedures: Map<string, Procedure>; unknown: string[] };
type NamedExpression = { expression: ts.Expression; scope: Scope };
type Binding = { module: string; name: string };

interface Scope {
  source: ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] };
  values: Map<string, ts.Expression>;
  exported: Map<string, string | null>;
  imports: Map<string, Binding>;
  runtimeWildcard: boolean;
}

function location(node: ts.Node) {
  const { line, character } = node.getSourceFile().getLineAndCharacterOfPosition(node.getStart());
  return { line: line + 1, column: character + 1 };
}

function collectExports(statement: ts.ExportDeclaration, exported: Scope['exported']): boolean {
  if (statement.isTypeOnly) return false;
  if (!statement.exportClause) return !!statement.moduleSpecifier;
  if (ts.isNamedExports(statement.exportClause)) {
    for (const item of statement.exportClause.elements) {
      if (item.isTypeOnly) continue;
      exported.set(item.name.text, statement.moduleSpecifier ? null : (item.propertyName ?? item.name).text);
    }
  }
  return false;
}

function collectConstants(statement: ts.VariableStatement, values: Scope['values'], exported: Scope['exported']): void {
  if (!hasBitFlag(statement.declarationList.flags, ts.NodeFlags.Const)) return;
  const isExported = statement.modifiers?.some(({ kind }) => kind === ts.SyntaxKind.ExportKeyword);
  for (const declaration of statement.declarationList.declarations) {
    if (!ts.isIdentifier(declaration.name) || !declaration.initializer) continue;
    values.set(declaration.name.text, declaration.initializer);
    if (isExported) exported.set(declaration.name.text, declaration.name.text);
  }
}

function collectNamedImports(statement: ts.ImportDeclaration, imports: Scope['imports']): void {
  if (!ts.isStringLiteral(statement.moduleSpecifier)) return;
  const clause = statement.importClause;
  if (clause?.isTypeOnly || !clause?.namedBindings || !ts.isNamedImports(clause.namedBindings)) return;
  for (const item of clause.namedBindings.elements) {
    if (!item.isTypeOnly)
      imports.set(item.name.text, {
        module: statement.moduleSpecifier.text,
        name: (item.propertyName ?? item.name).text,
      });
  }
}

function parseScope(file: string, text: string): Scope {
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const values = new Map<string, ts.Expression>();
  const exported = new Map<string, string | null>();
  const imports = new Map<string, Binding>();
  let runtimeWildcard = false;
  for (const statement of source.statements) {
    if (ts.isVariableStatement(statement)) collectConstants(statement, values, exported);
    if (ts.isExportDeclaration(statement) && collectExports(statement, exported)) runtimeWildcard = true;
    if (ts.isImportDeclaration(statement)) collectNamedImports(statement, imports);
  }
  return { source, values, exported, imports, runtimeWildcard };
}

function method(
  expression: ts.Expression,
): { name: string; receiver: ts.Expression; args: readonly ts.Expression[] } | undefined {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return;
  const { name, expression: receiver } = expression.expression;
  return { name: name.text, receiver, args: expression.arguments };
}

function imported(scope: Scope, expression: ts.Expression, module: string, name: string): boolean {
  if (!ts.isIdentifier(expression)) return false;
  const binding = scope.imports.get(expression.text);
  return binding?.module === module && binding.name === name;
}

function initialized(value: NamedExpression, lookup: Lookup): boolean {
  const resolved = resolve(value, lookup);
  if (!resolved) return false;
  const call = method(resolved.expression);
  if (call?.name !== 'create') return false;
  const chain = method(call.receiver);
  const init = chain?.name === 'context' ? chain.receiver : call.receiver;
  return imported(resolved.scope, init, '@trpc/server', 'initTRPC');
}

function objectValidator(scope: Scope, expression: ts.Expression): Validator | undefined {
  if (!ts.isObjectLiteralExpression(expression)) return;
  const fields = new Map<string, ObjectField>();
  for (const property of expression.properties) {
    if (
      !ts.isPropertyAssignment(property) ||
      !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) ||
      fields.has(property.name.text)
    )
      return;
    const call = method(property.initializer);
    const optional = call?.name === 'optional' && call.args.length === 0;
    const value = validator(scope, optional ? call.receiver : property.initializer);
    if (!value) return;
    fields.set(property.name.text, { value, optional });
  }
  return { type: 'object', fields };
}

function validator(scope: Scope, expression: ts.Expression): Validator | undefined {
  const call = method(expression);
  if (!call) return;
  const { name, receiver, args } = call;
  if (imported(scope, receiver, 'zod', 'z')) {
    if (['string', 'number', 'boolean'].includes(name) && args.length === 0) return { type: name };
    if (name === 'object' && args.length === 1) return objectValidator(scope, args[0]);
    const literal = args[0];
    if (name === 'literal' && args.length === 1) {
      if (ts.isStringLiteral(literal)) return { type: 'string', literal: literal.text };
      if (ts.isNumericLiteral(literal)) return { type: 'number', literal: literal.text };
      if (literal.kind === ts.SyntaxKind.TrueKeyword || literal.kind === ts.SyntaxKind.FalseKeyword)
        return { type: 'boolean', literal: literal.getText() };
    }
  }
  if (name === 'min' && args.length === 1 && ts.isNumericLiteral(args[0])) {
    const base = validator(scope, receiver);
    const minimum = Math.ceil(Number(args[0].text));
    if (base?.type === 'string' && base.literal === undefined && Number.isSafeInteger(minimum))
      return { ...base, minimum: Math.max(base.minimum ?? 0, minimum) };
  }
}

function sourceModules(side: ContractSide, read: ModuleReader, incomplete: Set<string>, malformed?: Set<string>) {
  const modules = new Map<string, Scope>();
  return (scope: Scope, identifier: string): NamedExpression | undefined => {
    const expression = scope.values.get(identifier);
    if (expression) return { scope, expression };
    const binding = scope.imports.get(identifier);
    if (!binding?.module.startsWith('.')) return;
    const module = read(side, scope.source.fileName, binding.module);
    if (!module) {
      incomplete.add(`tRPC module ${binding.module} from ${scope.source.fileName} is unavailable.`);
      return;
    }
    const importedScope = modules.get(module.file) ?? parseScope(module.file, module.text);
    modules.set(module.file, importedScope);
    if (importedScope.source.parseDiagnostics?.length) {
      const reason = `tRPC module ${module.file} has invalid syntax.`;
      incomplete.add(reason);
      if (malformed && hasTrpcInitializer(importedScope)) malformed.add(reason);
      return;
    }
    const localName = importedScope.exported.get(binding.name);
    const exported = localName && importedScope.values.get(localName);
    if (exported) return { scope: importedScope, expression: exported };
  };
}

type Lookup = ReturnType<typeof sourceModules>;

function resolve(value: NamedExpression, lookup: Lookup): NamedExpression | undefined {
  const seen = new Set<string>();
  while (ts.isIdentifier(value.expression)) {
    const name = value.expression.text;
    const key = value.scope.source.fileName + '\0' + name;
    if (seen.has(key)) return;
    seen.add(key);
    const binding = lookup(value.scope, name);
    if (!binding) return;
    value = binding;
  }
  return value;
}

function factory(value: NamedExpression, lookup: Lookup): string | undefined {
  const resolved = resolve(value, lookup);
  if (!resolved || !ts.isPropertyAccessExpression(resolved.expression)) return;
  if (initialized({ ...resolved, expression: resolved.expression.expression }, lookup))
    return resolved.expression.name.text;
}

function procedure(value: NamedExpression, lookup: Lookup): Procedure | undefined {
  const end = method(value.expression);
  if (!end || !['query', 'mutation', 'subscription'].includes(end.name)) return;
  const input = method(end.receiver);
  if (input?.name === 'input' && factory({ ...value, expression: input.receiver }, lookup) === 'procedure')
    return {
      node: value.expression,
      kind: end.name,
      input: input.args.length === 1 ? validator(value.scope, input.args[0]) : undefined,
    };
  if (factory({ ...value, expression: end.receiver }, lookup) === 'procedure')
    return { node: value.expression, kind: end.name, input: null };
}

function inventory(root: NamedExpression, lookup: Lookup): Inventory | undefined {
  const procedures = new Map<string, Procedure>();
  const unknown: string[] = [];
  const active = new Set<ts.Expression>();
  function walkRouterMembers(resolved: NamedExpression, args: readonly ts.Expression[], prefix: string): void {
    const members = args[0];
    if (!members || args.length !== 1 || !ts.isObjectLiteralExpression(members)) {
      unknown.push(prefix);
      return;
    }
    for (const member of members.properties) {
      if (
        !(ts.isPropertyAssignment(member) || ts.isShorthandPropertyAssignment(member)) ||
        !(ts.isIdentifier(member.name) || ts.isStringLiteral(member.name))
      ) {
        unknown.push(prefix);
        continue;
      }
      const name = prefix ? prefix + '.' + member.name.text : member.name.text;
      const child = ts.isPropertyAssignment(member) ? member.initializer : member.name;
      if (!walk({ ...resolved, expression: child }, name)) unknown.push(name);
    }
  }
  function walkMergedRouters(resolved: NamedExpression, args: readonly ts.Expression[], prefix: string): void {
    for (const argument of args) {
      if (!walk({ ...resolved, expression: argument }, prefix)) unknown.push(prefix);
    }
  }
  function walk(value: NamedExpression, prefix: string): boolean {
    const resolved = resolve(value, lookup);
    if (!resolved || active.has(resolved.expression)) return false;
    const { expression } = resolved;
    const call = ts.isCallExpression(expression) && expression;
    const maker = call && factory({ ...resolved, expression: call.expression }, lookup);
    if (call && (maker === 'router' || maker === 'mergeRouters')) {
      active.add(expression);
      if (maker === 'mergeRouters') walkMergedRouters(resolved, call.arguments, prefix);
      else walkRouterMembers(resolved, call.arguments, prefix);
      active.delete(expression);
      return true;
    }
    const leaf = prefix && procedure(resolved, lookup);
    if (!leaf) return false;
    if (procedures.has(prefix)) unknown.push(prefix);
    procedures.set(prefix, leaf);
    return true;
  }
  if (walk(root, '')) return { procedures, unknown };
}

function narrows(previous: Validator, replacement: Validator): boolean {
  if (previous.type !== replacement.type) return true;
  if (previous.fields && replacement.fields) {
    for (const [name, field] of replacement.fields) {
      const existing = previous.fields.get(name);
      if (!field.optional && (!existing || existing.optional)) return true;
      if (existing && narrows(existing.value, field.value)) return true;
    }
  }
  if (replacement.literal !== undefined) return previous.literal !== replacement.literal;
  if (previous.literal !== undefined) return previous.literal.length < (replacement.minimum ?? 0);
  return (replacement.minimum ?? 0) > (previous.minimum ?? 0);
}

function hasTrpcInitializer(scope: Scope): boolean {
  return [...scope.imports.values()].some(({ module, name }) => module === '@trpc/server' && name === 'initTRPC');
}

export function hasTrpcInitializerImport(text: string, file: string): boolean {
  return text.includes('import') && hasTrpcInitializer(parseScope(file, text));
}

function hasRouterEvidence(scope: Scope, lookup: Lookup): boolean {
  if (hasTrpcInitializer(scope)) return true;
  // The parser can retain a valid router declaration before a later syntax error.
  for (const name of scope.exported.values()) {
    const expression = name && scope.values.get(name);
    if (expression && inventory({ scope, expression }, lookup)) return true;
  }
  return false;
}

function orderedEntries<Value>(entries: ReadonlyMap<string, Value>) {
  return [...entries].sort(([left], [right]) => (left < right ? -1 : left > right ? 1 : 0));
}

function routerSignature(router: Inventory | undefined): string | undefined {
  if (!router?.procedures.size || router.unknown.length) return undefined;
  const procedures = orderedEntries(router.procedures).map(([route, { kind, input }]) => [route, kind, input]);
  if (procedures.some(([, , input]) => input === undefined)) return undefined;
  return JSON.stringify(procedures, (_key, value: unknown) => (value instanceof Map ? orderedEntries(value) : value));
}

export function trpcExportNames(text: string, file: string): ReadonlySet<string> | undefined {
  const scope = parseScope(file, text);
  if (!scope.source.parseDiagnostics?.length && !scope.runtimeWildcard) return new Set(scope.exported.keys());
}

export function traceBaselineTrpcModules(text: string, file: string, read: ModuleReader): void {
  const scope = parseScope(file, text);
  const lookup = sourceModules('old', read, new Set());
  for (const name of scope.exported.values()) {
    const expression = name && scope.values.get(name);
    if (expression) inventory({ scope, expression }, lookup);
  }
}

function hasLocalRouterCall(scope: Scope, expression: ts.Expression): boolean {
  const localValue: Lookup = (local, name) => {
    const value = local.values.get(name);
    if (value) return { scope: local, expression: value };
  };
  const root = resolve({ scope, expression }, localValue);
  if (!root || !ts.isCallExpression(root.expression)) return false;
  const callee = root.expression.expression;
  const resolved = resolve({ scope, expression: callee }, localValue)?.expression ?? callee;
  const name = ts.isPropertyAccessExpression(resolved)
    ? resolved.name.text
    : ts.isIdentifier(resolved)
      ? scope.imports.get(resolved.text)?.name
      : undefined;
  return name === 'router' || name === 'mergeRouters';
}

export function trpcRouterSignatures(text: string, file: string, side: ContractSide, read: ModuleReader) {
  const scope = parseScope(file, text);
  const signatures = new Map<string, string>();
  if (scope.source.parseDiagnostics?.length || scope.runtimeWildcard) return signatures;
  const unavailable = new Set<string>();
  const lookup = sourceModules(side, read, unavailable);
  for (const [name, localName] of scope.exported) {
    const expression = localName && scope.values.get(localName);
    if (!expression) continue;
    unavailable.clear();
    const signature = routerSignature(inventory({ scope, expression }, lookup));
    if (signature && !unavailable.size) signatures.set(name, signature);
  }
  return signatures;
}

function renamedRouter(before: Scope, after: Scope): [string, ts.Expression] | undefined {
  if (before.runtimeWildcard || after.runtimeWildcard) return undefined;
  const removed = [...before.exported.keys()].filter((name) => !after.exported.has(name));
  const added = [...after.exported].filter(([name]) => !before.exported.has(name));
  if (removed.length !== 1 || added.length !== 1) return undefined;
  const [, localName] = added[0];
  const expression = localName && after.values.get(localName);
  if (expression) return [removed[0], expression];
}

type RouterSide = { scope: Scope; lookup: Lookup };

interface RouterComparison {
  before: RouterSide;
  after: RouterSide;
  unavailable: Set<string>;
  malformed: Set<string>;
  rename?: [string, ts.Expression];
  movedExports?: ReadonlySet<string>;
}

interface RouterReport {
  findings: ContractFinding[];
  unknown: string[];
  incomplete: Set<string>;
}

type RouterRoots = { oldRoot: ts.Expression; newRoot?: ts.Expression };

function comparisonLocation(node: ts.Node, scope: Scope, fallback: ts.Expression) {
  return location(node.getSourceFile() === scope.source ? node : fallback);
}

function compareProcedures(
  name: string,
  inventories: { previous: Inventory; next?: Inventory },
  roots: RouterRoots,
  comparison: RouterComparison,
  report: RouterReport,
): void {
  const { previous, next } = inventories;
  const unknownPaths = [...new Set([...previous.unknown, ...(next?.unknown ?? [])])];
  for (const route of unknownPaths)
    report.unknown.push(`${name}${route ? '.' + route : ''} router composition is unknown.`);
  for (const [route, prior] of previous.procedures) {
    if (unknownPaths.some((prefix) => !prefix || route === prefix || route.startsWith(prefix + '.'))) continue;
    const procedureName = name + '.' + route;
    const replacement = next?.procedures.get(route);
    if (replacement) {
      reportProcedureChange(
        procedureName,
        prior,
        replacement,
        () => comparisonLocation(replacement.node, comparison.after.scope, roots.newRoot ?? roots.oldRoot),
        report,
      );
      continue;
    }
    report.findings.push({
      ...comparisonLocation(prior.node, comparison.before.scope, roots.oldRoot),
      ruleId: 'api-removed-operation',
      side: 'old',
      message: `tRPC procedure ${procedureName} was removed.`,
    });
  }
}

function reportProcedureChange(
  name: string,
  previous: Procedure,
  replacement: Procedure,
  locate: () => ReturnType<typeof location>,
  report: RouterReport,
): void {
  if (previous.kind !== replacement.kind) {
    report.findings.push({
      ...locate(),
      ruleId: 'api-type-changed',
      side: 'new',
      message: `tRPC procedure ${name} changed from ${previous.kind} to ${replacement.kind}.`,
    });
  } else if (previous.input === undefined || replacement.input === undefined) {
    report.unknown.push(`${name} input validator is unknown.`);
  } else if (replacement.input && (!previous.input || narrows(previous.input, replacement.input))) {
    report.findings.push({
      ...locate(),
      ruleId: previous.input ? 'api-type-changed' : 'api-required-input',
      side: 'new',
      message: `tRPC procedure ${name} accepts a narrower input.`,
    });
  }
}

function recordMissingModules(
  inventories: { previous?: Inventory; next?: Inventory },
  roots: RouterRoots,
  comparison: RouterComparison,
  report: RouterReport,
): void {
  const { before, after, unavailable, malformed } = comparison;
  if (inventories.previous || inventories.next) {
    unavailable.forEach((reason) => report.incomplete.add(reason));
  } else if (
    malformed.size &&
    (hasLocalRouterCall(before.scope, roots.oldRoot) ||
      (roots.newRoot && hasLocalRouterCall(after.scope, roots.newRoot)))
  ) {
    malformed.forEach((reason) => report.incomplete.add(reason));
  }
}

function skipRenamedRouterComparison(
  name: string,
  previous: Inventory,
  expression: ts.Expression,
  { unavailable, after }: RouterComparison,
  report: RouterReport,
): boolean {
  const previousSignature = routerSignature(previous);
  unavailable.clear();
  const replacement = inventory({ scope: after.scope, expression }, after.lookup);
  unavailable.forEach((reason) => report.incomplete.add(reason));
  if (!replacement || replacement.unknown.length || unavailable.size) {
    report.unknown.push(`${name} router composition is unknown after export rename.`);
    return true;
  }
  return previousSignature !== undefined && previousSignature === routerSignature(replacement);
}

function compareRouterExport(
  name: string,
  oldRoot: ts.Expression,
  comparison: RouterComparison,
  report: RouterReport,
): void {
  const { before, after, unavailable, malformed, rename, movedExports } = comparison;
  unavailable.clear();
  malformed.clear();
  const previous = inventory({ scope: before.scope, expression: oldRoot }, before.lookup);
  if (!previous && !unavailable.size) return;
  const newName = after.scope.exported.get(name);
  const newRoot = newName ? after.scope.values.get(newName) : undefined;
  const next = newRoot ? inventory({ scope: after.scope, expression: newRoot }, after.lookup) : undefined;
  recordMissingModules({ previous, next }, { oldRoot, newRoot }, comparison, report);
  if (!previous) return;
  if (!next) {
    if (after.scope.exported.has(name) || after.scope.runtimeWildcard) {
      report.unknown.push(`${name} router composition is unknown.`);
      return;
    }
    if (movedExports?.has(name)) return;
    if (rename?.[0] === name && skipRenamedRouterComparison(name, previous, rename[1], comparison, report)) return;
  }
  compareProcedures(name, { previous, next }, { oldRoot, newRoot }, comparison, report);
}

export function compareTrpc(
  oldText: string,
  newText: string,
  file: string,
  read: ModuleReader,
  movedExports?: ReadonlySet<string>,
) {
  const before = parseScope(file, oldText);
  const after = parseScope(file, newText);
  const unavailable = new Set<string>();
  const malformed = new Set<string>();
  const oldLookup = sourceModules('old', read, unavailable, malformed);
  const newLookup = sourceModules('new', read, unavailable, malformed);
  if (before.source.parseDiagnostics?.length || after.source.parseDiagnostics?.length) {
    const isRouter = hasRouterEvidence(before, oldLookup) || hasRouterEvidence(after, newLookup);
    return { findings: [], unknown: [], incomplete: isRouter ? ['tRPC router source has invalid syntax.'] : [] };
  }
  const report: RouterReport = { findings: [], unknown: [], incomplete: new Set() };
  const comparison: RouterComparison = {
    before: { scope: before, lookup: oldLookup },
    after: { scope: after, lookup: newLookup },
    unavailable,
    malformed,
    rename: renamedRouter(before, after),
    movedExports,
  };
  for (const [name, oldName] of before.exported) {
    const oldRoot = oldName && before.values.get(oldName);
    if (oldRoot) compareRouterExport(name, oldRoot, comparison, report);
  }
  return { findings: report.findings, unknown: report.unknown, incomplete: [...report.incomplete] };
}
