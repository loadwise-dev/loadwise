function index(groups, seen) {
  const result = new Map();
  for (const group of groups) {
    if (group.enabled) {
      for (const member of group.members) if (!seen.has(member.id)) if (member) result.set(member.id, 1);
      result.set(group.name, group.members.length);
    }
    result.set("last", group.name);
  }
  return result;
}
module.exports = { index };
