const { createReadStream, createWriteStream } = require('node:fs');

async function pipeCopy(src, dst) {
  createReadStream(src).pipe(createWriteStream(dst));
}

module.exports = { pipeCopy };
