function batchLines(groups, blocked, audit) {
  const lines = [];
  for (const group of groups) {
    for (const batch of group.batches) {
      const names = [];
      for (const member of batch) {
        if (!blocked.has(member.id)) {
          names.push(member.name);
          audit.push(member.id);
        }
      }
      lines.push(group.name + ':' + names.join(','));
    }
  }
  return lines;
}
module.exports = { batchLines };
