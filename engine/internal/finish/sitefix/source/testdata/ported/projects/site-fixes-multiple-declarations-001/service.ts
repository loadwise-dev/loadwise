const [rows] = await read();
if (!rows.length) throw Error();
await remove();