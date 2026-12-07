// Article archive on Sequelize. The positive lists every article with its body and JSON payload; the
// negative picks the list columns with `attributes`.
import { DataTypes, Model, Sequelize } from 'sequelize';

const sequelize = new Sequelize(process.env.DATABASE_URL ?? '');

class Article extends Model {}
Article.init(
  {
    id: { type: DataTypes.INTEGER, primaryKey: true },
    title: DataTypes.STRING,
    body: DataTypes.TEXT,
    payload: DataTypes.JSONB,
  },
  { sequelize },
);

export async function archive() {
  return Article.findAll({ order: [['id', 'DESC']] }); // expect: list-query-overfetch
}

export async function archiveTitles() {
  return Article.findAll({ attributes: ['id', 'title'], order: [['id', 'DESC']] }); // clean: list-query-overfetch
}
