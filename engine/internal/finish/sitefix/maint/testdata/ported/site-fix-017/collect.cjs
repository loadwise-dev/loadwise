function collect(file, out) {
  if (file.level === 0) out.push(0);
  if (file.level === 1) out.push(1);
  if (file.level === 2) out.push(2);
  if (file.level === 3) out.push(3);
  if (file.level === 4) out.push(4);
  if (file.level === 5) out.push(5);
  if (file.level === 6) out.push(6);
  if (file.level === 7) out.push(7);
  if (file.level === 8) out.push(8);
  if (file.level === 9) out.push(9);
  if (file.level === 10) out.push(10);
  if (file.level === 11) out.push(11);
  if (file.level === 12) out.push(12);
  if (file.isDeclarationFile) {
    for (const reference of file.references) {
      if (reference) out.push(reference);
    }
  }
  return out;
}
module.exports = { collect };