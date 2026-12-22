// The S01 inventory is pinned to its original revision. Reuse its selector
// on the checkout so new imports in tests and non-host files fail here too.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { scan } from '../graph.mjs'
import { modulesOf } from '../inventory.mjs'

const root = fileURLToPath(new URL('../../../', import.meta.url))
const files = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
  cwd: root, encoding: 'utf8', maxBuffer: 8 << 20,
}).split('\0').filter(Boolean)
const primitive = /^(?:internal\/(?:kernel|core|service)|pkg\/v1|third-party)(?:\/|$)/
const app = /^(?:internal\/(?:core|service)|pkg\/v1)\/app(?:\/|$)/
const required = ['backoff', 'events', 'id', 'lock', 'probe', 'schedule', 'transition', 'validation']
const modules = modulesOf(files).filter(name => primitive.test(name) || name === 'internal')
for (const name of required) assert.ok(modules.includes('pkg/v1/' + name), 'missing module ' + name)
const graph = scan(resolve(root), files, modules)
for (const name of required) assert.ok(graph.packages.has('pkg/v1/' + name), 'missing package ' + name)
const violations = []
let checked = 0
for (const row of graph.rows) {
  const [from, , to] = row.split('\t')
  if (!primitive.test(from) || app.test(from)) continue
  checked++
  if (app.test(to)) violations.push(row)
}
assert.ok(checked > 0 && graph.cells.length > 0, 'empty import graph')
assert.deepEqual(violations, [], 'primitive depends on app\n' + violations.join('\n'))
console.log(checked, 'distinct production and test edges across', graph.cells.length, 'platforms plus Linux extra tags')
