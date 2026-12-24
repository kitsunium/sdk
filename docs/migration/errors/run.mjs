// The baseline comes from the integrated S02 commit, independently of local
// changes to either generated Go declarations or the API index.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { checkConsumer } from '../consumer.mjs'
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
    // Keep the baseline IDs in the S03 manifest, but compile their S04 owners.
    if (file.endsWith('/app.json')) {
      for (const name of ['events', 'id', 'lock', 'validation']) {
        const path = join(root, 'docs/api/sdk/pkg/v1', name + '.json')
        target.push(...JSON.parse(readFileSync(path,'utf8')).symbols)
      }
    }
    for (const symbol of source) {
      const wasSentinel = symbol.kind==='var' && symbol.canonical===privateType
      if (!wasSentinel && !accessors.has(symbol.id)) continue
      const currentID = symbol.id.replace(/\/pkg\/v1\/app\/(events|id|lock|validation)\./, '/pkg/v1/$1.')
      const matches = target.filter(item=>item.id===currentID)
      assert.equal(matches.length,1,symbol.id)
      const [next] = matches
      if (wasSentinel) {
        assert.equal(next.kind,'var',symbol.id)
        assert.equal(next.canonical,'error',symbol.id)
        assert.ok(symbol.code?.reason,symbol.id)
        assert.deepEqual(next.code,symbol.code,symbol.id)
        sentinels.push(next)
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

const action=process.argv[2]
assert.ok(['--write','--check'].includes(action) && process.argv.length===3)
const {sentinels,body}=manifest()
const path=join(here,'changes.tsv')
if (action==='--write') writeFileSync(path,body)
else {
  assert.ok(readFileSync(path,'utf8')===body,'manifest drift')
  checkConsumer(root, {
    'provider_test.go': readFileSync(join(here,'testdata','provider_test.go')),
    'bindings_test.go': bindings(sentinels),
  }, ['TestProviderBounds','TestProviderContract','TestPublishedTypes'])
}
console.log(sentinels.length+' sentinels and 3 accessors, source '+baseline)
