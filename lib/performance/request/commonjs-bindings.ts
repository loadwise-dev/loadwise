// Module bindings as older CommonJS code writes them: `var fs = require('fs')`, or a `require` of a
// package whose types are not installed.
import { ts } from '../../shared/analysis/compiler.js';
import { referencesOf, resolveRequiredModule, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import type { BindingElement, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// A `const`, or a `var` or `let` that nothing in its file assigns again, keeps the value it starts with.
function keepsInitialValue(
  variable: VariableDeclaration,
  binding: VariableDeclaration | BindingElement,
  checker: CheckerAdapter,
): boolean {
  if (hasBitFlag(variable.parent.flags, ts.NodeFlags.Const)) return true;
  if (!ts.isIdentifier(binding.name)) return false;
  return referencesOf(binding.name, binding.getSourceFile(), checker).every(
    (reference) => !ts.isAssignmentTarget(reference),
  );
}

// The module behind `const bcrypt = require('bcrypt')` or `var { hashSync } = require('bcrypt')`.
function requiredModuleOf(declaration: Node, checker: CheckerAdapter): string | undefined {
  const binding =
    ts.isBindingElement(declaration) && ts.isObjectBindingPattern(declaration.parent) ? declaration : undefined;
  const variable = binding ? binding.parent.parent : declaration;
  if (!ts.isVariableDeclaration(variable) || !variable.initializer) return;
  const module = resolveRequiredModule(unwrapExpression(variable.initializer), checker)?.module;
  return module !== undefined && keepsInitialValue(variable, binding ?? variable, checker) ? module : undefined;
}

export { keepsInitialValue, requiredModuleOf };
