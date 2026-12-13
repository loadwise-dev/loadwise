// Import, require, export, and local-binding resolution helpers for framework request handlers.
import { ts } from '../../shared/analysis/compiler.js';
import { bindingScopeOf, findLexicalDeclaration } from '../../security/lexical-declaration.js';
import type {
  ArrayLiteralExpression,
  BindingName,
  Declaration,
  Expression,
  FunctionDeclaration,
  FunctionLikeDeclaration,
  Identifier,
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyAssignment,
  PropertyName,
  ShorthandPropertyAssignment,
  SourceFile,
  VariableDeclaration,
} from 'typescript';

interface FrameworkImport {
  module: string;
  imported: string;
  typeOnly: boolean;
  isTopLevelDeclaration?: boolean;
  declaration?: VariableDeclaration;
}

interface HandlerBindings {
  /** Handlers a registration names, keyed by the scope that owns the name. */
  byName: Map<Node, Map<string, Identifier[]>>;
  /** Handlers a registration reaches through a property access (`handlers.list`), which has no name. */
  viaMember: Set<FunctionLikeDeclaration>;
}

const fileImports = new WeakMap<SourceFile, Map<string, FrameworkImport>>();

function hasNamedExportModifier(declaration: Declaration): boolean {
  const flags = ts.getCombinedModifierFlags(declaration);
  return (flags & (ts.ModifierFlags.Export | ts.ModifierFlags.Default)) === ts.ModifierFlags.Export;
}

function handlerDeclaration(fn: FunctionLikeDeclaration): FunctionDeclaration | VariableDeclaration | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn;
  let value: Node = fn;
  while (value.parent && ts.skipOuterExpressions(value.parent) === fn) value = value.parent;
  const declaration = value.parent;
  if (ts.isVariableDeclaration(declaration) && declaration.initializer === value) return declaration;
}

// Value exports can use the local declaration name or publish it under an alias.
function exportedNames(declaration: FunctionDeclaration | VariableDeclaration): string[] {
  const name = declaration.name;
  if (!name || !ts.isIdentifier(name)) return [];
  const result = hasNamedExportModifier(declaration) ? [name.text] : [];
  const statement = ts.isFunctionDeclaration(declaration) ? declaration : declaration.parent.parent;
  const file = statement.parent;
  if (!ts.isSourceFile(file)) return result;
  for (const item of file.statements) {
    if (!ts.isExportDeclaration(item) || item.isTypeOnly || item.moduleSpecifier) continue;
    const clause = item.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const specifier of clause.elements) {
      if (!specifier.isTypeOnly && (specifier.propertyName ?? specifier.name).text === name.text)
        result.push(specifier.name.text);
    }
  }
  return result;
}

function handlerExportNames(fn: FunctionLikeDeclaration): string[] {
  const declaration = handlerDeclaration(fn);
  return declaration ? exportedNames(declaration) : [];
}

function isAssignmentOperator(kind: number): boolean {
  return kind >= ts.SyntaxKind.FirstAssignment && kind <= ts.SyntaxKind.LastAssignment;
}

function targetAssignsName(target: Node, name: string, scope: Node): boolean {
  const value = ts.skipOuterExpressions(target);
  if (ts.isIdentifier(value)) return value.text === name && bindingScopeOf(value) === scope;
  if (ts.isObjectLiteralExpression(value)) {
    return value.properties.some((prop) => {
      if (ts.isShorthandPropertyAssignment(prop)) return prop.name.text === name && bindingScopeOf(prop.name) === scope;
      if (ts.isPropertyAssignment(prop)) return targetAssignsName(prop.initializer, name, scope);
      return ts.isSpreadAssignment(prop) && targetAssignsName(prop.expression, name, scope);
    });
  }
  if (ts.isArrayLiteralExpression(value)) {
    return value.elements.some((element) =>
      ts.isSpreadElement(element)
        ? targetAssignsName(element.expression, name, scope)
        : targetAssignsName(element, name, scope),
    );
  }
  return false;
}

// A `var` may be declared again with a new value, which assigns to the same binding as `x = v`.
function bindingIdentifier(name: BindingName, target: string): Identifier | undefined {
  if (ts.isIdentifier(name)) return name.text === target ? name : undefined;
  for (const element of name.elements) {
    if (ts.isOmittedExpression(element)) continue;
    const found = bindingIdentifier(element.name, target);
    if (found) return found;
  }
}

function redeclaresName(node: Node, name: string, scope: Node, afterPos: number): boolean {
  if (!ts.isVariableDeclarationList(node) || node.flags & ts.NodeFlags.BlockScoped) return false;
  return node.declarations.some((declaration) => {
    const bound = declaration.initializer && bindingIdentifier(declaration.name, name);
    // A nested function's `var` is a different binding, so it says nothing about this one.
    return !!bound && declaration.getStart() >= afterPos && bindingScopeOf(bound) === scope;
  });
}

interface DeclaredFunction {
  name: string;
  /** The identifier that declares the binding a call has to reach to invoke the function. */
  boundTo: Identifier;
}

// The name a function value is declared with, when a declaration outside it names what calls it. A
// function expression's own name is visible only inside its body, so a call to it only recurses.
function declaredFunction(node: Node): DeclaredFunction | undefined {
  if (ts.isFunctionDeclaration(node)) return node.name ? { name: node.name.text, boundTo: node.name } : undefined;
  if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) return undefined;
  // A function expression or arrow function bound to a variable is called by that variable's name.
  let value: Node = node;
  while (value.parent && ts.isOuterExpression(value.parent)) value = value.parent;
  const declaration = value.parent;
  if (ts.isVariableDeclaration(declaration) && declaration.initializer === value && ts.isIdentifier(declaration.name))
    return { name: declaration.name.text, boundTo: declaration.name };
}

// A call to `name` in the scope that is evaluated before the read. Calls inside nested function
// bodies are not visited, since those bodies may not have run yet.
function calledBefore(scope: Node, name: string, beforePos: number): boolean {
  let called = false;
  (function visit(node: Node): void {
    if (called || node.getStart() >= beforePos) return;
    if (node !== scope && ts.isFunctionLike(node)) return;
    if (
      ts.isCallExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === name &&
      bindingScopeOf(node.expression) === scope
    ) {
      called = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return called;
}

// A nested function body runs only once something invokes it, so a write there is deferred. An
// immediately invoked function or a local function called before the read does run.
function runsBeforeRead(node: Node, scope: Node, beforePos: number): boolean {
  let outer: Node = node;
  while (outer.parent && ts.isOuterExpression(outer.parent)) outer = outer.parent;
  const call = outer.parent;
  if (call && ts.isCallExpression(call) && call.expression === outer && call.getStart() < beforePos) return true;
  const declared = declaredFunction(node);
  if (!declared) return false;
  // The call has to name the binding that declares the function, which is not the scanned scope when
  // a block declares the function.
  const bindingScope = bindingScopeOf(declared.boundTo) ?? scope;
  return calledBefore(bindingScope, declared.name, beforePos);
}

function hasReassignmentBetween(scope: Node, name: string, afterPos: number, beforePos: number): boolean {
  let reassigned = false;
  (function visit(node: Node): void {
    if (reassigned || node.getStart() >= beforePos || node.getEnd() <= afterPos) return;
    // Deferred writes say nothing about the value the read sees.
    if (node !== scope && ts.isFunctionLike(node) && !runsBeforeRead(node, scope, beforePos)) return;
    if (redeclaresName(node, name, scope, afterPos)) {
      reassigned = true;
      return;
    }
    if (
      ts.isBinaryExpression(node) &&
      isAssignmentOperator(node.operatorToken.kind) &&
      targetAssignsName(node.left, name, scope)
    ) {
      reassigned = true;
      return;
    }
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      targetAssignsName(node.operand, name, scope)
    ) {
      reassigned = true;
      return;
    }
    if (
      (ts.isForOfStatement(node) || ts.isForInStatement(node)) &&
      !ts.isVariableDeclarationList(node.initializer) &&
      targetAssignsName(node.initializer, name, scope)
    ) {
      reassigned = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return reassigned;
}

function findVariableDeclarationInScope(scope: Node, name: string): VariableDeclaration | undefined {
  const statements = ts.isCaseBlock(scope)
    ? scope.clauses.flatMap((clause) => clause.statements)
    : ts.isBlock(scope) || ts.isModuleBlock(scope) || ts.isSourceFile(scope)
      ? scope.statements
      : [];
  for (const statement of statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const decl of statement.declarationList.declarations) {
      if (ts.isIdentifier(decl.name) && decl.name.text === name) return decl;
    }
  }
}

function nonReassignedInitializer(identifier: Identifier): Expression | undefined {
  const lexical = findLexicalDeclaration(identifier);
  if (lexical?.kind === 'const') return ts.skipOuterExpressions(lexical.initializer);
  const scope = bindingScopeOf(identifier);
  if (!scope) return;
  const decl = findVariableDeclarationInScope(scope, identifier.text);
  if (!decl?.initializer || decl.getStart() >= identifier.getStart()) return;
  if (hasReassignmentBetween(scope, identifier.text, decl.getEnd(), identifier.getStart())) return;
  return ts.skipOuterExpressions(decl.initializer);
}

// The name a property declares without evaluating it, or undefined when only runtime evaluation
// knows it.
function staticPropertyName(name: PropertyName): string | undefined {
  if (ts.isIdentifier(name) || ts.isStringLiteralLike(name) || ts.isNumericLiteral(name)) return name.text;
  if (ts.isComputedPropertyName(name) && ts.isStringLiteralLike(name.expression)) return name.expression.text;
}

// The member a property read gets: the last property with that name, unless a later spread or
// computed name could replace it, which this file cannot resolve.
function effectiveProperty(
  object: ObjectLiteralExpression,
  name: string,
): MethodDeclaration | PropertyAssignment | ShorthandPropertyAssignment | 'unknown' | undefined {
  for (let index = object.properties.length - 1; index >= 0; index -= 1) {
    const property = object.properties[index];
    if (ts.isSpreadAssignment(property)) return 'unknown';
    const key = staticPropertyName(property.name);
    if (key === undefined) return 'unknown';
    if (key !== name) continue;
    if (
      ts.isMethodDeclaration(property) ||
      ts.isPropertyAssignment(property) ||
      ts.isShorthandPropertyAssignment(property)
    )
      return property;
    // A getter or setter with this name decides what a read hands back.
    return 'unknown';
  }
  return undefined;
}

// `handlers.list = other`: a write to the member between the object literal and the registration
// replaces the callback the registration reaches.
function memberWriteTarget(target: Node, owner: Identifier, scope: Node, name: string): boolean {
  const value = ts.skipOuterExpressions(target);
  if (ts.isPropertyAccessExpression(value)) {
    return (
      ts.isIdentifier(value.expression) &&
      value.expression.text === owner.text &&
      bindingScopeOf(value.expression) === scope &&
      value.name.text === name
    );
  }
  if (!ts.isElementAccessExpression(value) || !ts.isIdentifier(value.expression)) return false;
  if (value.expression.text !== owner.text || bindingScopeOf(value.expression) !== scope) return false;
  const key = value.argumentExpression;
  // A computed key may be this member.
  return !key || !ts.isStringLiteralLike(key) || key.text === name;
}

function hasMemberWriteBetween(
  scope: Node,
  owner: Identifier,
  name: string,
  afterPos: number,
  beforePos: number,
): boolean {
  let written = false;
  (function visit(node: Node): void {
    if (written || node.getStart() >= beforePos || node.getEnd() <= afterPos) return;
    // A member write in a function body that has not run does not replace the callback.
    if (node !== scope && ts.isFunctionLike(node) && !runsBeforeRead(node, scope, beforePos)) return;
    if (
      ts.isBinaryExpression(node) &&
      isAssignmentOperator(node.operatorToken.kind) &&
      memberWriteTarget(node.left, owner, scope, name)
    ) {
      written = true;
      return;
    }
    if (ts.isDeleteExpression(node) && memberWriteTarget(node.expression, owner, scope, name)) {
      written = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return written;
}

// `middleware[0] = other`: a write to an element replaces a callback the shared array held.
function elementWriteTarget(target: Node, owner: Identifier, scope: Node): boolean {
  const value = ts.skipOuterExpressions(target);
  return (
    ts.isElementAccessExpression(value) &&
    ts.isIdentifier(value.expression) &&
    value.expression.text === owner.text &&
    bindingScopeOf(value.expression) === scope
  );
}

function hasElementWriteBetween(scope: Node, owner: Identifier, afterPos: number, beforePos: number): boolean {
  let written = false;
  (function visit(node: Node): void {
    if (written || node.getStart() >= beforePos || node.getEnd() <= afterPos) return;
    // A write in a function body that has not run does not replace the callback.
    if (node !== scope && ts.isFunctionLike(node) && !runsBeforeRead(node, scope, beforePos)) return;
    if (
      ts.isBinaryExpression(node) &&
      isAssignmentOperator(node.operatorToken.kind) &&
      elementWriteTarget(node.left, owner, scope)
    ) {
      written = true;
      return;
    }
    if (ts.isDeleteExpression(node) && elementWriteTarget(node.expression, owner, scope)) {
      written = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return written;
}

// `router.get('/users', handlers.list)`: the callback is a member of an object literal this module
// declares. An imported object is another file's, so it stays unresolved.
function recordMemberHandler(access: PropertyAccessExpression, handlers: HandlerBindings): void {
  const owner = ts.isIdentifier(access.expression) ? access.expression : undefined;
  const object = owner && nonReassignedInitializer(owner);
  if (!owner || !object || !ts.isObjectLiteralExpression(object)) return;
  const scope = bindingScopeOf(owner);
  const declaration = object.parent;
  if (
    scope &&
    ts.isVariableDeclaration(declaration) &&
    hasMemberWriteBetween(scope, owner, access.name.text, declaration.getEnd(), access.getStart())
  )
    return;
  const property = effectiveProperty(object, access.name.text);
  if (!property || property === 'unknown') return;
  if (ts.isMethodDeclaration(property)) {
    handlers.viaMember.add(property);
    return;
  }
  const initializer = ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : property.name;
  if (ts.isIdentifier(initializer)) recordNamedHandler(initializer, handlers);
  else if (ts.isFunctionLike(initializer)) handlers.viaMember.add(initializer);
}

interface HandlerExpansion {
  /** Array initializers whose elements are being read now, so a cyclic initializer stops. */
  active: Set<Node>;
  /** Array initializers already expanded to the values they reach, keyed by registration read. */
  expanded: Map<Node, Map<number, Expression[]>>;
}

const handlerExpansions = new WeakMap<HandlerBindings, HandlerExpansion>();

function handlerExpansionOf(handlers: HandlerBindings): HandlerExpansion {
  let expansion = handlerExpansions.get(handlers);
  if (!expansion) {
    expansion = { active: new Set(), expanded: new Map() };
    handlerExpansions.set(handlers, expansion);
  }
  return expansion;
}

// The handler values an array initializer reaches, expanded once however often a repeated array
// shares its elements, and not at all once a cyclic initializer comes back to itself.
function arrayHandlerValues(
  array: ArrayLiteralExpression,
  handlers: HandlerBindings,
  readPos: number,
): readonly Expression[] {
  const expansion = handlerExpansionOf(handlers);
  const cached = expansion.expanded.get(array)?.get(readPos);
  if (cached) return cached;
  if (expansion.active.has(array)) return [];
  expansion.active.add(array);
  const reached = new Set<Expression>();
  for (const element of array.elements) collectHandlerValues(element, handlers, reached, readPos);
  expansion.active.delete(array);
  const values = [...reached];
  const positions = expansion.expanded.get(array) ?? new Map<number, Expression[]>();
  positions.set(readPos, values);
  expansion.expanded.set(array, positions);
  return values;
}

function collectHandlerValues(
  argument: Expression | undefined,
  handlers: HandlerBindings,
  reached: Set<Expression>,
  readPos: number,
): void {
  if (!argument) return;
  const value = ts.skipOuterExpressions(argument);
  if (ts.isArrayLiteralExpression(value)) {
    for (const element of arrayHandlerValues(value, handlers, readPos)) reached.add(element);
    return;
  }
  if (ts.isPropertyAccessExpression(value)) {
    reached.add(value);
    return;
  }
  if (!ts.isIdentifier(value)) return;
  // A local array of callbacks reaches the registration through its elements, unless a write the
  // registration sees replaces them after the initializer ran.
  const initializer = nonReassignedInitializer(value);
  if (initializer && ts.isArrayLiteralExpression(initializer)) {
    const scope = bindingScopeOf(value);
    if (!scope || !hasElementWriteBetween(scope, value, initializer.getEnd(), readPos))
      for (const element of arrayHandlerValues(initializer, handlers, readPos)) reached.add(element);
    return;
  }
  reached.add(value);
}

function recordHandlerValue(value: Expression, handlers: HandlerBindings): void {
  if (ts.isPropertyAccessExpression(value)) {
    recordMemberHandler(value, handlers);
    return;
  }
  if (!ts.isIdentifier(value)) return;
  const scope = bindingScopeOf(value);
  if (!scope) return;
  const names = handlers.byName.get(scope) ?? new Map<string, Identifier[]>();
  const refs = names.get(value.text) ?? [];
  refs.push(value);
  names.set(value.text, refs);
  handlers.byName.set(scope, names);
}

function recordNamedHandler(argument: Expression | undefined, handlers: HandlerBindings): void {
  if (!argument) return;
  const reached = new Set<Expression>();
  collectHandlerValues(argument, handlers, reached, argument.getStart());
  for (const value of reached) recordHandlerValue(value, handlers);
}

function namedHandlerBindings(
  file: SourceFile,
  cache: WeakMap<SourceFile, HandlerBindings>,
  collect: (node: Node, bindings: HandlerBindings) => void,
): HandlerBindings {
  const known = cache.get(file);
  if (known) return known;
  const bindings: HandlerBindings = { byName: new Map(), viaMember: new Set() };
  const visit = (node: Node): void => {
    collect(node, bindings);
    ts.forEachChild(node, visit);
  };
  visit(file);
  cache.set(file, bindings);
  return bindings;
}

function isRegisteredLocal(fn: FunctionLikeDeclaration, bindings: HandlerBindings): boolean {
  const declaration = handlerDeclaration(fn);
  const name = declaration?.name;
  if (!name || !ts.isIdentifier(name)) return false;
  const scope = bindingScopeOf(name);
  const refs = scope ? bindings.byName.get(scope)?.get(name.text) : undefined;
  if (!scope || !refs?.length) return false;
  // A function declaration can be reassigned or replaced by a `var` of the same name like a
  // variable. The declaration hoists to the start of the scope, so any write that runs between the
  // scope entry and the registration replaces the callback it reaches, whether it is written above
  // or below the declaration.
  if (ts.isFunctionDeclaration(declaration))
    return refs.some((ref) => !hasReassignmentBetween(scope, name.text, scope.getStart() - 1, ref.getStart()));
  if (!ts.isVariableDeclaration(declaration) || declaration.parent.flags & ts.NodeFlags.Const) return true;
  return refs.some(
    (ref) =>
      declaration.getStart() < ref.getStart() &&
      !hasReassignmentBetween(scope, name.text, declaration.getEnd(), ref.getStart()),
  );
}

/** Whether a registration in this file names `fn`, directly or through an object member. */
function isRegisteredHandler(fn: FunctionLikeDeclaration, bindings: HandlerBindings): boolean {
  return bindings.viaMember.has(fn) || isRegisteredLocal(fn, bindings);
}

function requireModuleSpecifier(node: Expression): string | undefined {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isCallExpression(value) || value.arguments.length !== 1) return;
  if (!ts.isIdentifier(value.expression) || value.expression.text !== 'require') return;
  const [specifier] = value.arguments;
  if (ts.isStringLiteralLike(specifier)) return specifier.text;
}

function setRequireBinding(
  found: Map<string, FrameworkImport>,
  localName: string,
  module: string,
  imported: string,
  declaration: VariableDeclaration,
): void {
  found.set(localName, { module, imported, typeOnly: false, isTopLevelDeclaration: true, declaration });
}

function recordRequireDeclaration(decl: VariableDeclaration, found: Map<string, FrameworkImport>): void {
  if (!decl.initializer) return;
  const init = ts.skipOuterExpressions(decl.initializer);
  if (ts.isIdentifier(decl.name)) {
    const direct = requireModuleSpecifier(init);
    if (direct) return setRequireBinding(found, decl.name.text, direct, '*', decl);
    if (ts.isPropertyAccessExpression(init)) {
      const fromProp = requireModuleSpecifier(init.expression);
      if (fromProp) setRequireBinding(found, decl.name.text, fromProp, init.name.text, decl);
    }
    return;
  }
  if (!ts.isObjectBindingPattern(decl.name)) return;
  const module = requireModuleSpecifier(init);
  if (!module) return;
  for (const element of decl.name.elements) {
    if (element.dotDotDotToken || !ts.isIdentifier(element.name)) continue;
    const key = element.propertyName ?? element.name;
    if (ts.isIdentifier(key)) setRequireBinding(found, element.name.text, module, key.text, decl);
  }
}

function importBindings(file: SourceFile): Map<string, FrameworkImport> {
  const cached = fileImports.get(file);
  if (cached) return cached;
  const found = new Map<string, FrameworkImport>();
  for (const statement of file.statements) {
    if (ts.isVariableStatement(statement)) {
      for (const decl of statement.declarationList.declarations) recordRequireDeclaration(decl, found);
      continue;
    }
    if (
      ts.isImportEqualsDeclaration(statement) &&
      ts.isExternalModuleReference(statement.moduleReference) &&
      ts.isStringLiteralLike(statement.moduleReference.expression)
    ) {
      found.set(statement.name.text, {
        module: statement.moduleReference.expression.text,
        imported: '*',
        typeOnly: statement.isTypeOnly,
        isTopLevelDeclaration: true,
      });
      continue;
    }
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteralLike(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    if (!clause) continue;
    const module = statement.moduleSpecifier.text;
    const typeOnly = clause.isTypeOnly;
    if (clause.name) found.set(clause.name.text, { module, typeOnly, imported: 'default' });
    const bindings = clause.namedBindings;
    if (!bindings) continue;
    if (ts.isNamespaceImport(bindings)) {
      found.set(bindings.name.text, { module, typeOnly, imported: '*' });
      continue;
    }
    for (const entry of bindings.elements) {
      found.set(entry.name.text, {
        module,
        imported: (entry.propertyName ?? entry.name).text,
        typeOnly: typeOnly || entry.isTypeOnly,
      });
    }
  }
  fileImports.set(file, found);
  return found;
}

function importsFrom(file: SourceFile, pattern: RegExp): boolean {
  if (
    file.statements.some(
      (statement) =>
        ts.isImportDeclaration(statement) &&
        ts.isStringLiteralLike(statement.moduleSpecifier) &&
        pattern.test(statement.moduleSpecifier.text),
    )
  )
    return true;
  for (const binding of importBindings(file).values()) {
    if (pattern.test(binding.module)) return true;
  }
  return false;
}

function isFrameworkGlobal(identifier: Identifier): boolean {
  const name = identifier.text;
  if (importBindings(identifier.getSourceFile()).has(name) || findLexicalDeclaration(identifier)) return false;
  // Class names also occupy the value namespace for a constructor expression.
  for (let scope = identifier.parent; scope; scope = scope.parent) {
    if (ts.isClassExpression(scope) && scope.name?.text === name) return false;
    if (!ts.isSourceFile(scope) && !ts.isBlock(scope) && !ts.isModuleBlock(scope)) continue;
    if (scope.statements.some((statement) => ts.isClassDeclaration(statement) && statement.name?.text === name))
      return false;
  }
  return true;
}

function bindingOf(identifier: Identifier): FrameworkImport | undefined {
  const file = identifier.getSourceFile();
  const binding = importBindings(file).get(identifier.text);
  if (!binding) return;
  if (!binding.isTopLevelDeclaration) return findLexicalDeclaration(identifier) ? undefined : binding;
  if (bindingScopeOf(identifier) !== file) return undefined;
  const decl = binding.declaration;
  if (decl) {
    if (identifier.getStart() <= decl.getEnd()) return undefined;
    const isConst = ts.isVariableDeclarationList(decl.parent) && (decl.parent.flags & ts.NodeFlags.Const) !== 0;
    if (!isConst && hasReassignmentBetween(file, identifier.text, decl.getEnd(), identifier.getStart()))
      return undefined;
  }
  return binding;
}

function memberOf(namespace: Node, name: string): FrameworkImport | undefined {
  if (!ts.isIdentifier(namespace)) return;
  const binding = bindingOf(namespace);
  if (binding?.imported === '*') return { ...binding, imported: name };
}

function apiImport(callee: Expression): FrameworkImport | undefined {
  if (ts.isIdentifier(callee)) return bindingOf(callee);
  if (ts.isPropertyAccessExpression(callee)) return memberOf(callee.expression, callee.name.text);
}

export {
  apiImport,
  bindingOf,
  effectiveProperty,
  exportedNames,
  findVariableDeclarationInScope,
  handlerExportNames,
  hasNamedExportModifier,
  importBindings,
  importsFrom,
  isFrameworkGlobal,
  isRegisteredHandler,
  memberOf,
  namedHandlerBindings,
  nonReassignedInitializer,
  recordNamedHandler,
  staticPropertyName,
};
export type { HandlerBindings };
