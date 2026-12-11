// HTML element classification and tag-closure tables used by the template parser.
const voidElements: ReadonlySet<string> = new Set([
  'img',
  'input',
  'br',
  'meta',
  'link',
  'area',
  'base',
  'col',
  'embed',
  'hr',
  'param',
  'source',
  'track',
  'wbr',
]);

// Their content is text or code, never markup.
const rawTextElements: ReadonlySet<string> = new Set(['script', 'style', 'textarea', 'title']);
const foreignContentRoots: ReadonlySet<string> = new Set(['svg', 'math']);
const specialEndTagBoundaries: ReadonlySet<string> = new Set(
  (
    'address applet area article aside base basefont bgsound blockquote body br button caption center col colgroup ' +
    'dd details dir div dl dt embed fieldset figcaption figure footer form frame frameset h1 h2 h3 h4 h5 h6 head ' +
    'header hgroup hr html iframe img input keygen li link listing main marquee menu meta nav noembed noframes ' +
    'noscript object ol p param plaintext pre script search section select source style summary table tbody td ' +
    'template textarea tfoot th thead title tr track ul wbr xmp'
  ).split(' '),
);
const buttonScopeBoundaries = new Set([
  'applet',
  'caption',
  'html',
  'marquee',
  'object',
  'table',
  'td',
  'template',
  'th',
]);

const paragraphClosers = [
  'address',
  'article',
  'aside',
  'blockquote',
  'details',
  'div',
  'dl',
  'fieldset',
  'figure',
  'footer',
  'form',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'header',
  'hr',
  'main',
  'menu',
  'nav',
  'ol',
  'p',
  'pre',
  'section',
  'table',
  'ul',
];
const sectionGroup = ['td', 'th', 'tr', 'thead', 'tbody', 'tfoot'];

// Opening the key tag closes an open element named in the value, for the HTML omitted-end-tag cases.
const impliedClosures: ReadonlyMap<string, ReadonlySet<string>> = new Map([
  ['li', new Set(['li'])],
  ['dt', new Set(['dt', 'dd'])],
  ['dd', new Set(['dt', 'dd'])],
  ['td', new Set(['td', 'th'])],
  ['th', new Set(['td', 'th'])],
  ['tr', new Set(['td', 'th', 'tr'])],
  ['thead', new Set(sectionGroup)],
  ['tbody', new Set(sectionGroup)],
  ['tfoot', new Set(sectionGroup)],
  ['option', new Set(['option'])],
  ['optgroup', new Set(['option', 'optgroup'])],
  ...paragraphClosers.map((tag): [string, ReadonlySet<string>] => [tag, new Set(['p'])]),
]);

// Server-side markers that can sit between attributes inside a tag, with the closer that ends each.
const serverTagMarkers: readonly (readonly [string, string])[] = [
  ['{{', '}}'],
  ['{%', '%}'],
  ['{#', '#}'],
  ['<%', '%>'],
  ['<?', '?>'],
];

export {
  buttonScopeBoundaries,
  foreignContentRoots,
  impliedClosures,
  rawTextElements,
  serverTagMarkers,
  specialEndTagBoundaries,
  voidElements,
};
