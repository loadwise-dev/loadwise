import express from 'express';

declare function loadDashboard(id: string): Promise<{ total: number }>;

const app = express();

app.get('/dashboard/:id', async (req, res) => {
  const data = await loadDashboard(req.params.id);
  res.json(data);
});

export default app;
