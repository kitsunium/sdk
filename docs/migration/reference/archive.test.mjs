import test from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { compare, validate } from './metrics.mjs'

const read = file => readFileSync(new URL(file,import.meta.url),'utf8')
const history = ['12382916293b103da4751c8dd2f24e1276f8c65b','7458ef6cbb328aed085cbc828423c6221f21e685']
const scenarios = read('./scenarios.tsv')
const cases = scenarios.trimEnd().split('\n').slice(1).map(l=>l.split('\t'))

function requireScenarios(report) {
  assert.equal(report.casesHash, createHash('sha256').update(scenarios).digest('hex'))
  assert.equal(cases.length, 15)
  assert.deepEqual(Object.keys(report.tests).sort(),cases.map(c=>c[0]).sort())
  for(const [id,owner,,name,expected] of cases){
    assert.match(owner,/^[FS]\d\d$/)
    assert.ok(expected)
    const result = report.tests[id]
    assert.equal(result.test,name)
    assert.equal(result.outcome,'pass')
    assert.ok(Number.isInteger(result.subtests) && result.subtests >= 0)
  }
}

test('the two source archives cover every contract and agree on data formats',()=>{
  const results=[], evidence=[]
  for(const sha of history){
    const measured=JSON.parse(read('./results/'+sha+'.json'))
    const report=JSON.parse(read('./results/'+sha+'.scenarios.json'))
    assert.equal(measured.source,sha)
    assert.equal(report.source,sha)
    validate(measured)
    requireScenarios(report)
    for (const field of ['go','os','arch','cgo']) assert.equal(report[field],measured.environment[field])
    results.push(measured)
    evidence.push(report)
  }
  assert.deepEqual(compare(...results),[])
  assert.deepEqual(evidence[0].registry,evidence[1].registry)
  assert.deepEqual(evidence[0].fixtures,evidence[1].fixtures)
})

test('a missing or ignored recovery scenario is not a pass',()=>{
  const report=JSON.parse(read('./results/'+history[0]+'.scenarios.json'))
  report.tests['cluster-install'].outcome='skip'
  assert.throws(()=>requireScenarios(report))
  delete report.tests['cluster-install']
  assert.throws(()=>requireScenarios(report))
})
