export const run = () => User.find({ live: true }).sort({ id: 1 });
