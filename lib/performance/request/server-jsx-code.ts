// A JSX file usually renders in the browser, but some of its exports run only on the server: Remix and
// React Router loaders and actions, Next.js route handlers and server actions, and Next.js data functions.
import { ts } from '../../shared/analysis/compiler.js';
import { hasUseClientDirective } from '../../shared/analysis/execution-context.js';
import { hasNamedExportModifier } from './framework-handler-imports.js';
import { enclosingRequestHandler } from './request-handlers.js';
import type { Node } from 'typescript';

const jsxExtension = /\.[jt]sx$/i;
const nextDataFunctions = new Set(['getServerSideProps', 'getStaticProps', 'generateMetadata']);

// `export async function getServerSideProps() {}` or `export const getStaticProps = async () => {}`.
function isNextDataFunction(node: Node): boolean {
  if (ts.isFunctionDeclaration(node))
    return !!node.name && nextDataFunctions.has(node.name.text) && hasNamedExportModifier(node);
  if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) return false;
  const declaration = node.parent;
  return (
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer === node &&
    ts.isIdentifier(declaration.name) &&
    nextDataFunctions.has(declaration.name.text) &&
    hasNamedExportModifier(declaration)
  );
}

// `node` sits in a JSX file without `'use client'`, inside a request handler or a Next.js data function.
function runsOnServerInJsxFile(node: Node): boolean {
  const sourceFile = node.getSourceFile();
  if (!jsxExtension.test(sourceFile.fileName) || hasUseClientDirective(sourceFile)) return false;
  return enclosingRequestHandler(node) !== undefined || ts.findAncestor(node, isNextDataFunction) !== undefined;
}

export { runsOnServerInJsxFile };
