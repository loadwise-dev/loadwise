function label(values, mode) {
  if (!values.length) {
    return "none";
  } else {
    let text = "";
    for (const value of values) {
      if (mode === "loud") {
        text += "?";
        if (value > 0) text += "!";
      }
      text += ".";
    }
    return text;
  }
}
module.exports = { label };