function grace(stored, strict) {
  if (stored) {
    stored.seen = true;
    if (stored.active) {
      if (!strict && stored.expires > 0) {
        if (stored.user === null) return null;
        return stored.user;
      }
      return null;
    }
  }
  return "none";
}
module.exports = { grace };