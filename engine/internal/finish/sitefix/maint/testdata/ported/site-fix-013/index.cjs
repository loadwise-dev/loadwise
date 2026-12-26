class Index {
  build(groups) {
    const result = new Map();
    for (const group of groups) {
      if (group.enabled) {
        for (const member of group.members) {
          if (!this.seen.has(member.id)) {
            result.set(member.id, group.name);
          }
        }
        result.set(group.name, group.members.length);
      }
      result.set("last", group.name);
    }
    return result;
  }
}
module.exports = { Index };