import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { scan } from './graph.mjs'
import { base, checkIssues, inventory, modulesOf } from './inventory.mjs'

const here = fileURLToPath(new URL('.', import.meta.url))
const git = args => execFileSync('git', args, { cwd: join(here, '../..'), encoding: 'utf8', maxBuffer: 8 << 20 })
const mode = process.argv[2] ?? '--check'
if (!['--check', '--write', '--current'].includes(mode) || process.argv.length > 3) {
  throw Error('usage: node docs/migration/run.mjs [--check|--write|--current]')
}
const cohort = checkIssues(readFileSync(join(here, 'issues.tsv'), 'utf8'))
if (cohort !== 'de02fda1f043c0945fd14f819af2994aba31975494e4feed484aaa90ca8f3660') {
  throw Error('open issue cohort differs from S01')
}

// Never silently rebuild a smaller baseline from the post-migration tree.
const revision = mode === '--current' ? git(['rev-parse', 'HEAD']).trim() : base
const files = git(['ls-tree', '-r', '-z', '--full-tree', '--name-only', revision]).split('\0').slice(0, -1)
const root = mkdtempSync(join(tmpdir(), 'sdk-s01-'))
try {
  const archive = join(root, 'sdk.tar')
  git(['archive', '--output=' + archive, revision])
  execFileSync('tar', ['-xf', archive, '-C', root])
  const modules = modulesOf(files)
  const graph = scan(root, files, modules)
  if (mode === '--current') {
    process.stdout.write(git(['diff', '--name-status', base, revision, '--', '.', ':(exclude)docs/migration']))
  } else {
    const reports = inventory(root, files, graph)
    for (const [file, contents] of Object.entries(reports)) {
      const path = join(here, file)
      if (mode === '--write') writeFileSync(path, contents)
      else if (readFileSync(path, 'utf8') !== contents) throw Error('inventory drift in ' + file)
    }
  }
  console.log(revision, mode, files.length, 'files,', modules.length, 'modules,',
    graph.packages.size, 'packages,', graph.rows.length, 'edges')
} finally {
  rmSync(root, { force: true, recursive: true })
}
