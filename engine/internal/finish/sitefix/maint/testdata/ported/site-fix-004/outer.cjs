function index(groups, seen) {
  const result = new Map();
  outer: for (const group of groups) {
    if (group.enabled) {
      for (const member of group.members) {
        if (!seen.has(member.id)) {
          continue outer;
        }
      }
      result.set(group.name, group.members.length);
    }
    result.set("last", group.name);
  }
  return result;
}
module.exports = { index };
