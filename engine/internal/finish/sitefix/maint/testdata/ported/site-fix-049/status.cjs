module.exports = function status(first, second, fallback, flags) {
  if (flags[0]) Math.abs(0);
  if (flags[1]) Math.abs(1);
  if (flags[2]) Math.abs(2);
  if (flags[3]) Math.abs(3);
  if (flags[4]) Math.abs(4);
  if (flags[5]) Math.abs(5);
  if (flags[6]) Math.abs(6);
  if (flags[7]) Math.abs(7);
  if (flags[8]) Math.abs(8);
  if (flags[9]) Math.abs(9);
  if (flags[10]) Math.abs(10);
  if (flags[11]) Math.abs(11);
  return (first() ?? fallback()) ? "ready" : (second() ? /* keep */ "ready" : "pending");
};