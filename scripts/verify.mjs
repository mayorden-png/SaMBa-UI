// SPDX-License-Identifier: AGPL-3.0-or-later
// Run a trusted copy on the workstation before executing scripts on the device.
import { createHash, createPublicKey, verify } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import assert from 'node:assert/strict'

const folder = process.argv[2]
const lab = process.argv.includes('--lab')
const read = file => {
  const name = path.join(folder, file)
  assert(fs.lstatSync(name).isFile(), 'Ожидался обычный файл')
  return fs.readFileSync(name)
}
const encoded = read('release.pub').toString().trim()
if (!lab) assert(encoded && encoded === process.env.SAMBA_UI_TRUSTED_KEY, 'Нет совпадения с доверенным ключом')
const raw = Buffer.from(encoded, 'base64')
assert(raw.length === 32 && raw.toString('base64') === encoded)
const key = createPublicKey({
  key: Buffer.concat([Buffer.from('302a300506032b6570032100','hex'),raw]),
  type: 'spki', format: 'der'
})
for (const [file, sig] of [['SHA256SUMS','SHA256SUMS.sig'],['release.json','release.sig']]) {
  assert(verify(null,read(file),key,read(sig)), 'Ошибка подписи '+file)
}
const entries = new Set()
for (const line of read('SHA256SUMS').toString().trimEnd().split('\n')) {
  const row = /^([a-f0-9]{64})  ([a-z0-9][a-z0-9._-]*)$/i.exec(line)
  assert(row && !entries.has(row[2]), 'Состав контрольных сумм')
  const [, digest, name] = row
  assert.equal(createHash('sha256').update(read(name)).digest('hex'), digest, name)
  entries.add(name)
}
for (const f of ['install.sh', 'release.json', 'release.sig', 'release.pub', 'source.zip','LICENSE','NOTICE']) {
  assert(entries.has(f), 'Отсутствует '+f)
}
assert([...entries].some(n => n.startsWith('panel-linux-')))
assert.equal(entries.has('LAB-ONLY'), lab)
for (const file of fs.readdirSync(folder)) {
  assert(entries.has(file) || ['SHA256SUMS','SHA256SUMS.sig'].includes(file), 'Лишний файл')
}
console.log('Подписи и контрольные суммы проверены. Файлов:', entries.size, lab?'(локальный ключ)':'')
