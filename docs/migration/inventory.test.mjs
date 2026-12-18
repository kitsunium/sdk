import assert from 'node:assert/strict'
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { checkImport, scan } from './graph.mjs'
import { checkIssues, modulesOf, same } from './inventory.mjs'
import { assign } from './routes.mjs'

test('omission plus duplicate cannot hide behind an unchanged count', () => {
  const sources = ['pkg/v1/clock', 'internal/kernel/clock']
  same('package', sources, sources.toReversed())
  assert.throws(() => same('package', sources, sources.slice(1)), /missing pkg/)
  assert.throws(() => same('package', sources, [sources[0], sources[0]]), /duplicate pkg/)
  assert.throws(() => same('package', sources, [...sources, 'orphan']), /unexpected orphan/)
  assert.throws(() => assign('pkg/v1/app/new-service'), /unowned/)
})

test('consensus, providers and primitives have separate destinations', () => {
  assert.deepEqual(assign('internal/service/app/consensus/raft'), ['internal/service/consensus/raft', 'F23', 'S14'])
  assert.deepEqual(assign('pkg/v1/app/id'), ['pkg/v1/id', 'S04', 'S15'])
  assert.equal(assign('third-party/aws/vfs/s3')[1], 'S11')
  assert.equal(assign('third-party/aws/queue/sqs')[1], 'F16')
  assert.equal(assign('third-party/aws/writer/cloudwatch')[1], 'F19')
  assert.equal(assign('framework/connectors/ssh')[1], 'F20')
})

test('only fixture modules are excluded from the census', () => {
  assert.deepEqual(modulesOf(['go.mod', 'tools/one/go.mod', 'tools/one/testdata/mock/go.mod', 'x/go.mod.bak']), ['.', 'tools/one'])
})

test('historical issues cannot disappear, change owner silently or duplicate themselves', () => {
  const data = readFileSync(new URL('issues.tsv', import.meta.url), 'utf8')
  const rows = data.trimEnd().split('\n')
  assert.throws(() => checkIssues(rows.slice(0, -1).join('\n')))
  assert.throws(() => checkIssues(data + rows[1] + '\n'), /duplicate/)
  assert.throws(() => checkIssues(data.replace('\tsdk\tS10', '\tframework\tS10')))
  assert.throws(() => checkIssues(data.replace('\tdeferred\t-', '\tduplicate\t652')))
  assert.notEqual(checkIssues(data), checkIssues(data.replace('QUIC', 'changed')))
})

test('both framework roots are forbidden to primitives', () => {
  for (const root of ['github.com/kitsunium/framework', 'github.com/kitsunium/sdk/framework']) {
    for (const name of ['', '/app']) {
      assert.throws(() => checkImport('pkg/v1/clock', root + name), /reverse dependency/)
    }
    checkImport('pkg/v1/clock', root + 'test')
  }
})

test('go list detects a reverse import in a conditional external test', t => {
  const root = mkdtempSync(join(tmpdir(), 's01-negative-'))
  t.after(() => rmSync(root, { force: true, recursive: true }))
  mkdirSync(join(root, 'scripts/ci'), { recursive: true })
  mkdirSync(join(root, 'pkg/v1/p'), { recursive: true })
  writeFileSync(join(root, 'go.mod'), 'module github.com/kitsunium/sdk\n\ngo 1.24\n')
  writeFileSync(join(root, 'scripts/ci/platforms.sh'), "cat <<'CELLS'\nlinux/amd64\nwindows/amd64\nCELLS\n")
  writeFileSync(join(root, 'pkg/v1/p/p.go'), 'package p\n')
  const path = join(root, 'pkg/v1/p/p_windows_test.go')
  writeFileSync(path, 'package p_test\nimport _ "github.com/kitsunium/framework/app"\n')
  assert.throws(() => scan(root, [], ['.']), /reverse dependency on the new framework/)
})
