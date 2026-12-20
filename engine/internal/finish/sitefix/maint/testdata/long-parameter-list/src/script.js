function make(name, size, color, label) {
  return name + size + color + label;
}
export const a = make("a", 1, "red", "l");

/**
 * @param {string} name
 * @param {number} size
 */
function typed(name, size, color, label) {
  return name + size + color + label;
}
export const b = typed("a", 1, "red", "l");

function partial(name, size, color, label) {
  return name + size + color + (label || "");
}
export const c = partial("a", 1, "red");
export const d = partial("b", 2, "blue");
