// The baseline comes from the integrated S02 commit, independently of local
// changes to either generated Go declarations or the API index.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = fileURLToPath(new URL('.', import.meta.url))
const root = resolve(here,'../../..')
const baseline = '6d9e3ec42d673cd12b31be813502042f5ed48700'
const sdk = 'github.com/kitsunium/sdk'
const privateType = '*'+sdk+'/internal/kernel/errs.Error'
const env = { ...process.env, GOWORK: 'off', GOPROXY:'off', GOTOOLCHAIN:'local',
  GOENV:'off', GOFLAGS:'-p=1', GOMAXPROCS:'1', CGO_ENABLED:'0' }
function command(dir, bin, ...args) {
  return execFileSync(bin,args,{cwd:dir,env,encoding:'utf8',maxBuffer:32<<20})
}
const original = name => command(root,'git','show',baseline+':'+name)
function manifest() {
  const files = command(root,'git','ls-tree','-r','--name-only',baseline,'docs/api/sdk/pkg/v1').trim().split('\n')
  const rows = []
  const sentinels = []
  const accessors = new Set(['ReasonOf','PublicOf','PrivateOf'].map(name=>'go:'+sdk+'/pkg/v1/errs.'+name))
  for (const file of files) {
    const source = JSON.parse(original(file)).symbols
    const target = JSON.parse(readFileSync(join(root,file),'utf8')).symbols
    for (const symbol of source) {
      const wasSentinel = symbol.kind==='var' && symbol.canonical===privateType
      if (!wasSentinel && !accessors.has(symbol.id)) continue
      const matches = target.filter(item=>item.id===symbol.id)
      assert.equal(matches.length,1,symbol.id)
      const [next] = matches
      if (wasSentinel) {
        assert.equal(next.kind,'var',symbol.id)
        assert.equal(next.canonical,'error',symbol.id)
        assert.ok(symbol.code?.reason,symbol.id)
        assert.deepEqual(next.code,symbol.code,symbol.id)
        sentinels.push(symbol)
      } else {
        assert.equal(next.kind,'func',symbol.id)
        assert.equal(next.canonical,symbol.canonical,symbol.id)
        accessors.delete(symbol.id)
      }
      rows.push([symbol.id,symbol.kind+' '+symbol.canonical,next.kind+' '+next.canonical,
        symbol.code?.value??'-',symbol.code?.reason??'-'].join('\t'))
    }
  }
  assert.equal(accessors.size,0)
  assert.equal(new Set(sentinels.map(s=>s.id)).size,631)
  assert.equal(rows.length,634)
  return { sentinels, body:['symbol\tbefore\tafter\tcode\treason',...rows.sort(),''].join('\n') }
}

// Every variable is taken by address. A concrete pointer assigned to an
// error value would otherwise also satisfy an ordinary assignment check.
function bindings(symbols) {
  const paths = [...new Set(symbols.map(s=>s.package))].sort()
  const imports = paths.map((name,i)=>'p'+i+' "'+name+'"')
  const rows = symbols.map(s=>'{"'+s.id+'",&p'+paths.indexOf(s.package)+'.'+s.name+',"'+s.code.value+'","'+s.code.reason+'"},')
  return `package consumer_test
import (
  "testing"
  "github.com/kitsunium/sdk/pkg/v1/errs"
  ${imports.join('\n')}
)
func TestPublishedTypes(t *testing.T) {
  cases := []struct{id string; value *error; code,reason string}{
    ${rows.join('\n')}
  }
  for _,tc:=range cases {
    code,ok:=errs.CodeOf(*tc.value)
    if !ok||code.String()!=tc.code||!errs.HasReason(*tc.value,tc.reason) {
      t.Errorf("%s changed identity",tc.id)
    }
  }
}`
}

function external(sentinels) {
  const dir=mkdtempSync(join(tmpdir(),'sdk-s03-'))
  try {
    const work=JSON.parse(command(root,'go','work','edit','-json','go.work'))
    const mod=['module example.org/qualification','go 1.27.5']
    for (const entry of work.Use) {
      assert.match(entry.DiskPath,/^\.(?:\/[a-zA-Z0-9_-]+)*$/)
      const path=sdk+entry.DiskPath.slice(1)
      mod.push('require '+path+' v0.0.0','replace '+path+' => '+JSON.stringify(resolve(root,entry.DiskPath)))
    }
    writeFileSync(join(dir,'go.mod'),mod.join('\n')+'\n')
    copyFileSync(join(here,'testdata','provider_test.go'),join(dir,'provider_test.go'))
    writeFileSync(join(dir,'bindings_test.go'),bindings(sentinels))
    const result=spawnSync('go',['test','-json','-count=1','-mod=mod','-p=1','-parallel=1','.'],
      {cwd:dir,env,encoding:'utf8',maxBuffer:8<<20})
    if (result.error) throw result.error
    const events=result.stdout.trim().split('\n').filter(Boolean).map(line=>JSON.parse(line))
    const rejected=events.filter(e=>e.Action==='skip'||e.Action==='fail')
    if (result.status!==0||rejected.length) {
      console.error(result.stderr.slice(-800))
      console.error(events.filter(e=>e.Output).map(e=>e.Output).join('').slice(-2400))
      throw Error('unqualified consumer')
    }
    const passed=events.filter(e=>e.Test && e.Action==='pass').map(e=>e.Test).sort()
    assert.deepEqual(passed,['TestProviderBounds','TestProviderContract','TestPublishedTypes'])
    console.log(passed.join(', ')+', no skips')
  } finally {
    rmSync(dir,{recursive:true,force:true})
  }
}

const action=process.argv[2]
assert.ok(['--write','--check'].includes(action) && process.argv.length===3)
const {sentinels,body}=manifest()
const path=join(here,'changes.tsv')
if (action==='--write') writeFileSync(path,body)
else {
  assert.ok(readFileSync(path,'utf8')===body,'manifest drift')
  external(sentinels)
}
console.log(sentinels.length+' sentinels and 3 accessors, source '+baseline)
