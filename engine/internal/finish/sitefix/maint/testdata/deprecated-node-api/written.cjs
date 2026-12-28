const url = require('url');
url.parse = wrap(url.parse);
exports.a = url.parse('http://example.com/x').pathname;
