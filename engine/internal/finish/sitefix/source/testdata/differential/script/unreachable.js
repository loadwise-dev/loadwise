/**
 * @param {number} value
 * @returns {number}
 */
function documented(value) {
  return value;
  /** @type {number} */
  const typed = 3;
  console.log(typed);
}

function labelled() {
  outer: for (;;) {
    break outer;
    console.log('dead');
  }
  process.exit(1);
  console.log('maybe');
}

module.exports = { documented, labelled };
