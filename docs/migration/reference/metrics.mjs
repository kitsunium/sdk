import assert from 'node:assert/strict'

export const clients = ['cli', 'tcp', 'http', 'codec', 'queue', 'store', 'cluster']
export const samples = 9

// Compare medians. A single delayed process on the shared VM must not
// permanently raise the ceiling for every later binary.
export function budget(values, floor) {
  assert.equal(values.length, samples)
  for (const n of values) assert.ok(Number.isSafeInteger(n) && n > 0)
  const middle = a => [...a].sort((a,b) => a-b)[Math.floor(a.length / 2)]
  const median = middle(values)
  const mad = middle(values.map(n => Math.abs(n - median)))
  const ceiling = median + Math.max(Math.ceil(floor * median), 3 * mad)
  return { median, mad, ceiling }
}

export function summarize(runs) {
  const values = key => runs.map(r => r[key])
  return {
    coldUs: budget(values('coldUs'), 0.10),
    allocations: budget(values('allocations'), 0.05),
    allocatedBytes: budget(values('allocatedBytes'), 0.05),
    binaryBytes: budget(values('binaryBytes'), 0.02),
    packages: budget(values('packages'), 0),
    startupGoroutines: budget(values('startupGoroutines'), 0),
  }
}

export function validate(data) {
  assert.equal(data.schema, 1)
  assert.match(data.source, /^[a-f0-9]{40}$/)
  assert.match(data.harness, /^[a-f0-9]{64}$/)
  assert.equal(data.environment.os, 'linux')
  assert.equal(data.environment.go, 'go1.27.5')
  assert.equal(data.environment.goMaxProcs, 1)
  assert.equal(data.environment.cgo, 0)
  for (const field of ['arch','kernel','cpu','node']) assert.ok(data.environment[field], field)
  assert.deepEqual(Object.keys(data.results).sort(), [...clients].sort())
  for (const [name, result] of Object.entries(data.results)) {
    assert.equal(result.runs.length, samples, name)
    assert.deepEqual(result.budgets, summarize(result.runs), name)
    assert.deepEqual(result.dependencies, [...new Set(result.dependencies)].sort())
    assert.ok(result.dependencies.every(dep => dep.startsWith('github.com/kitsunium/sdk/')))
    for (const run of result.runs) {
      assert.equal(run.packages, result.dependencies.length)
      assert.equal(run.binaryBytes, result.runs[0].binaryBytes)
    }
    assert.ok(result.initializers.length > 0, name+' has no SDK init trace')
    assert.ok(result.initializers.every(dep => result.dependencies.includes(dep)))
    assert.equal(result.output, name === 'cli' ? 'ok\n' : '')
    assert.deepEqual(result.files, name === 'store' ? ['records.json','records.json.d'] : [])
  }
}

export function compare(base, candidate) {
  validate(base)
  validate(candidate)
  assert.deepEqual(base.environment, candidate.environment, 'incomparable hosts or toolchains')
  assert.equal(base.harness, candidate.harness, 'incomparable measurement code')
  const failures = []
  for (const name of clients) {
    const a = base.results[name], b = candidate.results[name]
    for (const [key, { ceiling }] of Object.entries(a.budgets)) {
      const actual = b.budgets[key].median
      if (actual > ceiling) failures.push(name+' '+key+' '+actual+' > '+ceiling)
    }
    for (const key of ['initializers', 'files', 'dependencies']) {
      if (JSON.stringify(a[key]) !== JSON.stringify(b[key])) failures.push(name+' changed '+key)
    }
  }
  return failures
}
