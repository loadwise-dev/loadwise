module.exports = {
  async up(queryInterface) {
    await queryInterface.addIndex('orders', ['store_id']);
  },
};
