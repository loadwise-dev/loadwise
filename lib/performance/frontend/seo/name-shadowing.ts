// Whether a name inside a parsed config or route module still refers to its file-scope binding. These files are
// parsed on their own with the bundled compiler, so there is no checker to resolve the symbol.
import * as bundled from 'typescript';

function bindingDeclaresName(binding: bundled.BindingName, name: string): boolean {
  if (bundled.isIdentifier(binding)) return binding.text === name;
  return binding.elements.some(
    (element) => bundled.isBindingElement(element) && bindingDeclaresName(element.name, name),
  );
}

// Names the statements bind in their own scope, without descending into nested functions and blocks.
function blockDeclaresName(statements: readonly bundled.Statement[], name: string): boolean {
  return statements.some((statement) => {
    if (bundled.isVariableStatement(statement))
      return statement.declarationList.declarations.some((declaration) => bindingDeclaresName(declaration.name, name));
    if (bundled.isFunctionDeclaration(statement) || bundled.isClassDeclaration(statement))
      return statement.name?.text === name;
    return false;
  });
}

/** Whether an enclosing parameter, block declaration or catch binding shadows the file-scope binding of the name. */
function shadowsTopLevelName(identifier: bundled.Identifier, sourceFile: bundled.SourceFile): boolean {
  for (
    let current: bundled.Node | undefined = identifier.parent;
    current && current !== sourceFile;
    current = current.parent
  ) {
    if (
      bundled.isFunctionLike(current) &&
      current.parameters.some((parameter) => bindingDeclaresName(parameter.name, identifier.text))
    )
      return true;
    if (bundled.isBlock(current) && blockDeclaresName(current.statements, identifier.text)) return true;
    if (
      bundled.isCatchClause(current) &&
      current.variableDeclaration &&
      bindingDeclaresName(current.variableDeclaration.name, identifier.text)
    )
      return true;
  }
  return false;
}

export { shadowsTopLevelName };
