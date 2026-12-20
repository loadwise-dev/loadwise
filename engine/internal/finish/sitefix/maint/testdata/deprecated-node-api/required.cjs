const { parse } = require('url');
exports.a = parse('http://example.com/x').pathname;
exports.b = require('url').parse('http://example.com').host;
