// Match exact test events: go test exits successfully for an empty selection
// and for skipped tests. Neither qualifies a reference.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = fileURLToPath(new URL('.',import.meta.url))
const root = resolve(here,'../../..')
const [source,output,...extra] = process.argv.slice(2)
assert.match(source,/^[0-9a-f]{40}$/)
assert.ok(output && !extra.length,'usage: node scenarios.mjs SHA new.json')
const bytes = readFileSync(join(here,'scenarios.tsv'))
const lines = bytes.toString().trimEnd().split('\n')
assert.equal(lines.shift(),'id\towner\tpackage\ttest\texpected')
const cases = lines.map(row => {
  const [id,owner,pkg,test,expected,...rest]=row.split('\t')
  assert.ok(expected && !rest.length && /^[FS]\d\d$/.test(owner) && /^Test\w+$/.test(test))
  assert.match(pkg,/^(framework|pkg|internal)\/[a-z0-9/]+$/)
  return {id,owner,pkg,test}
})
assert.equal(new Set(cases.map(c=>c.id)).size,15)
assert.equal(cases.length,15)
const digest = data => createHash('sha256').update(data).digest('hex')
const tree = mkdtempSync(join(tmpdir(),'sdk-s02-tests-'))
const env = { ...process.env, GOENV:'off', GOTOOLCHAIN:'local', GOMAXPROCS:'1', GOFLAGS:'-p=1',
  GOPROXY:'off', GOWORK:join(tree,'go.work'), CGO_ENABLED:'0', GOEXPERIMENT:'', GOOS:process.platform,
  GOARCH:process.arch === 'x64' ? 'amd64' : process.arch, GOAMD64:'v1' }
try {
  const archive = join(tree,'sdk.tar')
  execFileSync('git',['archive','--output='+archive,source],{cwd:root})
  execFileSync('tar',['-xf',archive,'-C',tree])
  const go = execFileSync('go',['env','GOVERSION'],{cwd:tree,env,encoding:'utf8'}).trim()
  assert.equal(go,'go1.27.5')
  const codes=readFileSync(join(tree,'docs/error-codes.yaml'))
  const registry={sha256:digest(codes), entries:codes.toString().split('\n').filter(l=>l.startsWith('  - code:')).length}
  const fixtures=execFileSync('git',['ls-tree','-r','--full-tree',source],{cwd:root,encoding:'utf8',maxBuffer:8<<20})
    .split('\n').filter(l=>l.includes('/testdata/')).sort()
  const data = { source, go, os:env.GOOS, arch:env.GOARCH, cgo:0, casesHash:digest(bytes), registry,
    fixtures:{files:fixtures.length,sha256:digest(fixtures.join('\n'))}, tests:{} }
  for(const [pkg,group] of Object.entries(Object.groupBy(cases,c=>c.pkg))) {
    console.error(pkg)
    const selection = '^('+group.map(c=>c.test).join('|')+')$'
    const result = spawnSync('go',['test','-json','-count=1','-p','1','-parallel','1','-timeout','4m','-run',selection,'./'+pkg],
      {cwd:tree,env,encoding:'utf8',maxBuffer:32<<20,timeout:360000})
    if(result.error)throw result.error
    const events = result.stdout.trim().split('\n').filter(Boolean).map(line=>JSON.parse(line))
    const rejected=events.filter(e=>e.Action==='skip'||e.Action==='fail')
    if(result.status!==0||rejected.length){
      console.error(result.stderr.slice(-800))
      console.error(events.filter(e=>e.Action==='output' && !e.Output.startsWith('--- PASS')).slice(-10).map(e=>e.Output).join('').slice(-1800))
      throw Error('unqualified '+pkg+' '+rejected.map(e=>e.Test).join(', '))
    }
    for(const c of group) {
      const passed=events.filter(e=>e.Action==='pass' && e.Test===c.test)
      assert.equal(passed.length,1,'missing or duplicate test: '+c.test)
      data.tests[c.id] = { test:c.test, outcome:'pass',
        subtests:events.filter(e=>e.Action==='pass' && e.Test?.startsWith(c.test+'/')).length }
    }
  }
  writeFileSync(output,JSON.stringify(data,null,2)+'\n',{flag:'wx'})
} finally {
  rmSync(tree,{recursive:true,force:true})
}
