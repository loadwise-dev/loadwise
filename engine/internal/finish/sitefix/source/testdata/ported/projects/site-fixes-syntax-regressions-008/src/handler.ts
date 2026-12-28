import http from 'node:http';
    if (ready) var req = http.request({ host: 'a.test' });
    else { const req = existing; req.on('error', handle); }