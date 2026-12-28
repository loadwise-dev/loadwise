const { existsSync, writeFileSync } = require("node:fs")



exports.save = async function (path, body) {
  if (existsSync(path)) return
  writeFileSync(path, body)
}
