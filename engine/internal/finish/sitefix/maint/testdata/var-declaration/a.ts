export function f(flag: boolean) {
  var count = 0;
  if (flag) count = 1;
  return count;
}

export function g() {
  var name = 'x';
  function name2() { return name; }
  return name2();
}

export function h() {
  var early = 1;
  { let early2 = early; }
  return early;
}
