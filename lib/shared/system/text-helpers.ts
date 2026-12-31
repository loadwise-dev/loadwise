/** The text with every regular-expression metacharacter escaped, so it matches literally. */
function escapeRegExp(text: string): string {
  return text.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

export { escapeRegExp };
