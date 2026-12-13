// The "accessibility" section of loadwise.config.json: `components` maps a design-system component to the native
// element it renders, so the JSX rules read `<Image>` as `<img>`.
import { isRecord } from '../shared/system/is-record.js';

// A capitalized identifier (`Button`) or a dotted member (`UI.Button`); a lower-case bare name is an intrinsic element.
const componentNamePattern = /^(?:[A-Z][\w$]*|[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+)$/;
const htmlElementNamePattern = /^[a-z][a-z0-9]*$/;
const accessibilityKeys: readonly string[] = ['components'];

function validateComponents(components: unknown, problems: string[]): void {
  if (!isRecord(components)) {
    problems.push('accessibility.components must be an object mapping component names to HTML element names.');
    return;
  }
  for (const [name, element] of Object.entries(components)) {
    if (!componentNamePattern.test(name))
      problems.push(`accessibility.components key "${name}" must be a JSX component name such as Button or UI.Button.`);
    if (typeof element !== 'string' || !htmlElementNamePattern.test(element))
      problems.push(`accessibility.components.${name} must be a lower-case HTML element name such as "button".`);
  }
}

function validateAccessibilityPolicy(accessibility: unknown, problems: string[]): void {
  if (!isRecord(accessibility)) {
    problems.push('accessibility must be an object.');
    return;
  }
  for (const key of Object.keys(accessibility)) {
    if (!accessibilityKeys.includes(key)) problems.push(`unknown key "${key}" in accessibility.`);
  }
  if (Object.hasOwn(accessibility, 'components')) validateComponents(accessibility.components, problems);
}

export { validateAccessibilityPolicy };
