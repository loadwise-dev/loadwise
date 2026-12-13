import { ts } from '../../shared/analysis/compiler.js';
import { symbolOf } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../bindings.js';
import { isProjectSource } from './summaries.js';
import { localDeclaration, maxSchemaDepth, objectFields } from './validators.js';
import type { CallExpression, Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SymbolAdapter } from '../../shared/types.js';

function priorValidationStatement(use: Node) {
  const statement = ts.findAncestor(use, ts.isStatement);
  if (!statement || !ts.isBlock(statement.parent)) return;
  const block = statement.parent;
  const index = block.statements.indexOf(statement);
  if (index > 0) return block.statements[index - 1];
  // A rejecting validation before a try block must still succeed before the query inside it runs.
  const owner = block.parent;
  if (index === 0 && ts.isTryStatement(owner) && owner.tryBlock === block && ts.isBlock(owner.parent))
    return owner.parent.statements[owner.parent.statements.indexOf(owner) - 1];
}

function ordinaryPropertyCall(node: Node | undefined) {
  if (!node || !ts.isCallExpression(node) || node.questionDotToken) return;
  const member = ts.skipOuterExpressions(node.expression);
  if (ts.isPropertyAccessExpression(member) && !member.questionDotToken) return { call: node, member };
}

function plainStringModifier(call: CallExpression, name: string, library: string) {
  if (library === 'joi' && name === 'required') return call.arguments.length === 0;
  return (
    ['min', 'max', 'length'].includes(name) && call.arguments.length === 1 && ts.isNumericLiteral(call.arguments[0])
  );
}

function plainStringSchema(node: Node, library: string, checker: CheckerAdapter): boolean {
  let current = ts.skipOuterExpressions(node);
  for (let depth = 0; depth < maxSchemaDepth; depth++) {
    const method = ordinaryPropertyCall(current);
    if (!method) return false;
    const { call, member } = method;
    const owner = ts.skipOuterExpressions(member.expression);
    const name = member.name.text;
    if (ts.isIdentifier(owner) && originalSchemaLibrary(owner, checker) === library)
      return name === 'string' && call.arguments.length === 0;
    if (!plainStringModifier(call, name, library)) return false;
    current = owner;
  }
  return false;
}

function originalSchemaLibrary(root: Identifier, checker: CheckerAdapter): string | undefined {
  const declaration = localDeclaration(root, checker);
  if (declaration && isProjectSource(declaration.getSourceFile())) return;
  const binding = importedFrom(root, checker);
  if (!binding) return;
  const namespace = binding.exported === '*' || binding.exported === 'default';
  if (binding.module === 'joi' && namespace) return 'joi';
  if (binding.module === 'zod' && (namespace || binding.exported === 'z')) return 'zod';
}

const directValidationMethods = new Set([
  'parse',
  'parseAsync',
  'safeParse',
  'safeParseAsync',
  'validate',
  'validateAsync',
]);

function namedImportAliases(source: SourceFile) {
  const imports = new Map<string, string>();
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement)) continue;
    const bindings = statement.importClause?.namedBindings;
    if (!bindings || !ts.isNamedImports(bindings)) continue;
    for (const specifier of bindings.elements)
      if (specifier.propertyName) imports.set(specifier.name.text, specifier.propertyName.text);
  }
  return imports;
}

function indexPossibleEscapes(sources: readonly SourceFile[]) {
  const candidates = new Map<string, Identifier[]>();
  for (const source of sources) {
    if (!isProjectSource(source)) continue;
    const imports = namedImportAliases(source);
    function visit(node: Node): void {
      if (!ts.isIdentifier(node)) return ts.forEachChild(node, visit);
      const parent = node.parent;
      if (ts.isImportSpecifier(parent) || (ts.isVariableDeclaration(parent) && node === parent.name)) return;
      if (
        ts.isPropertyAccessExpression(parent) &&
        parent.expression === node &&
        directValidationMethods.has(parent.name.text) &&
        ts.isCallExpression(parent.parent) &&
        parent.parent.expression === parent
      )
        return;
      // A nested declaration may shadow an imported alias with the same spelling.
      const imported = imports.get(node.text);
      for (const name of imported && imported !== node.text ? [node.text, imported] : [node.text]) {
        const uses = candidates.get(name);
        if (uses) uses.push(node);
        else candidates.set(name, [node]);
      }
    }
    ts.forEachChild(source, visit);
  }
  return { candidates, escaped: new WeakSet<Node>() };
}

const schemaEscapes = new WeakMap<CheckerAdapter, ReturnType<typeof indexPossibleEscapes>>();

function schemaUsesAreDirect(
  receiver: Identifier,
  checker: CheckerAdapter,
  program: ProgramAdapter | undefined,
): boolean {
  const declaration = localDeclaration(receiver, checker);
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  let index = schemaEscapes.get(checker);
  if (!index) {
    const sources = program?.getSourceFiles?.() ?? program?.getToolingSourceFiles?.();
    if (!sources) return false;
    index = indexPossibleEscapes(sources);
    schemaEscapes.set(checker, index);
  }
  // Resolve only the spellings of schemas reaching a query, once for each spelling.
  const name = declaration.name.text;
  for (const candidate of index.candidates.get(name) ?? []) {
    let symbol = symbolOf(candidate, checker);
    if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
    if (symbol?.valueDeclaration) index.escaped.add(symbol.valueDeclaration);
  }
  index.candidates.delete(name);
  return !index.escaped.has(declaration);
}

function constantDestructuredBinding(value: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(value)) return;
  const symbol = symbolOf(value, checker);
  const binding = symbol?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || !ts.isObjectBindingPattern(binding.parent)) return;
  const declaration = binding.parent.parent;
  if (ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const) return symbol;
}

function priorValidationCall(value: Expression) {
  const statement = priorValidationStatement(value);
  if (!statement || !ts.isExpressionStatement(statement)) return;
  const expression = ts.skipOuterExpressions(statement.expression);
  const awaited = ts.isAwaitExpression(expression);
  const method = ordinaryPropertyCall(awaited ? ts.skipOuterExpressions(expression.expression) : expression);
  if (!method || method.call.arguments.length !== 1) return;
  const input = ts.skipOuterExpressions(method.call.arguments[0]);
  const receiver = ts.skipOuterExpressions(method.member.expression);
  if (ts.isObjectLiteralExpression(input) && ts.isIdentifier(receiver))
    return { input, receiver, awaited, methodName: method.member.name.text };
}

function plainStringFields(receiver: Identifier, checker: CheckerAdapter) {
  const declaration = localDeclaration(receiver, checker);
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !(declaration.parent.flags & ts.NodeFlags.Const) ||
    !declaration.initializer
  )
    return;
  // Only the receiver's own uses are checked for escapes. Following another local alias would
  // leave the original schema's uses unaccounted for.
  const factory = ordinaryPropertyCall(ts.skipOuterExpressions(declaration.initializer));
  if (!factory || factory.member.name.text !== 'object' || factory.call.arguments.length !== 1) return;
  const root = ts.skipOuterExpressions(factory.member.expression);
  if (!ts.isIdentifier(root)) return;
  const library = originalSchemaLibrary(root, checker);
  if (library !== 'joi' && library !== 'zod') return;
  const shape = ts.skipOuterExpressions(factory.call.arguments[0]);
  if (!ts.isObjectLiteralExpression(shape)) return;
  const fields = objectFields(shape, checker);
  if (!fields) return;
  // Sibling custom callbacks could rewrite the temporary object before the target is checked.
  for (const [name, field] of fields) {
    if (name === '__proto__' || !plainStringSchema(field, library, checker)) return;
  }
  return { fields, library } as const;
}

function isThrowingValidation(method: string, awaited: boolean, library: 'joi' | 'zod') {
  if (library === 'joi') return awaited && method === 'validateAsync';
  return method === 'parse' || (awaited && method === 'parseAsync');
}

function matchesOriginalInput(
  input: Expression,
  fields: ReadonlyMap<string, Expression>,
  binding: SymbolAdapter,
  checker: CheckerAdapter,
) {
  const actual = objectFields(input, checker);
  if (!actual) return false;
  let matched = false;
  for (const [name, original] of actual) {
    if (name === '__proto__' || !ts.isIdentifier(original)) return false;
    if (fields.has(name) && symbolOf(original, checker) === binding) matched = true;
  }
  return matched;
}

// Throwing validation of a fresh object can prove one original const binding is a string before
// MongoDB sees it. It does not constrain the string's alphabet for any other type of sink.
function validatesOriginalString(
  value: Expression,
  checker: CheckerAdapter,
  program: ProgramAdapter | undefined,
): boolean {
  const binding = constantDestructuredBinding(value, checker);
  if (!binding) return false;
  const validation = priorValidationCall(value);
  if (!validation) return false;
  const { input, receiver, methodName, awaited } = validation;
  const schema = plainStringFields(receiver, checker);
  if (!schema || !isThrowingValidation(methodName, awaited, schema.library)) return false;
  return (
    matchesOriginalInput(input, schema.fields, binding, checker) && schemaUsesAreDirect(receiver, checker, program)
  );
}

export { validatesOriginalString };
