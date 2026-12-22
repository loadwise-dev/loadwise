function visit(enabled, groups, fallback) {
  try {
    if (enabled) {
      for (const group of groups) {
        for (const item of group) {
          if (item.active) item.seen = true;
        }
      }
    }
  } catch {
    return "caught";
  }
  return fallback();
}
module.exports = { visit };