function parse(value, type) {
  switch (type) {
    case "json":
    case "array": {
      if (typeof value === "string") {
        try {
          return JSON.parse(value);
        } catch {
          // A comma-separated list is also accepted for arrays.
          if (type === "array") {
            return value
              .split(",")
              .map((part) => part.trim())
              .filter((part) => part.length > 0);
          }
          return null;
        }
      }
      return Array.isArray(value) ? value : false;
    }
  }
}
module.exports = { parse };