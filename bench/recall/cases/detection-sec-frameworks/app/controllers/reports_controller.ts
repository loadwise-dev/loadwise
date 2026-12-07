// AdonisJS controller reading report files.
import type { HttpContext } from '@adonisjs/core/http';
import fs from 'node:fs';

export default class ReportsController {
  async show({ request }: HttpContext) {
    return fs.readFileSync(`/srv/reports/${request.input('file')}`, 'utf8'); // expect: path-traversal
  }

  async yearly({ params }: HttpContext) {
    return fs.readFileSync(`/srv/reports/${Number(params.year)}.csv`, 'utf8'); // clean: path-traversal
  }
}
