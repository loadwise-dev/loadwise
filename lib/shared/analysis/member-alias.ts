import { escapeRegExp } from '../system/text-helpers.js';

// Whether a text declares `const g = require('./x').name` or `const g = api['name']`: a declaration whose initializer
// reads the name as a member, not as a call, before the next semicolon. Declarations, member reads and semicolons are
// each found in one forward pass. A single lazy pattern scanned from every declaration to the next semicolon instead,
// which is quadratic in code written without semicolons.
function memberAliasMatcher(name: string): (text: string) => boolean {
  const escaped = escapeRegExp(name);
  const declarationSource = `(?:const|let|var)\\s+(?!${escaped}\\s*=)[A-Za-z_$][\\w$]*\\s*=`;
  const memberSource = `(?:\\.\\s*${escaped}|\\[\\s*['"\`]${escaped}['"\`]\\s*\\])(?![\\w$]|\\s*\\()`;
  return (text) => {
    const declarations = new RegExp(declarationSource, 'g');
    const members = new RegExp(memberSource, 'g');
    let nextDeclaration = declarations.exec(text);
    let latestDeclarationEnd = -1;
    let nextSemicolon = text.indexOf(';');
    let latestSemicolon = -1;
    for (let member = members.exec(text); member; member = members.exec(text)) {
      while (nextDeclaration && nextDeclaration.index + nextDeclaration[0].length <= member.index) {
        latestDeclarationEnd = nextDeclaration.index + nextDeclaration[0].length;
        nextDeclaration = declarations.exec(text);
      }
      while (nextSemicolon !== -1 && nextSemicolon < member.index) {
        latestSemicolon = nextSemicolon;
        nextSemicolon = text.indexOf(';', nextSemicolon + 1);
      }
      // When any earlier declaration reaches the read without a semicolon, the nearest one does too.
      if (latestDeclarationEnd >= 0 && latestSemicolon < latestDeclarationEnd) return true;
      // A name such as `'a.a'` can start another read inside this one.
      members.lastIndex = member.index + 1;
    }
    return false;
  };
}

export { memberAliasMatcher };
