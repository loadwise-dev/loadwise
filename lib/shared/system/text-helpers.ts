/** The text with every regular-expression metacharacter escaped, so it matches literally. */
function escapeRegExp(text: string): string {
  return text.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/** The index of the newline that ends a SQL `--` comment starting at `index`, or the text length. */
function skipLineComment(text: string, index: number): number {
  const newline = text.indexOf('\n', index);
  return newline === -1 ? text.length : newline;
}

export { escapeRegExp, skipLineComment };
