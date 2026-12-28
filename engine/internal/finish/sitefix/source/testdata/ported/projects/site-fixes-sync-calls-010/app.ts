declare const require: (name: 'bcrypt') => typeof import('bcrypt');
const { hashSync } = require('bcrypt'), result = (async () => hashSync('sample', 10))();
export { result };