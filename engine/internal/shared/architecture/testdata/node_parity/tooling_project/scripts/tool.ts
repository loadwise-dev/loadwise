function report(msg: string) {
  console.log(msg);
}
const loud = (m: string) => {
  console.warn(m);
};
const escapes = (m: string) => {
  console.error(m);
};
function both() {
  console.info('both');
}
console.log('top');
report('a');
loud('b');
export_ok(escapes);
both();
function handler() {
  both();
}
setTimeout(handler);
function export_ok(f: unknown) {
  f;
}
