function index(groups, seen) {
  const result = new Map();
  let count = 0;
  const bump = () => count++;
  for (const group of groups) {
    if (group.enabled) {
      for (const member of group.members) {
        if (!seen.has(member.id)) {
          count += bump();
        }
      }
      result.set(group.name, group.members.length);
    }
    result.set("last", group.name);
  }
  return result;
}
module.exports = { index };
