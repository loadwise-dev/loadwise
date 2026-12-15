import path from 'node:path';
import { requireReview, ts, calleeCall, indentationAt, nameTaken } from './helpers.js';
import { loadThenSaveShape, mentions } from '../orm/typeorm-updates.js';
import { schemaInventory } from '../schema/context.js';
import type {
  CallExpression,
  ClassDeclaration,
  ClassElement,
  CompilerOptions,
  Decorator,
  Expression,
  Identifier,
  ImportDeclaration,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  PropertyDeclaration,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';
import type { LoadThenSaveShape } from '../types/typeorm-save-shape.js';
import type { FixResult, SiteFixInput, TextEdit } from '../../shared/types.js';

/** A class and the file that declares it. */
interface ClassSource {
  klass: ClassDeclaration;
  sourceFile: SourceFile;
}

/** Reads a file by name; only the parsed source matters here. */
type SourceLoader = (fileName: string) => { sourceFile?: SourceFile } | null;

/** The where of the rewritten update(), with the import edits and soft-delete column it needs. */
interface LiveRowsWhere {
  text: string;
  edits: TextEdit[];
  column?: string;
}

type DeclaredRepository = PropertyDeclaration | ParameterDeclaration | VariableDeclaration;
type CallDecorator = Decorator & { expression: CallExpression };
type NamedProperty = PropertyDeclaration & { name: Identifier };

const resultNames = ['result', 'updateResult'];
// update() with a non-unique where would touch every matching row, so only a primary-key lookup is
// rewritten.
const uniqueKey = 'id';
const affectedNote = '`affected` is not reported by every database driver; confirm yours returns it.';
const splitNote =
  'save() wrote every change in one UPDATE; these are separate statements and no longer atomic, so a failure between them leaves the earlier ones applied. Run them in one transaction if that matters.';

function isSimpleWhere(where: Expression): where is ObjectLiteralExpression {
  if (!ts.isObjectLiteralExpression(where) || where.getText().includes('\n')) return false;
  const properties = where.properties;
  return (
    properties.some((property) => property.name?.getText() === uniqueKey) &&
    properties.every(
      (property) =>
        ts.isShorthandPropertyAssignment(property) ||
        (ts.isPropertyAssignment(property) &&
          ts.isIdentifier(property.name) &&
          !ts.isObjectLiteralExpression(property.initializer) &&
          !ts.isArrayLiteralExpression(property.initializer)),
    )
  );
}

function plannedStatements(shape: LoadThenSaveShape, whereText: string): string[] {
  const receiver = `await ${shape.repositoryText}`;
  const calls = shape.steps
    .filter((step) => step.kind !== 'set')
    .map((step) => `${receiver}.${step.kind}(${whereText}, '${step.field}', ${step.value?.getText() ?? '1'})`);
  const sets = shape.steps.filter((step) => step.kind === 'set');
  if (sets.length) {
    const assignments = sets.map((step) => {
      const value = step.value?.getText() ?? '';
      return value === step.field ? value : `${step.field}: ${value}`;
    });
    calls.push(`${receiver}.update(${whereText}, { ${assignments.join(', ')} })`);
  }
  return calls;
}

function hasNewlineOrDuplicate(shape: LoadThenSaveShape): boolean {
  const fields = shape.steps.map((step) => step.field);
  return new Set(fields).size !== fields.length || shape.steps.some((step) => step.value?.getText().includes('\n'));
}

function freeResultName(shape: LoadThenSaveShape): string | undefined {
  let container: Node = shape.saveStatement.parent;
  while (container.parent && !ts.isFunctionLike(container)) container = container.parent;
  return resultNames.find((candidate) => !mentions(container, candidate));
}

const notFoundErrorName = 'EntityNotFoundError';
const isNullName = 'IsNull';

// The entity class of the receiver: `users: Repository<User>`, `@InjectRepository(User) users` or
// `users = dataSource.getRepository(User)`.
function repositoryEntity(repositoryText: string, sourceFile: SourceFile): string | undefined {
  const name = repositoryText.split('.').at(-1);
  let entity: string | undefined;
  (function visit(node: Node): void {
    const declared = ts.isPropertyDeclaration(node) || ts.isParameter(node) || ts.isVariableDeclaration(node);
    if (declared && node.name.getText() === name) entity ??= declaredEntity(node);
    ts.forEachChild(node, visit);
  })(sourceFile);
  return entity;
}

function declaredEntity(declaration: DeclaredRepository): string | undefined {
  const { type, initializer } = declaration;
  if (type && ts.isTypeReferenceNode(type) && type.typeName.getText() === 'Repository') {
    const [argument] = type.typeArguments ?? [];
    if (argument && ts.isTypeReferenceNode(argument) && ts.isIdentifier(argument.typeName)) return argument.getText();
  }
  const injected = (ts.canHaveDecorators(declaration) ? ts.getDecorators(declaration) : undefined)?.find(
    (decorator): decorator is CallDecorator =>
      ts.isCallExpression(decorator.expression) && decorator.expression.expression.getText() === 'InjectRepository',
  );
  const [injectedClass] = injected?.expression.arguments ?? [];
  if (injectedClass && ts.isIdentifier(injectedClass)) return injectedClass.text;
  const created = initializer && ts.isAwaitExpression(initializer) ? initializer.expression : initializer;
  if (created && ts.isCallExpression(created) && ts.isPropertyAccessExpression(created.expression)) {
    const [entityClass] = created.arguments;
    if (created.expression.name.text === 'getRepository' && entityClass && ts.isIdentifier(entityClass))
      return entityClass.text;
  }
}

// Adds `name` to the `typeorm` import, or nothing when the file cannot import it that way.
function typeormImport(sourceFile: SourceFile, name: string): TextEdit[] | undefined {
  const declaration = sourceFile.statements.find(
    (statement: Statement): statement is ImportDeclaration =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      statement.moduleSpecifier.text === 'typeorm' &&
      !!statement.importClause?.namedBindings &&
      ts.isNamedImports(statement.importClause.namedBindings) &&
      !statement.importClause.isTypeOnly,
  );
  const namedBindings = declaration?.importClause?.namedBindings;
  if (!namedBindings || !ts.isNamedImports(namedBindings)) return;
  const { elements } = namedBindings;
  if (elements.some((element) => element.name.text === name && !element.propertyName)) return [];
  if (nameTaken(sourceFile, name) || !elements.length) return;
  const lastElement = elements[elements.length - 1];
  return [{ start: lastElement.end, end: lastElement.end, text: `, ${name}` }];
}

// --- Soft delete ----------------------------------------------------------- find*() skips
// soft-deleted rows but update() and increment() do not, so an entity with a @DeleteDateColumn (on
// itself or a base class) needs `column: IsNull()` in the where to keep finding the same rows.

const maxClassHops = 6;

function compilerOptionsFor(fileName: string): CompilerOptions {
  const configPath = ts.findConfigFile(path.dirname(fileName), ts.sys.fileExists);
  if (!configPath) return {};
  const compilerOptionsCache = schemaInventory()?.compilerOptions;
  const cachedOptions = compilerOptionsCache?.get(configPath);
  if (cachedOptions) return cachedOptions;
  const { config } = ts.readConfigFile(configPath, ts.sys.readFile);
  // Only the options matter (paths, baseUrl), so the include globs are not expanded.
  const host = { ...ts.sys, readDirectory: () => [] };
  const { options } = ts.parseJsonConfigFileContent(config ?? {}, host, path.dirname(configPath));
  compilerOptionsCache?.set(configPath, options);
  return options;
}

function resolvedSource(specifier: string, fromFile: string): string | undefined {
  const resolved = ts.resolveModuleName(specifier, fromFile, compilerOptionsFor(fromFile), ts.sys).resolvedModule;
  const file = resolved?.resolvedFileName;
  if (!resolved || !file || resolved.isExternalLibraryImport || file.endsWith('.d.ts')) return;
  return file;
}

// The class `className` declared in or re-exported by `fileName`, as { klass, sourceFile }.
function exportedClass(load: SourceLoader, fileName: string, className: string, hops: number): ClassSource | undefined {
  const sourceFile = hops > 0 ? load(fileName)?.sourceFile : undefined;
  if (!sourceFile) return;
  const klass = sourceFile.statements.find(
    (statement: Statement): statement is ClassDeclaration =>
      ts.isClassDeclaration(statement) && statement.name?.text === className,
  );
  if (klass) return { klass, sourceFile };
  for (const statement of sourceFile.statements) {
    if (
      !ts.isExportDeclaration(statement) ||
      !statement.moduleSpecifier ||
      !ts.isStringLiteral(statement.moduleSpecifier)
    )
      continue;
    const named =
      statement.exportClause && ts.isNamedExports(statement.exportClause) ? statement.exportClause : undefined;
    const element = named?.elements.find((candidate) => candidate.name.text === className);
    if (statement.exportClause && !element) continue;
    const target = resolvedSource(statement.moduleSpecifier.text, sourceFile.fileName);
    const found: ClassSource | undefined = target
      ? exportedClass(load, target, (element?.propertyName ?? element?.name)?.text ?? className, hops - 1)
      : undefined;
    if (found) return found;
  }
}

// The class a name refers to in `sourceFile`: declared there, or imported by name.
function classNamed(
  load: SourceLoader,
  sourceFile: SourceFile,
  className: string,
  hops: number,
): ClassSource | undefined {
  const local = exportedClass(() => ({ sourceFile }), sourceFile.fileName, className, 1);
  if (local) return local;
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const bindings = statement.importClause?.namedBindings;
    if (!bindings || !ts.isNamedImports(bindings)) continue;
    const element = bindings.elements.find((candidate) => candidate.name.text === className);
    if (!element) continue;
    const target = resolvedSource(statement.moduleSpecifier.text, sourceFile.fileName);
    return target ? exportedClass(load, target, (element.propertyName ?? element.name).text, hops) : undefined;
  }
}

function decoratorCalled(member: ClassElement, name: string): boolean {
  return (ts.canHaveDecorators(member) ? (ts.getDecorators(member) ?? []) : []).some((decorator: Decorator) => {
    const expression = ts.isCallExpression(decorator.expression)
      ? decorator.expression.expression
      : decorator.expression;
    return ts.isIdentifier(expression) && expression.text === name;
  });
}

// The soft-delete property of the entity: its name, null when the entity and its bases have none,
// or undefined when a class in the chain cannot be read.
function softDeleteColumn(
  load: SourceLoader,
  found: ClassSource | undefined,
  hops = maxClassHops,
): string | null | undefined {
  if (!found || hops <= 0) return;
  const column = found.klass.members.find(
    (member): member is NamedProperty =>
      ts.isPropertyDeclaration(member) && ts.isIdentifier(member.name) && decoratorCalled(member, 'DeleteDateColumn'),
  );
  if (column) return column.name.text;
  const base = found.klass.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
  if (!base) return null;
  if (!ts.isIdentifier(base.expression)) return;
  return softDeleteColumn(load, classNamed(load, found.sourceFile, base.expression.text, hops), hops - 1);
}

// The where for update(): the lookup's where, plus `column: IsNull()` when the entity is
// soft-deletable. Undefined when the entity cannot be read or the where already names the column.
function liveRowsWhere(
  shape: LoadThenSaveShape,
  where: ObjectLiteralExpression,
  sourceFile: SourceFile,
  load: SourceLoader,
): LiveRowsWhere | undefined {
  const entity = repositoryEntity(shape.repositoryText, sourceFile);
  const column = entity && softDeleteColumn(load, classNamed(load, sourceFile, entity, maxClassHops));
  if (column === null) return { text: where.getText(), edits: [] };
  if (!column || where.properties.some((property) => property.name?.getText() === column)) return;
  const edits = typeormImport(sourceFile, isNullName);
  if (!edits) return;
  const inner = where.getText().slice(1, -1).trim();
  const comma = where.properties.hasTrailingComma ? '' : ',';
  return { text: `{ ${inner}${comma} ${column}: ${isNullName}() }`, edits, column };
}

function affectedGuard(shape: LoadThenSaveShape, sourceFile: SourceFile, orFail: boolean) {
  const [guard] = shape.guards;
  if (!orFail && !(shape.guards.length === 1 && guard.throws && guard.index === shape.loadIndex + 1)) return;
  const result = freeResultName(shape);
  if (!result) return;
  if (!orFail) return { result, failure: guard.statement.thenStatement.getText(), importEdits: [] };
  const entity = repositoryEntity(shape.repositoryText, sourceFile);
  const importEdits = typeormImport(sourceFile, notFoundErrorName);
  if (!entity || !importEdits) return;
  const failure = `throw new ${notFoundErrorName}(${entity}, ${shape.where.getText()});`;
  return { result, failure, importEdits };
}

function loadThenSaveFix({ node, text, sourceFile, load }: SiteFixInput): FixResult | undefined {
  if (!node || text === undefined || !sourceFile) return;
  const call = calleeCall(node);
  const shape: LoadThenSaveShape | undefined = call && loadThenSaveShape(call);
  if (!shape?.steps.length) return;
  const where = shape.where;
  if (!isSimpleWhere(where)) return;
  const orFail = shape.method.endsWith('OrFail');
  if ((orFail && shape.guards.length) || hasNewlineOrDuplicate(shape)) return;
  const whereText = shape.where.getText();
  const firstStep = shape.steps[0].statement;
  const guardsFirst = shape.guards.every((guard) => guard.index < shape.statements.indexOf(firstStep));
  if (!guardsFirst) return;
  const guard = affectedGuard(shape, sourceFile, orFail);
  if (orFail && !guard) return;
  const rewriteFrom = shape.guards.length && !guard ? firstStep : shape.statement;
  // Once the lookup is gone, update() must skip the soft-deleted rows the lookup skipped.
  const updateWhere: LiveRowsWhere | undefined =
    rewriteFrom === shape.statement ? liveRowsWhere(shape, where, sourceFile, load) : { text: whereText, edits: [] };
  if (!updateWhere) return;
  const start = rewriteFrom.getStart();
  const end = shape.saveStatement.end;
  const replaced = text.slice(start, end);
  if (replaced.includes('//') || replaced.includes('/*')) return;
  const lines = plannedStatements(shape, updateWhere.text).map((statement) => `${statement};`);
  const split = lines.length > 1;
  if (guard) {
    lines[0] = `const ${guard.result} = ${lines[0]}`;
    lines.splice(1, 0, `if (!${guard.result}.affected) ${guard.failure}`);
  }
  const indentation = indentationAt(text, start);
  const eol = text.includes('\r\n') ? '\r\n' : '\n';
  const edits: TextEdit[] = [{ start, end, text: lines.join(`${eol}${indentation}`) }];
  const addedImports = [...(guard?.importEdits ?? []), ...updateWhere.edits];
  if (addedImports.length) edits.push(mergedImportEdit(addedImports));
  return updateFix(edits, split, !!guard, updateWhere.column);
}

function updateFix(edits: TextEdit[], split: boolean, checksAffected: boolean, column?: string): FixResult {
  const fix: FixResult = { edits };
  const notes: string[] = [];
  if (split) {
    fix.requiresReview = true;
    notes.push(splitNote);
  }
  if (checksAffected) notes.push(affectedNote);
  if (column) notes.push(`\`${column}: ${isNullName}()\` keeps soft-deleted rows out, as the lookup did.`);
  if (notes.length) fix.note = notes.join(' ');
  return fix;
}

// Both import additions insert after the same last name, so they become one edit.
function mergedImportEdit(edits: TextEdit[]): TextEdit {
  return { start: edits[0].start, end: edits[0].end, text: edits.map((edit: TextEdit) => edit.text).join('') };
}

export default {
  'typeorm-load-then-save': requireReview(
    'update() skips entity hooks, subscribers and cascades that load-then-save ran.',
    loadThenSaveFix,
  ),
};
