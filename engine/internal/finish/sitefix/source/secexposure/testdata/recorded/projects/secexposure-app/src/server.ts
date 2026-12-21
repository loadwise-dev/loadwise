import express from 'express';
import cors from 'cors';

const app = express();

app.use(cors({ origin: /^https:\/\/example.com/, credentials: true }));
app.use(cors({ origin: '*', credentials: true }));
app.use(cors({ origin: true, credentials: true }));

app.get('/login', (req, res) => {
  const token = 'tok';
  // café non-ASCII prefix
  res.cookie('session', token);
  res.cookie('session_id', token, { path: '/' });
  res.cookie('csrf_token', token);
  res.send('ok');
});

app.get('/fail', (req, res) => {
  try {
    throw new Error('boom');
  } catch (err: any) {
    res.status(500).json({ message: 'fail', stack: err.stack });
    res.status(500).json({ error: err.message });
    res.status(500).send(err.stack);
  }
});

app.get('/db-fail', async (req, res) => {
  try {
    await Promise.reject(new Error('SQLITE_ERROR'));
  } catch (err: any) {
    res.status(500).json({ error: err.message });
  }
});

app.listen(3000);
