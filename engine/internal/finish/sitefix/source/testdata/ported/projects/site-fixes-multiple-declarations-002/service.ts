const [rows] = await read(), count = computeCount();
if (!rows.length) throw Error();
await remove();