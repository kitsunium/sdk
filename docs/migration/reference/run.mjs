// Build consumers outside the SDK namespace. git archive fixes the actual
// code under measurement even after the corresponding SDK packages disappear.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { cpus, release, tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { clients, compare, samples, summarize, validate } from './metrics.mjs'

const here = fileURLToPath(new URL('.', import.meta.url))
const root = resolve(here, '../../..')
const sdk = 'github.com/kitsunium/sdk'
const read = file => JSON.parse(readFileSync(file, 'utf8'))
const env = { ...process.env, GOWORK: 'off', GOPROXY: 'off', GOTOOLCHAIN: 'local',
  GOENV: 'off', GOFLAGS: '-p=1', GOMAXPROCS: '1', CGO_ENABLED: '0',
  GOARCH: process.arch === 'x64' ? 'amd64' : process.arch, GOOS: process.platform,
  GOEXPERIMENT: '', GOAMD64: 'v1', GODEBUG: '', GOGC: '100' }
function command(cwd, exe, args) {
  return execFileSync(exe, args, { cwd, env, encoding: 'utf8', maxBuffer: 8 << 20 }).trim()
}

function fixture(dir, source) {
  assert.match(source, /^[0-9a-f]{40}$/)
  const archive = join(dir, 'source.tar')
  const tree = join(dir, 'source')
  mkdirSync(tree)
  command(root, 'git', ['archive', '--output='+archive, source])
  command(dir, 'tar', ['-xf', archive, '-C', tree])
  const modules = JSON.parse(command(tree, 'go', ['work', 'edit', '-json', 'go.work'])).Use
  const lines = ['module example.org/s02', 'go 1.27.5']
  for (const entry of modules) {
    assert.match(entry.DiskPath, /^\.(?:\/[a-zA-Z0-9_-]+)*$/)
    const suffix = entry.DiskPath.slice(1)
    lines.push('require '+sdk+suffix+' v0.0.0', 'replace '+sdk+suffix+' => ./source'+suffix)
  }
  writeFileSync(join(dir,'go.mod'), lines.join('\n')+'\n')
}

function run(binary, dir, name, trace) {
  mkdirSync(dir)
  // Strip inherited application settings, proxy variables and credentials.
  const runtime = { HOME: dir, TMPDIR: dir, GOMAXPROCS: '1', TZ: 'UTC', LANG: 'C' }
  if (trace) runtime.GODEBUG = 'inittrace=1'
  const start = process.hrtime.bigint()
  const p = spawnSync(binary, [], { cwd: dir, env: runtime, encoding: 'utf8', timeout: 16000, killSignal: 'SIGKILL' })
  const coldUs = Math.ceil(Number(process.hrtime.bigint()-start)/1000)
  if (p.error) throw p.error
  assert.equal(p.status, 0, name+' failed: '+p.stderr.slice(-500))
  assert.equal(p.stdout, name === 'cli' ? 'ok\n' : '')
  const line = p.stderr.trimEnd().split('\n').at(-1)
  assert.match(line, /^S02 \d+ \d+ \d+$/)
  if (!trace) assert.equal(p.stderr, line+'\n')
  const [allocations, allocatedBytes, startupGoroutines] = line.split(' ').slice(1).map(Number)
  const initializers = [...p.stderr.matchAll(/^init (github\.com\/kitsunium\/sdk\/\S+) @/gm)].map(m=>m[1]).sort()
  const files = readdirSync(dir).sort()
  return { stats: {coldUs, allocations, allocatedBytes, startupGoroutines}, files, initializers, output:p.stdout }
}

function collect(dir, name) {
  console.error('Measuring '+name)
  const cwd = join(dir, name)
  mkdirSync(cwd)
  for (const src of ['measure.go', name+'/client.go']) {
    copyFileSync(join(here,'testdata',src), join(cwd,src.split('/').at(-1)))
  }
  const go = (...args) => command(cwd, 'go', args)
  const binary = join(cwd,'product')
  const dependencies = go('list','-mod=mod','-deps','.').split('\n').filter(d=>d.startsWith(sdk+'/')).sort()
  go('build','-mod=readonly','-trimpath','-buildvcs=false','-o',binary,'.')
  const binaryBytes = statSync(binary).size
  const { files, initializers, output } = run(binary, join(cwd,'trace'), name, true)
  const runs = []
  for (let i=0; i<samples; i++) {
    const { stats, files: observed } = run(binary,join(cwd,String(i)),name,false)
    assert.deepEqual(observed,files, name+' created different files')
    runs.push({ ...stats, binaryBytes, packages:dependencies.length })
  }
  return { output, files, dependencies, initializers, runs, budgets:summarize(runs) }
}

function fingerprint() {
  const hash=createHash('sha256')
  for (const file of ['run.mjs','metrics.mjs','testdata/measure.go',...clients.map(n=>'testdata/'+n+'/client.go')]) {
    hash.update(file).update('\0').update(readFileSync(join(here,file)))
  }
  return hash.digest('hex')
}

function measure(source) {
  const environment = {os:process.platform, arch:env.GOARCH, kernel:release(), cpu:cpus()[0].model,
    node:process.version, go:command(root,'go',['env','GOVERSION']), cgo:0, goMaxProcs:1}
  assert.equal(environment.os,'linux')
  assert.equal(environment.go,'go1.27.5')
  const data = {schema:1, source, harness:fingerprint(), environment, results:{}}
  const dir = mkdtempSync(join(tmpdir(),'sdk-s02-'))
  try {
    fixture(dir,source)
    for (const name of clients) data.results[name] = collect(dir,name)
    validate(data)
    return data
  } finally {
    rmSync(dir,{recursive:true,force:true})
  }
}

const [mode,first,second,...rest] = process.argv.slice(2)
if (!first || rest.length) throw Error('usage: --record SHA new.json | --check report.json | --compare baseline.json candidate.json')
if (mode === '--record' && second) {
  const data=measure(first)
  writeFileSync(second,JSON.stringify(data,null,2)+'\n',{flag:'wx'})
} else if (mode === '--check' && !second) {
  const report = read(first)
  validate(report)
  assert.equal(report.harness,fingerprint(),'report and measurement code differ')
} else if (mode === '--compare' && second) {
  const failures=compare(read(first),read(second))
  for (const reason of failures) console.error(reason)
  if (failures.length) process.exitCode=1
} else throw Error('invalid arguments')
