/** Extract direct edges, keeping test imports and the platform that selected them. */
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'

const prefix = 'github.com/kitsunium/sdk/'
const framework = 'github.com/kitsunium/framework'
const fields = ['ImportPath', 'Imports', 'TestImports', 'XTestImports', 'GoFiles', 'CgoFiles', 'TestGoFiles', 'XTestGoFiles']
const format = fields.map((f, i) => i ? '{{join .' + f + ' ","}}' : '{{.' + f + '}}').join('|')

export function checkImport(from, to) {
  if (to === framework || to.startsWith(framework + '/')) {
    throw Error('reverse dependency on the new framework: ' + from + ' -> ' + to)
  }
  if (/^(internal|pkg|third-party)\//.test(from) && (to === prefix + 'framework' || to.startsWith(prefix + 'framework/'))) {
    throw Error('reverse dependency on the old framework: ' + from + ' -> ' + to)
  }
}

function collect(cwd, patterns, cell, tags) {
  const [GOOS, GOARCH] = cell.split('/')
  const env = { ...process.env, GOOS, GOARCH, CGO_ENABLED: '0', GOFLAGS: '-p=1',
    GOMAXPROCS: '1', GOWORK: 'off', GOEXPERIMENT: '' }
  const lines = execFileSync('go', ['list', '-mod=readonly', '-tags=' + tags, '-f', format, ...patterns],
    { cwd, env, encoding: 'utf8', maxBuffer: 8 << 20 }).trim()
  if (!lines) throw Error('empty package set: ' + cwd + ' ' + cell)
  return lines.split('\n').map(line => line.split('|'))
}

export function scan(root, files, modules) {
  const cells = readFileSync(join(root, 'scripts/ci/platforms.sh'), 'utf8')
    .split("cat <<'CELLS'\n")[1].split('\nCELLS')[0].split('\n')
  const variants = cells.map(cell => [cell, ''])
  // These are source-selection checks, never claims about the execution of a suite.
  variants.push(['linux/amd64', 'integration,localstack,dmcrypt,loopdebug,goexperiment.simd,race'])
  const edges = new Map(), active = new Set(), packages = new Set()
  const probes = files.filter(p => p.endsWith('/main.go') && p.includes('/testdata/')).map(dirname)
  for (const [cell, tags] of variants) {
    const label = tags ? cell + '+extra' : cell
    console.error('Scanning ' + label)
    for (const mod of modules) {
      const cwd = join(root, mod)
      const patterns = ['./...']
      for (const p of probes) {
        const owner = modules.filter(m => p.startsWith(m + '/')).sort((a,b) => b.length-a.length)[0] ?? '.'
        if (owner === mod) patterns.push('./' + relative(cwd, join(root, p)))
      }
      for (const [path, prod, test, external, ...selected] of collect(cwd, patterns, cell, tags)) {
        if (!path.startsWith(prefix)) throw Error('unexpected package ' + path)
        const from = path.slice(prefix.length)
        packages.add(from)
        for (const list of selected) {
          for (const name of list.split(',').filter(Boolean)) active.add(join(from, name))
        }
        for (const [kind, imports] of [['prod', prod], ['test', test], ['xtest', external]]) {
          for (const imp of imports.split(',').filter(Boolean)) {
            checkImport(from, imp)
            if (!imp.startsWith(prefix)) continue
            const key = [from, kind, imp.slice(prefix.length)].join('\t')
            if (!edges.has(key)) edges.set(key, new Set())
            edges.get(key).add(label)
          }
        }
      }
    }
  }
  const rows = [...edges].sort(([a],[b]) => a < b ? -1 : a > b ? 1 : 0).map(([edge, labels]) =>
    edge + '\t' + (labels.size === variants.length ? '*' : [...labels].join(',')))
  return { rows, active, packages, cells }
}
