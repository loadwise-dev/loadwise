// Which files hold the markup that the accessibility and performance checkers read.
import path from 'node:path';

const jinjaHtmlFile = /\.html?\.(?:jinja|jinja2|j2)$/i;

const markupSuffixes = new Set(['html', 'htm', 'vue', 'svelte', 'astro']);

function isMarkupFile(filename: string): boolean {
  return markupSuffixes.has(path.extname(filename).slice(1).toLowerCase()) || jinjaHtmlFile.test(filename);
}

/** Vue and Svelte components, any index.html and SvelteKit's src/app.html. */
function isPerfMarkupFile(file: string): boolean {
  const extension = path.extname(file).toLowerCase();
  if (extension === '.vue' || extension === '.svelte') return true;
  const name = path.basename(file).toLowerCase();
  return name === 'index.html' || (name === 'app.html' && path.basename(path.dirname(path.resolve(file))) === 'src');
}

export { markupSuffixes, isMarkupFile, isPerfMarkupFile };
