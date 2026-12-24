/** Verify the frozen source manifest independently of the current checkout. */
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { dirname, join } from 'node:path'
import { readFileSync } from 'node:fs'
import { assign, splitSymbols } from './routes.mjs'

export const base = '12382916293b103da4751c8dd2f24e1276f8c65b'
const sdk = 'github.com/kitsunium/sdk/'
const fixture = 'tools/genindex/testdata/apirepo/'

export function same(label, expected, actual) {
  const seen = new Set()
  for (const item of actual) {
    if (seen.has(item)) throw Error(label + ' duplicate ' + item)
    seen.add(item)
  }
  for (const item of expected) if (!seen.delete(item)) throw Error(label + ' missing ' + item)
  if (seen.size) throw Error(label + ' unexpected ' + [...seen].slice(0, 5))
}

function owner(ticket) {
  if (/^F(0[1-9]|[12]\d|3[01])$/.test(ticket)) return 'framework'
  if (/^S(0[1-9]|1\d)$/.test(ticket)) return 'sdk'
  throw Error('unknown migration ticket ' + ticket)
}

export function checkIssues(text) {
  const rows = text.trimEnd().split('\n').slice(1).map(l => l.split('\t'))
  const ids = rows.map(r => r[0])
  same('issues', new Set(ids), ids)
  assert.equal(rows.length, 367)
  for (const [id, repo, ticket, triage, duplicate, title] of rows) {
    assert.match(id, /^\d+$/)
    assert.equal(repo, owner(ticket), id)
    assert.ok(title && ['blocker', 'deferred', 'duplicate'].includes(triage), id)
    if (triage === 'duplicate') assert.ok(duplicate !== id && ids.includes(duplicate), id)
    else assert.equal(duplicate, '-', id)
  }
  // Pin the open GitHub cohort, independently of editorial decisions.
  return createHash('sha256').update(rows.map(r => r[0] + '\t' + r[5]).join('\n')).digest('hex')
}

export function modulesOf(files) {
  return files.filter(f => /(^|\/)go\.mod$/.test(f) && !f.includes('/testdata/')).map(dirname).sort()
}

function indexOf(root, files, graph) {
  const read = f => readFileSync(join(root, f), 'utf8')
  const work = [...read('go.work').matchAll(/^\t(\.\S*)$/gm)].map(m => m[1].replace(/^\.\//, ''))
  const design = read('design/sdk.yaml')
  const workspace = [...design.matchAll(/^  - dir: (\S+)$/gm)].map(m => m[1])
  const auxiliary = [...design.split('auxiliary:\n')[1].split('modules:\n')[0].matchAll(/^  - (\S+)$/gm)].map(m => m[1])
  same('workspace', work, workspace)
  same('module census', modulesOf(files), work.concat(auxiliary))
  assert.equal(work.length, 29)
  assert.equal(auxiliary.length, 4)
  assert.equal(new Set(graph.cells).size, 12)
  const indices = files.filter(p => /^docs\/api\/sdk(\/.*)?\.json$/.test(p)).map(p => JSON.parse(read(p)))
  same('API modules', work, indices.map(x => x.dir))
  for (const index of indices) assert.deepEqual(index.cells, graph.cells, index.dir)
  const packages = indices.flatMap(i => i.packages.map(p => p.path.slice(sdk.length)))
  const symbols = indices.flatMap(i => i.symbols)
  const source = files.filter(f => f.endsWith('.go') && !f.startsWith(fixture))
  same('Go package directories', new Set(source.map(dirname)), graph.packages)
  const indexed = [...graph.packages].filter(p => !p.includes('/testdata/') &&
    !auxiliary.some(m => p === m || p.startsWith(m + '/')))
  same('API packages', indexed, packages)
  assert.equal(packages.length, 397)
  assert.equal(packages.filter(p => p.startsWith('pkg/v1/')).length, 103)
  const designs = new Map(), codes = new Map()
  for (const f of files.filter(f => /^design\/(?!behaviour\/).*\.yaml$/.test(f))) {
    for (const [, p] of read(f).matchAll(/^    path: github\.com\/kitsunium\/sdk\/(\S+)$/gm)) {
      if (!packages.includes(p) || designs.has(p)) throw Error('design ownership ' + p)
      designs.set(p, f)
    }
  }
  assert.equal(designs.size, 385)
  const entries = [...read('docs/error-codes.yaml').matchAll(/^  - code: "([^"]+)"\n    const: (\w+)\n    hex: .*\n    package: (\S+)$/gm)]
  same('codes', new Set(entries.map(e => e[1])), entries.map(e => e[1]))
  assert.equal(entries.length, 1028)
  const ids = new Set(symbols.map(s => s.id))
  for (const [, code, name, p] of entries) {
    assert.ok(ids.has('go:' + sdk + p + '.' + name), code)
    codes.set(p, (codes.get(p) ?? 0) + 1)
  }
  return { packages, symbols, designs, codes }
}

// Nearest package owns its tests, data, docs and build rules. Shared assets
// are accounted for separately, including files above the package level.
function group(root, files, graph) {
  const assets = new Map(), sources = new Map(), outside = []
  for (const p of graph.packages) sources.set(p, [])
  for (const file of files) {
    let dir = dirname(file)
    while (dir !== '.' && !sources.has(dir)) dir = dirname(dir)
    if (dir !== '.') sources.get(dir).push(file)
    else {
      const area = file.startsWith('design/behaviour/') ? 'design/behaviour' :
        file.includes('/') ? file.split('/')[0] : '.'
      assets.set(area, (assets.get(area) ?? 0) + 1)
    }
    if (file.endsWith('.go') && !graph.active.has(file)) {
      const constraint = readFileSync(join(root, file), 'utf8').match(/^\/\/go:build (.*)$/m)?.[1]
      const reason = file.startsWith(fixture) ? 'genindex fixture module' : constraint
      if (!reason) throw Error('unaccounted Go file ' + file)
      outside.push([file, reason])
    }
  }
  assert.equal(outside.length + graph.active.size, files.filter(f => f.endsWith('.go')).length)
  return { assets, sources, outside }
}

const shared = {
  '.': ['root build, manifests and governance', 'S18', 'S18'],
  '.github': ['CI and review rules', 'S18', 'S18'],
  bench: ['primitive baselines and C reference', 'S02', 'S18'],
  design: ['kit inputs and workspace schema', 'S08', 'S18'],
  'design/behaviour': ['per-package behaviour models', 'S08', 'S18'],
  docs: ['ADRs, API index, code registry and site', 'S08', 'S18'],
  e2e: ['external qualification harness', 'S02', 'S18'],
  framework: ['app build and connector rules', 'F03', 'S13'],
  internal: ['private layer and build rules', 'S07', 'S18'],
  pkg: ['public modules and build rules', 'S08', 'S18'],
  scripts: ['generation, CI, hooks and release', 'S08', 'S18'],
  'third-party': ['vendor module and build rules', 'S11', 'S16'],
  tools: ['toolchain, allocator budgets and workspace metadata', 'S08', 'S18'],
}

function tsv(header, rows) {
  return [header.split(' '), ...rows].map(row => row.join('\t') + '\n').join('')
}

export function inventory(root, files, graph) {
  const { packages, symbols, designs, codes } = indexOf(root, files, graph)
  const { assets, sources, outside } = group(root, files, graph)
  const split = splitSymbols(symbols, path => readFileSync(join(root, path), 'utf8'))
  const consumers = new Map()
  for (const edge of graph.rows) {
    const [from, , to] = edge.split('\t')
    assert.ok(sources.has(from) && sources.has(to), edge)
    if (!consumers.has(to)) consumers.set(to, new Set())
    consumers.get(to).add(from)
  }
  // This auxiliary test is outside genindex. Its SQL harness stays in the SDK.
  const forward = readFileSync(join(root, 'e2e/integration/sql/forward_integration_test.go'), 'utf8')
  assert.match(forward, /^func TestForwardOnEveryEngine\(/m)
  split.set('e2e/integration/sql.TestForwardOnEveryEngine', ['e2e/integration/forward', 'F19'])
  const exceptions = [], mixed = new Set()
  for (const [id, [target, ticket]] of [...split].sort(([a],[b]) => a < b ? -1 : 1)) {
    const source = id.split('.')[0]
    const [, , cleanup] = assign(source)
    assert.ok(sources.has(source), id)
    mixed.add(source)
    exceptions.push([id, owner(ticket), target, ticket, cleanup])
  }
  const modelsPerPackage = new Map()
  for (const f of files.filter(f => f.startsWith('design/behaviour/'))) {
    const p = dirname(f).slice('design/behaviour/'.length)
    modelsPerPackage.set(p, (modelsPerPackage.get(p) ?? 0) + 1)
  }
  const rows = []
  for (const [p, paths] of [...sources].sort(([a],[b]) => a < b ? -1 : 1)) {
    const [target, ticket, cleanup] = assign(p)
    const decision = mixed.has(p) ? 'split' : owner(ticket) === 'framework' ? 'move' : target === p ? 'retain' : 'rehome'
    const tests = paths.filter(f => f.endsWith('_test.go')).length
    const models = modelsPerPackage.get(p) ?? 0
    rows.push([p, decision, owner(ticket), target, ticket, cleanup, paths.length, tests,
      consumers.get(p)?.size ?? 0, codes.get(p) ?? 0, designs.get(p) ?? (packages.includes(p) ? 'registration' : '-'), models])
  }
  const resources = [...assets].sort().map(([area, count]) => {
    const [role, ticket, cleanup] = shared[area]
    return [area, count, role, owner(ticket), ticket, cleanup]
  })
  assert.equal(rows.reduce((n,r) => n + r[11], 0), assets.get('design/behaviour'))
  assert.equal(rows.reduce((n,r) => n + r[6], 0) + resources.reduce((n,r) => n + r[1], 0), files.length)
  return {
    'packages.tsv': tsv('source decision owner target ticket cleanup files test_files consumers codes design models', rows),
    'assets.tsv': tsv('source files responsibility owner ticket cleanup', resources),
    'symbols.tsv': tsv('source_id owner target ticket cleanup', exceptions),
    'imports.tsv': 'from\tscope\tto\tvariants\n' + graph.rows.join('\n') + '\n',
    'unselected.tsv': tsv('source reason', outside),
  }
}
