import express from 'express';
import cors from 'cors';

const app = express();
app.get('/', () => 1);
app.listen(3000);
