'use strict';
const { PrismaClient } = require('@prisma/client');
const prisma = new PrismaClient();
async function report(users) {
	for (const user of users) {
		const rows = await prisma.user.findMany({ where: { id: user.id }, select: { score: true }, orderBy: { score: 'desc' } });
		console.log(rows.length);
	}
}
module.exports = { report };
