// Product API on Sequelize. The positive returns model instances it only serializes; negatives read
// raw rows or need the instances.
import express from 'express';
import { DataTypes, Model, Sequelize } from 'sequelize';

const sequelize = new Sequelize('sqlite::memory:');

class Product extends Model {}
Product.init({ name: DataTypes.STRING, price: DataTypes.INTEGER }, { sequelize, modelName: 'product' });

const app = express();

app.get('/products', async (_req, res) => {
  const products = await Product.findAll({ where: { archived: false }, limit: 50 }); // expect: sequelize-missing-raw
  res.json(products);
});

app.get('/products/raw', async (_req, res) => {
  const products = await Product.findAll({ where: { archived: false }, limit: 50, raw: true }); // clean: sequelize-missing-raw
  res.json(products);
});

app.post('/products/:id/archive', async (req, res) => {
  const product = await Product.findByPk(req.params.id); // clean: sequelize-missing-raw
  await product.update({ archived: true });
  res.json(product);
});
