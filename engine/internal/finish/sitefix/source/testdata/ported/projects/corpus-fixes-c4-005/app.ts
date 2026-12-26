import { copyFileSync, existsSync, readdirSync } from 'node:fs'

export const restore = async () => {
  copyFileSync('a', 'b')
  if (existsSync('dist')) {
    copyFileSync('c', 'd')
  }
  const files = readdirSync('folder')
  for (const file of files) {
    copyFileSync(file, 'out/' + file)
  }
}
