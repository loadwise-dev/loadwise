// Generic fix examples for the accessibility rules. Markup differs between JSX (`onClick`, `tabIndex`) and HTML, Vue,
// Svelte and Angular templates, so a rule lists both spellings.
import type { FixExample } from './types/fix-example.js';

interface MarkupChange {
  before: string;
  code: string;
}

interface AccessibilityExample {
  jsx: MarkupChange;
  html: MarkupChange;
  note: string;
}

function sharedMarkup(before: string, code: string, note: string): AccessibilityExample {
  return { jsx: { before, code }, html: { before, code }, note };
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const examples: Record<string, AccessibilityExample> = {
  'a11y-aria-hidden-focus': {
    jsx: { before: '<button aria-hidden="true">Close</button>', code: '<button>Close</button>' },
    html: { before: '<button aria-hidden="true">Close</button>', code: '<button>Close</button>' },
    note: 'Expose the control if it is interactive. If the entire region is inactive, consider making it inert.',
  },
  'a11y-aria-role-missing-checked': {
    jsx: {
      before: '<button type="button" role="switch">Alerts</button>',
      code: '<button type="button" role="switch" aria-checked={enabled}>Alerts</button>',
    },
    html: {
      before: '<button type="button" role="switch">Alerts</button>',
      code: '<button type="button" role="switch" aria-checked="false">Alerts</button>',
    },
    note: 'Keep aria-checked in sync with the actual state as the user toggles the switch.',
  },
  'a11y-button-missing-name': sharedMarkup(
    '<button type="button"><span aria-hidden="true">×</span></button>',
    '<button type="button" aria-label="Close"><span aria-hidden="true">×</span></button>',
    'Give the button visible text or a label that describes the action.',
  ),
  'a11y-button-missing-type': {
    jsx: {
      before: '<button onClick={save}>Save</button>',
      code: '<button type="button" onClick={save}>Save</button>',
    },
    html: {
      before: '<button onclick="save()">Save</button>',
      code: '<button type="button" onclick="save()">Save</button>',
    },
    note: 'Use type="submit" if the button should submit its form.',
  },
  'a11y-clickable-non-interactive': {
    jsx: {
      before: '<div onClick={open}>Open</div>',
      code: '<button type="button" onClick={open}>Open</button>',
    },
    html: {
      before: '<div onclick="open()">Open</div>',
      code: '<button type="button" onclick="open()">Open</button>',
    },
    note: 'A button works with the keyboard and screen readers without extra attributes.',
  },
  'a11y-competing-autofocus': {
    jsx: {
      before: '<div><button type="button" autoFocus>Save</button><button type="button" autoFocus>Cancel</button></div>',
      code: '<div><button type="button" autoFocus>Save</button><button type="button">Cancel</button></div>',
    },
    html: {
      before:
        '<html lang="en"><body><button type="button" autofocus>Save</button><button type="button" autofocus>Cancel</button></body></html>',
      code: '<html lang="en"><body><button type="button" autofocus>Save</button><button type="button">Cancel</button></body></html>',
    },
    note: 'Choose at most one initial focus target in each document or open dialog.',
  },
  'a11y-data-table-missing-headers': sharedMarkup(
    '<table aria-label="Stock"><tbody><tr><td>Item</td><td>Count</td></tr><tr><td>Pens</td><td>4</td></tr></tbody></table>',
    '<table aria-label="Stock"><tbody><tr><th scope="col">Item</th><th scope="col">Count</th></tr><tr><td>Pens</td><td>4</td></tr></tbody></table>',
    'Mark the cells describing each column as headers. Use scope="row" for row headings.',
  ),
  'a11y-heading-level-skipped': {
    jsx: {
      before: '<section><h2>Plans</h2><h4>Pro</h4></section>',
      code: '<section><h2>Plans</h2><h3>Pro</h3></section>',
    },
    html: { before: '<h2>Plans</h2><h4>Pro</h4>', code: '<h2>Plans</h2><h3>Pro</h3>' },
    note: 'Use the next heading level and style it with CSS.',
  },
  'a11y-html-invalid-lang': {
    jsx: { before: '<html lang="en_US"></html>', code: '<html lang="en-US"></html>' },
    html: { before: '<html lang="en_US">', code: '<html lang="en-US">' },
    note: 'Use a well-formed language tag for the actual page content.',
  },
  'a11y-html-missing-lang': {
    jsx: { before: '<html></html>', code: '<html lang="en"></html>' },
    html: { before: '<html>', code: '<html lang="en">' },
    note: 'Set the language of the page content.',
  },
  'a11y-iframe-missing-title': {
    jsx: { before: '<iframe src={mapUrl} />', code: '<iframe src={mapUrl} title="Store location map" />' },
    html: {
      before: '<iframe src="/map"></iframe>',
      code: '<iframe src="/map" title="Store location map"></iframe>',
    },
    note: 'The title is what screen readers announce for the frame.',
  },
  'a11y-img-missing-alt': {
    jsx: { before: '<img src={logo} />', code: '<img src={logo} alt="Company logo" />' },
    html: { before: '<img src="logo.png">', code: '<img src="logo.png" alt="Company logo">' },
    note: 'For an image submit button, describe its action, for example alt="Search". Reserve empty alt text for decorative images.',
  },
  'a11y-input-missing-autocomplete': {
    jsx: { before: '<input type="email" />', code: '<input type="email" autoComplete="email" />' },
    html: { before: '<input type="email">', code: '<input type="email" autocomplete="email">' },
    note: 'Use the autocomplete token that matches the field, such as email, tel or postal-code.',
  },
  'a11y-invalid-aria': {
    jsx: { before: '<div aria-lable="Close" />', code: '<div aria-label="Close" />' },
    html: { before: '<div aria-lable="Close"></div>', code: '<div aria-label="Close"></div>' },
    note: 'Assistive technology ignores names that are not WAI-ARIA attributes.',
  },
  'a11y-invalid-id-reference': sharedMarkup(
    '<html lang="en"><body><p id="hint">PDF</p><a href="/guide.pdf" aria-describedby="help">Guide</a></body></html>',
    '<html lang="en"><body><p id="hint">PDF</p><a href="/guide.pdf" aria-describedby="hint">Guide</a></body></html>',
    'Match each reference to exactly one element with the intended text.',
  ),
  'a11y-link-text-not-descriptive': {
    jsx: { before: '<a href="/pricing">Click here</a>', code: '<a href="/pricing">See our pricing</a>' },
    html: { before: '<a href="/pricing">Click here</a>', code: '<a href="/pricing">See our pricing</a>' },
    note: 'Name the destination so the link makes sense out of context.',
  },
  'a11y-media-autoplay': {
    jsx: { before: '<video src={clip} autoPlay />', code: '<video src={clip} autoPlay muted controls />' },
    html: {
      before: '<video src="clip.mp4" autoplay></video>',
      code: '<video src="clip.mp4" autoplay muted controls></video>',
    },
    note: 'Mute the media and show controls, or drop autoplay.',
  },
  'a11y-missing-form-label': {
    jsx: {
      before: '<input type="email" placeholder="Email" />',
      code: '<label>Email <input type="email" /></label>',
    },
    html: {
      before: '<input type="email" placeholder="Email">',
      code: '<label>Email <input type="email"></label>',
    },
    note: 'A placeholder is not a label; wrap the input, or use label for, or aria-label.',
  },
  'a11y-nested-interactive': sharedMarkup(
    '<div><a href="/order">View order<button type="button">Cancel</button></a></div>',
    '<div><a href="/order">View order</a><button type="button">Cancel</button></div>',
    'Keep each action independently focusable by placing the controls alongside each other.',
  ),
  'a11y-placeholder-link-action': {
    jsx: {
      before: '<a onClick={preview}>Preview</a>',
      code: '<button type="button" onClick={preview}>Preview</button>',
    },
    html: {
      before: '<a onclick="preview()">Preview</a>',
      code: '<button type="button" onclick="preview()">Preview</button>',
    },
    note: 'Use a button for actions. Keep a link with a real destination for navigation.',
  },
  'a11y-positive-tabindex': {
    jsx: { before: '<div tabIndex={2} />', code: '<div tabIndex={0} />' },
    html: { before: '<div tabindex="2"></div>', code: '<div tabindex="0"></div>' },
    note: 'Use 0 to join the natural order, or -1 for programmatic focus only.',
  },
  'a11y-svg-image-missing-name': sharedMarkup(
    '<svg role="img"><circle cx="5" cy="5" r="4" fill="green" /></svg>',
    '<svg role="img"><title>Online</title><circle cx="5" cy="5" r="4" fill="green" /></svg>',
    'Describe what the image means in this context. Hide purely decorative graphics from assistive technology.',
  ),
  'a11y-video-captions-review': {
    jsx: {
      before: '<video src="tour.mp4" controls />',
      code: '<video src="tour.mp4" controls><track kind="captions" src="tour.en.vtt" srcLang="en" label="English" /></video>',
    },
    html: {
      before: '<video src="tour.mp4" controls></video>',
      code: '<video src="tour.mp4" controls><track kind="captions" src="tour.en.vtt" srclang="en" label="English"></video>',
    },
    note: 'If the audio carries meaning, provide synchronized captions and verify the track loads and matches the audio.',
  },
  'a11y-viewport-zoom-disabled': {
    jsx: {
      before: '<meta name="viewport" content="width=device-width, user-scalable=no" />',
      code: '<meta name="viewport" content="width=device-width, initial-scale=1" />',
    },
    html: {
      before: '<meta name="viewport" content="width=device-width, user-scalable=no">',
      code: '<meta name="viewport" content="width=device-width, initial-scale=1">',
    },
    note: 'Let users pinch-zoom.',
  },
};

const reactLanguages = ['javascriptreact', 'typescriptreact'];
const markupLanguages = ['html', 'vue', 'svelte', 'angular', 'angular-html'];

function exampleFor(ruleId: string, languageId: string): FixExample | undefined {
  if (!Object.hasOwn(examples, ruleId)) return;
  const { jsx, html, note } = examples[ruleId];
  if (reactLanguages.includes(languageId)) {
    return { language: languageId.startsWith('typescript') ? 'typescript' : 'javascript', ...jsx, note };
  }
  if (!markupLanguages.includes(languageId)) return;
  return { language: 'html', ...html, note };
}

export { exampleFor };
