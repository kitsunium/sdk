// Run the checked-in fixtures in an independent module without network access.
// This validates source imports, not resolution of published versions.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

const sdk = 'github.com/kitsunium/sdk'
const env = { ...process.env, GOWORK: 'off', GOPROXY:'off', GOTOOLCHAIN:'local',
  GOENV:'off', GOFLAGS:'-p=1', GOMAXPROCS:'1', CGO_ENABLED:'0' }

export function checkConsumer(root, sources, expected, { primitivesOnly = false } = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'sdk-consumer-'))
  try {
    const work = JSON.parse(execFileSync('go', ['work','edit','-json','go.work'], { cwd: root, env }))
    const mod = ['module example.org/qualification', 'go ' + work.Go]
    for (const entry of work.Use) {
      assert.match(entry.DiskPath,/^\.(?:\/[a-zA-Z0-9_-]+)*$/)
      const path = sdk + entry.DiskPath.slice(1)
      if (primitivesOnly && !(path === sdk+'/internal' || path.startsWith(sdk+'/pkg/v1/') && path !== sdk+'/pkg/v1/app')) continue
      mod.push('require '+path+' v0.0.0','replace '+path+' => '+JSON.stringify(resolve(root,entry.DiskPath)))
    }
    writeFileSync(join(dir,'go.mod'),mod.join('\n')+'\n')
    for (const [file, contents] of Object.entries(sources)) {
      assert.match(file, /^[a-z0-9_]+_test\.go$/)
      writeFileSync(join(dir,file), contents)
    }
    if (primitivesOnly) {
      const imports = execFileSync('go', ['list','-test','-deps','-mod=mod','.'], {cwd:dir,env,encoding:'utf8'})
      assert.doesNotMatch(imports, /^github\.com\/kitsunium\/(?:framework|sdk\/(?:framework|(?:pkg\/v1|internal\/(?:core|service))\/app))(?:\/|\s|$)/m)
    }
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
    assert.deepEqual(passed,expected.toSorted())
    console.log(passed.join(', ')+', no skips')
  } finally {
    rmSync(dir,{recursive:true,force:true})
  }
}
