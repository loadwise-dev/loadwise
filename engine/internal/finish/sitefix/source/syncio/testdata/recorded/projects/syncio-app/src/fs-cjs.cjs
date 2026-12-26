const { readFileSync } = require('fs');
const fs = require('node:fs');

async function loadConfig(filePath) {
  return readFileSync(filePath, 'utf8');
}

async function saveConfig(filePath, text) {
  fs.writeFileSync(filePath, text);
}

module.exports = { loadConfig, saveConfig };
