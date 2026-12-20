import test from 'node:test'
import assert from 'node:assert/strict'
import { budget, clients, compare, samples, summarize, validate } from './metrics.mjs'

function sample() {
  const results = {}
  for (const name of clients) {
    const runs = Array.from({length:samples}, () => ({
      coldUs:100, binaryBytes:1000, allocations:20, allocatedBytes:500, packages:1, startupGoroutines:1,
    }))
    results[name] = { output:name === 'cli' ? 'ok\n' : '', dependencies:['github.com/kitsunium/sdk/pkg/v1/errs'],
      initializers:['github.com/kitsunium/sdk/pkg/v1/errs'], files:name === 'store' ? ['records.json','records.json.d'] : [], runs, budgets:summarize(runs) }
  }
  return { schema:1, source:'1'.repeat(40), harness:'a'.repeat(64),
    environment:{os:'linux',go:'go1.27.5',arch:'amd64',cpu:'cpu',kernel:'kernel',node:'node',goMaxProcs:1,cgo:0}, results }
}

test('median and MAD ignore a single descheduled worker', () => {
  assert.deepEqual(budget([9,10,11,12,10,10,9,10,10000],.1),{median:10,mad:1,ceiling:13})
  assert.throws(() => budget([10],.1))
  assert.throws(() => budget(Array(samples).fill(0),.1))
})

test('incomplete coverage cannot produce a positive comparison', () => {
  for (const change of [
    r => delete r.results.cluster,
    r => r.results.http.runs.pop(),
    r => r.results.store.files.length = 0,
    r => r.results.tcp.output = 'unexpected',
    r => r.results.cli.dependencies.push('foreign'),
    r => r.results.cluster.initializers.length = 0,
    r => r.results.queue.budgets.allocations.ceiling++,
    r => r.results.codec.runs[1].binaryBytes++,
  ]) {
    const result = sample()
    change(result)
    assert.throws(() => validate(result))
  }
})

test('independent medians, startup effects and host identity are enforced', () => {
  const base = sample(), next = sample()
  assert.deepEqual(compare(base,next),[])
  const cli = next.results.cli
  for (const row of cli.runs) row.allocations += 2
  cli.budgets = summarize(cli.runs)
  cli.initializers.push(...cli.dependencies)
  assert.deepEqual(compare(base,next),['cli allocations 22 > 21','cli changed initializers'])
  next.environment.arch='other'
  assert.throws(() => compare(base,next),/incomparable hosts/)
  next.environment.arch=base.environment.arch
  next.harness='b'.repeat(64)
  assert.throws(() => compare(base,next),/incomparable measurement code/)
})
