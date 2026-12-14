import path from 'node:path';
import type { Expression, Node, SourceFile } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { importedFrom } from '../security/bindings.js';
import type { CheckerAdapter, Finding, ProgramAdapter } from '../shared/types.js';
import { walkNodes } from '../reliability/walk.js';
import { fileKey } from '../shared/system/file-key.js';

import { isFrameHead } from './frame-head.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';

function defaultComponent(file: SourceFile, checker: CheckerAdapter): Node | undefined {
  for (const statement of file.statements) {
    if (
      (ts.isClassDeclaration(statement) || ts.isFunctionDeclaration(statement)) &&
      statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.DefaultKeyword)
    )
      return statement;
    if (!ts.isExportAssignment(statement) || !ts.isIdentifier(statement.expression)) continue;
    const declaration = checker.getSymbolAtLocation(statement.expression)?.valueDeclaration;
    if (!declaration || declaration.getSourceFile() !== file) return;
    if (ts.isClassDeclaration(declaration) || ts.isFunctionDeclaration(declaration)) return declaration;
    if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
    const initializer = declaration.initializer;
    if (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer)) return initializer;
    if (!ts.isCallExpression(initializer)) return;
    const wrapper = importedFrom(initializer.expression, checker);
    const render = initializer.arguments[0];
    if (wrapper?.module !== 'react' || wrapper.exported !== 'forwardRef' || !render || !ts.isFunctionExpression(render))
      return;
    const [returned] = render.body.statements;
    if (render.body.statements.length !== 1 || !ts.isReturnStatement(returned) || !returned.expression) return;
    const element = ts.skipOuterExpressions(returned.expression);
    if (!ts.isJsxSelfClosingElement(element) || !ts.isIdentifier(element.tagName)) return;
    const inner = checker.getSymbolAtLocation(element.tagName)?.valueDeclaration;
    if (inner?.getSourceFile() === file && (ts.isClassDeclaration(inner) || ts.isFunctionDeclaration(inner)))
      return inner;
  }
}

function belongsToComponent(node: Node, component: Node): boolean {
  for (let parent = node.parent; parent && parent !== component; parent = parent.parent) {
    if (ts.isFunctionDeclaration(parent) || ts.isClassLike(parent)) return false;
    if ((ts.isFunctionExpression(parent) || ts.isArrowFunction(parent)) && ts.isVariableDeclaration(parent.parent))
      return false;
  }
  return true;
}

const viewportRule = 'a11y-viewport-zoom-disabled';
const sourceExtension = /\.[cm]?[jt]sx?$/i;

function relativeFrameSource(module: string, sourceFile: SourceFile, program: ProgramAdapter): SourceFile | undefined {
  const target = fileKey(path.resolve(path.dirname(sourceFile.fileName), module)).replace(sourceExtension, '');
  const index = sourceExtension.test(module) ? undefined : path.join(target, 'index');
  let directoryEntry: SourceFile | undefined;
  for (const candidate of program.getSourceFiles?.() ?? []) {
    const key = fileKey(candidate.fileName).replace(sourceExtension, '');
    if (key === target) return candidate;
    if (key === index) directoryEntry ??= candidate;
  }
  return directoryEntry;
}

function isFrameModule(module: string, sourceFile: SourceFile, program: ProgramAdapter): boolean {
  if (module === 'react-frame-component') return true;
  if (!module.startsWith('.')) return false;
  const implementation = relativeFrameSource(module, sourceFile, program);
  if (!implementation || !implementation.text.includes('iframe')) return false;
  const checker = program.getTypeChecker();
  const component = defaultComponent(implementation, checker);
  if (!component) return false;
  let hasIframe = false;
  let rendersHead = false;
  walkNodes(component, (node) => {
    if (!belongsToComponent(node, component)) return;
    if (
      (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) &&
      ts.isIdentifier(node.tagName) &&
      node.tagName.text === 'iframe'
    )
      hasIframe = true;
    if (!ts.isCallExpression(node) || node.arguments.length < 2) return;
    const [head, container] = node.arguments;
    if (!ts.isIdentifier(head) || head.text !== 'head' || !isFrameHead(container, component, checker)) return;
    const render = importedFrom(node.expression, checker);
    if (
      (render?.module === 'react-dom' && render.exported === 'createPortal') ||
      (render?.module === 'preact' && render.exported === 'render')
    )
      rendersHead = true;
  });
  return hasIframe && rendersHead;
}

// Common head slots contain a JSX literal, a local fragment variable, or a local method/component result.
function headSource(value: Expression, checker: CheckerAdapter, sourceFile: SourceFile): Node | undefined {
  const expression = ts.skipOuterExpressions(value);
  if (
    ts.isJsxSelfClosingElement(expression) &&
    ts.isIdentifier(expression.tagName) &&
    expression.tagName.text === 'meta'
  )
    return expression;
  const reference = ts.isCallExpression(expression)
    ? expression.expression
    : ts.isJsxSelfClosingElement(expression)
      ? expression.tagName
      : expression;
  const name = ts.isPropertyAccessExpression(reference) ? reference.name : reference;
  if (!ts.isIdentifier(name)) return expression;
  const declaration = checker.getSymbolAtLocation(name)?.declarations?.[0];
  if (!declaration || declaration.getSourceFile() !== sourceFile) return;
  // A value also consumed by ordinary page code is not exclusively a frame head.
  let shared = false;
  walkNodes(sourceFile, (use) => {
    if (shared || use === name || use.parent === declaration || !ts.isIdentifier(use) || use.text !== name.text) return;
    if (checker.getSymbolAtLocation(use)?.declarations?.includes(declaration)) shared = true;
  });
  if (shared) return;
  if (ts.isVariableDeclaration(declaration) && hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const))
    return declaration.initializer;
  if (ts.isMethodDeclaration(declaration) || ts.isFunctionDeclaration(declaration)) {
    const returned = declaration.body?.statements.filter(ts.isReturnStatement);
    if (returned?.length === 1) return returned[0].expression;
  }
}

function contextualizeFrameViewports(findings: Finding[], sourceFile: SourceFile, program: ProgramAdapter): void {
  const viewports = findings.filter((finding) => finding.ruleId === viewportRule);
  if (!viewports.length || !sourceFile.text.includes('head')) return;
  const checker = program.getTypeChecker();
  const headSources: Node[] = [];
  walkNodes(sourceFile, (node) => {
    if (!ts.isJsxAttribute(node) || node.name.getText(sourceFile) !== 'head') return;
    const owner = node.parent.parent.tagName;
    const binding = importedFrom(owner, checker);
    if (binding?.exported !== 'default' || !isFrameModule(binding.module, sourceFile, program)) return;
    const value = node.initializer;
    if (!value || !ts.isJsxExpression(value) || !value.expression) return;
    const head = headSource(value.expression, checker, sourceFile);
    if (head) headSources.push(head);
  });
  for (const finding of viewports) {
    if (!finding.line || !finding.column) continue;
    const position = sourceFile.getPositionOfLineAndCharacter(finding.line - 1, finding.column - 1);
    if (!headSources.some((head) => head.pos <= position && position < head.end)) continue;
    finding.contextualReason = 'This viewport declaration is supplied to a frame component’s head.';
    finding.message +=
      ' This head is passed to a frame component. Check the embedded document independently of its host page.';
  }
}

export { contextualizeFrameViewports };
