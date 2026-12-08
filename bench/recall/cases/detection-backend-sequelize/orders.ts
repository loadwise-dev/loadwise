// Order API on Sequelize. The positive serializes model instances nested in a chained response; the
// negative hands the instance to an audit helper.
import express from 'express';
import { DataTypes, Model, Sequelize } from 'sequelize';

const sequelize = new Sequelize('sqlite::memory:');

class Order extends Model {}
Order.init({ total: DataTypes.INTEGER }, { sequelize, modelName: 'order' });

declare function audit(entry: object): void;

const app = express();

app.get('/orders', async (_req, res) => {
  const orders = await Order.findAll({ limit: 50 }); // expect: sequelize-missing-raw
  res.status(200).json({ orders });
});

app.get('/orders/:id', async (req, res) => {
  const order = await Order.findByPk(req.params.id); // clean: sequelize-missing-raw
  audit({ order });
  res.json(order);
});
