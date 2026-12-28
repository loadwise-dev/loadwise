declare const require: (name: 'bcrypt') => typeof import('bcrypt');
const { hashSync } = require('bcrypt'), result = run();
async function run() { return hashSync('sample', 10); }
export { result };