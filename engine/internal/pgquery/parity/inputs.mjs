import fs from 'node:fs';

export function statementTexts(files, splitStatements) {
  const statements = [];
  for (const file of files) {
    // The offsets must refer to the same text that was split, including BOM handling.
    const text = fs.readFileSync(file, 'utf8').replace(/^\uFEFF/, '');
    for (const range of splitStatements(text)) statements.push(text.slice(range.start, range.end));
  }
  return statements;
}

const mutations = [
  (text) => text.slice(0, Math.max(1, Math.floor(text.length * 0.6))),
  (text) => text.slice(0, Math.floor(text.length / 2)) + ' ) ' + text.slice(Math.floor(text.length / 2)),
  (text) => 'SELEC ' + text,
  (text) => text + ' ,',
  (text) => text.slice(0, Math.floor(text.length / 3)) + " 'é€ " + text.slice(Math.floor(text.length / 3)),
  (text) => text.replace(/\s+/, ' ( '),
];

export function invalidInputs(statements, limit, parse) {
  const invalid = new Set();
  // Rotate independently of the statement count so each statement can exercise every mutation.
  for (let round = 0; round < mutations.length; round++) {
    for (const [index, statement] of statements.entries()) {
      if (invalid.size >= limit) return [...invalid];
      const mutated = mutations[(round + index) % mutations.length](statement);
      if (invalid.has(mutated) || mutated.trim() === '' || mutated.includes('\0')) continue;
      if (parse(mutated).error !== undefined) invalid.add(mutated);
    }
  }
  return [...invalid];
}
