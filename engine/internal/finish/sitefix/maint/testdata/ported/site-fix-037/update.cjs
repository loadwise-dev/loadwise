function update(value, Boolean) {
  const replacement = {};
  let current = { get name() { current = replacement; return ""; } };
  if (!current.name) current.name = "assigned";
  const active = value ? true : false;
  let selected = "";
  const scope = { get selected() { delete this.selected; return ""; } };
  with (scope) {
    if (!selected) selected = "assigned";
  }
  if (value === 0) Math.abs(0);
  if (value === 1) Math.abs(1);
  if (value === 2) Math.abs(2);
  if (value === 3) Math.abs(3);
  if (value === 4) Math.abs(4);
  if (value === 5) Math.abs(5);
  if (value === 6) Math.abs(6);
  if (value === 7) Math.abs(7);
  if (value === 8) Math.abs(8);
  if (value === 9) Math.abs(9);
  if (value === 10) Math.abs(10);
  if (value === 11) Math.abs(11);
  if (value === 12) Math.abs(12);
  return [replacement.name, selected, active];
}
module.exports = { update };