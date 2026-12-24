// S01 records the destination of the existing contract. A new orchestration
// built over that contract does not acquire ownership of the primitive.
const app = {
  cli: 'F12', config: 'F06', consensus: 'F23', events: 'S04', forward: 'F19',
  health: 'F06', i18n: 'F12', id: 'S04', lifecycle: 'F06', lock: 'S04',
  mail: 'F18', resilience: 'F13', scheduler: 'F17', statemachine: 'F17',
  validation: 'S04', view: 'F12',
}

const engines = {
  apptest: 'F22', config: 'F06', job: 'F17', jobs: 'F17', mail: 'F18', otlp: 'F19',
  plug: 'F05', queue: 'F16', server: 'F08', store: 'F14', storetest: 'F14',
  stream: 'F16', studio: 'F22', workflow: 'F17',
}

function route(target, transfer, cleanup) {
  if (!transfer || !cleanup) throw Error('unowned capability ' + target)
  return [target, transfer, cleanup]
}

function destinationOfFramework(path) {
  const relative = path.slice('framework/'.length).replace(/^internal\/(core\/|service\/)?/, '')
  const [family, name] = relative.split('/')
  if (family === 'app') {
    const engine = name?.replace(/engine$/, '')
    return route(path.slice('framework/'.length), name ? engines[engine] : 'F13', 'S13')
  }
  if (family === 'connectors') return route(relative, name === 'ssh' ? 'F20' : 'F15', 'S13')
  if (family === 'model') return route(relative, 'F13', 'S13')
  if (family === 'telemetry') return route('telemetry', 'F19', 'S13')
  if (!['entitlement','git','gate','selfupdate'].includes(family)) throw Error(path)
  return route('distribution/' + path.slice('framework/'.length), 'F20', 'S13')
}

export function assign(path) {
  if (path.includes('/testdata/')) {
    if (path.startsWith('framework/')) return route(path.slice('framework/'.length), 'F22', 'S13')
    if (path.startsWith('third-party/ebpf/')) return route(path, 'S11', 'S16')
    throw Error(path)
  }
  if (path.startsWith('tools/')) return route(path, 'S08', 'S18')
  if (path === 'e2e/integration/sql') return route(path, 'S07', 'S18')
  if (/^e2e\/integration\/(queue|writer|internal)($|\/)/.test(path)) {
    const task = { queue: 'F16', writer: 'F19', internal: 'F22' }
    return route(path, task[path.split('/')[2]], 'S18')
  }
  if (path === 'e2e' || path.startsWith('e2e/')) return route(path, 'S02', 'S18')
  if (path.startsWith('framework/')) return destinationOfFramework(path)
  if (path.startsWith('internal/kernel/')) return route(path, path.endsWith('/errs') ? 'S03' : 'S07', 'S18')
  if (path.startsWith('third-party/')) {
    if (/\/(writer|queue)\//.test(path) || path.endsWith('/queue')) {
      const writer = path.includes('/writer/')
      return route('providers/' + path.slice('third-party/'.length), writer ? 'F19' : 'F16', 'S16')
    }
    return route(path, 'S11', 'S16')
  }
  const rel = path.replace(/^(pkg\/v1|internal\/(core|service))\//, '')
  const [family, item, sub] = rel.split('/')
  if (family === 'app') {
    if (item === 'consensus') {
      const task = { machine: 'F24', multi: 'F25', raft: 'F23', wire: 'F23' }
      return route(path.replace(/^pkg\/v1\/app\//, '').replace('/app/', '/'),
        sub ? task[sub] : path.startsWith('internal/service/') ? 'F25' : 'F23', 'S14')
    }
    const task = app[item]
    return route(task === 'S04' ? path.replace('/app/', '/') : path.replace(/^pkg\/v1\//, ''), task, 'S15')
  }
  if (family === 'data') {
    if (item === 'codec' || item === 'transform') return route(path, 'S06', 'S17')
    return route(path, 'S07', 'S16')
  }
  if (family === 'net') return route(path, 'S05', 'S17')
  if (family === 'observe') {
    if (sub === 'writer' || sub === 'otlp' || item === 'otel') {
      return route(path.replace(/^pkg\/v1\//, ''), 'F19', 'S17')
    }
    return route(path, 'S07', 'S17')
  }
  if (family === 'proc' || family === 'security') return route(path, 'S07', 'S17')
  if (['crypto','clock','collections','concur','errs'].includes(family)) {
    return route(path, family === 'errs' ? 'S03' : 'S07', 'S18')
  }
  throw Error('unclassified package ' + path)
}

// Move the orchestration in mixed packages, keeping a single owner of
// each declaration. The scanner expands these selectors to exact Go IDs.
const splits = [
  ['app/scheduler', 'Every Parse ParseInLocation Schedule InvalidExpression InvalidInterval InvalidLocation UnreachableSchedule UnsupportedSyntax', 'schedule', 'S04'],
  ['app/health', 'Check SelfCheck', 'probe', 'S04'],
  ['app/resilience', 'Backoff JitterMode JitterAdditive JitterDecorrelated JitterFull', 'backoff', 'S04'],
  ['app/statemachine', 'ParseTrigger Trigger Transition TriggerDeadline TriggerDelay TriggerEvent TriggerGuard TriggerStart TriggerUnknown CodeTriggerUnknown', 'transition', 'S04'],
  ['data/docstore', 'SQLMigration SQLVersionsMigration SQLVersionsTrashIndexMigration', 'app/store/migrations', 'F14'],
  ['data/queue', 'Consume ConsumerConfig Handler ConsumerMisconfigured DefaultPollInterval DefaultSettleTimeout', 'app/queue', 'F16'],
  ['data/stream', 'Subscribe SubscriberConfig Handler SubscriberMisconfigured CodeSubscriberMisconfigured CommitAfterHandler CommitByHandler CommitMode ParkConfig', 'app/stream', 'F16'],
  ['net/server', 'CORS CORSValue CORSMisconfigured Compress CompressInvalid CompressValue', 'app/server/http', 'F09'],
  ['observe/logger', 'FromConfig FromConfigWithLevel DefaultMulti NewWriterSink NewMulti', 'telemetry/export', 'F19'],
  ['proc/service', 'NewUnit Unit Config Restart RestartAlways RestartMode RestartModeDebug RestartModeDirect RestartModeNormal RestartNo RestartOnAbnormal RestartOnAbort RestartOnFailure RestartOnSuccess RestartOnWatchdog', 'proc/supervision', 'F21'],
]

const assembly = [
  [/^(config|setting|main|activity|loop|hold|watch|app_profiles)(_|$)/, 'app/lifecycle', 'F06'],
  [/^(listener|request|endpoint|static|expose)(_|$)/, 'app/server', 'F08'],
  [/^(cli|command|catalog)(_|$)/, 'app/cli', 'F12'],
  [/^(database|migration|transaction|transact|query|store|history|revisions|records|trash|retention)(_|$)/, 'app/store', 'F14'],
  [/^(topic|consumer)(_|$)/, 'app/queue', 'F16'],
  [/^(job|workflow)(_|$)/, 'app/jobs', 'F17'],
  [/^mailer(_|$)/, 'app/mail', 'F18'],
  [/^(telemetry|otlp)(_|$)/, 'telemetry', 'F19'],
  [/^(auth|access|privacy|roles|passwords|supervision|secret|secretstore|seal|daemon)(_|$)/, 'app/security', 'F21'],
  [/^(introspect|app_analysis)(_|$)/, 'app/studio', 'F22'],
]

const prefix = 'go:github.com/kitsunium/sdk/'

// A public forwarder has no alias owner in genindex. Use kit's binding to
// distinguish the wire protocol from the node and its storage operations.
export function consensusBindings(design) {
  const bindings = new Map()
  for (const block of design.split('\n      - func:\n').slice(1)) {
    const body = block.split(/\n(?= {0,7}\S)/, 1)[0]
    const binding = body.match(/^          forward: (svcconsensus|wire)\.(\w+)(\[.*\])?$/m)
    if (!binding) continue
    const name = body.match(/^          name: (\w+)$/m)?.[1]
    if (!name || bindings.has(name)) throw Error('ambiguous consensus binding ' + name)
    const dir = binding[1] === 'wire' ? 'consensus/wire' : 'consensus'
    bindings.set(name, 'internal/service/app/' + dir + '.' + binding[2] + (binding[3] ? '[...]' : ''))
  }
  return bindings
}

// genindex covers exported and interface methods. kit's file declarations
// add private methods without attributing promoted methods to an embedding type.
export function inheritMethods(byID, decisions, read) {
  const packages = new Set()
  for (const id of decisions.keys()) {
    if (byID.get(id)?.kind === 'type') packages.add(id.split('.')[0])
  }
  function inherit(id, type) {
    if (decisions.has(id) || !decisions.has(type) || byID.get(type)?.kind !== 'type') return
    decisions.set(id, decisions.get(type))
  }
  const indexed = new Set()
  for (const [id, symbol] of byID) {
    const pkg = id.split('.')[0]
    if (symbol.kind !== 'method' || !packages.has(pkg)) continue
    // kit spells (*Command[...]).Allow as (*Command).Allow in the file list.
    indexed.add(id.replace('[...]', ''))
    inherit(id, pkg + '.' + symbol.recv)
  }
  for (const pkg of packages) {
    const model = read('design/behaviour/' + pkg + '/classes.yaml')
    const files = model.match(/^files:\n((?: +.*\n)+)/m)?.[1]
    if (!files || !files.includes('  - decls:')) throw Error('missing file declarations for ' + pkg)
    for (const [, method] of files.matchAll(/^      - (\S+\.\S+)$/gm)) {
      const id = pkg + '.' + method
      if (indexed.has(id)) continue
      const match = method.match(/^(?:\(\*(\w+)\)|(\w+))\.\w+$/)
      if (!match) throw Error('invalid method ID ' + id)
      inherit(id, pkg + '.' + (match[1] ?? match[2]))
    }
  }
}

export function splitSymbols(symbols, read) {
  const byID = new Map(symbols.map(s => [s.id.slice(prefix.length), s]))
  const bindings = consensusBindings(read('design/app/consensus.yaml'))
  const decisions = new Map()
  function set(id, target, ticket) {
    if (!byID.has(id)) throw Error('missing symbol ' + id)
    if (decisions.has(id)) throw Error('double assignment ' + id)
    decisions.set(id, [target, ticket])
  }
  for (const [family, names, target, ticket] of splits) {
    for (const name of names.split(' ')) {
      for (const layer of ['pkg/v1/', 'internal/core/', 'internal/service/']) {
        const id = layer + family + '.' + name
        if (!byID.has(id) && layer !== 'pkg/v1/') continue
        set(id, (layer === 'pkg/v1/' && ticket.startsWith('F') ? '' : layer) + target, ticket)
      }
    }
  }
  for (const [id, symbol] of byID) {
    const file = symbol.file.split('/').pop().replace(/\.go$/, '')
    if (/^framework\/(internal\/)?app\./.test(id)) {
      for (const [pattern, target, ticket] of assembly) {
        if (pattern.test(file)) set(id, target, ticket)
      }
    }
    if (/^internal\/service\/app\/consensus\./.test(id) &&
        (/^(backup|offline|datadir|filelog|initlog|preflight|snapshot|memlog|memsnap)$/.test(file) ||
         (file === 'observed' && ['OpenSnapshot', 'ImportObserved', 'ImportParams'].includes(symbol.name)))) {
      set(id, 'consensus/storage', 'F24')
    }
    if (/^pkg\/v1\/app\/consensus\./.test(id) && symbol.kind !== 'func') {
      if (/^(DataDir|Backup|Offline|Snapshot|Restore|FileLog|Import|Recover)/.test(symbol.name))
        set(id, 'consensus/storage', 'F24')
      else if (/^(Node|TCP|Transport|MemoryTransport|MemoryNetwork|Bootstrap|Start|Config|Health)/.test(symbol.name))
        set(id, 'consensus/node', 'F25')
    }
  }
  for (const [id, symbol] of byID) {
    if (!id.startsWith('pkg/v1/app/consensus.') || symbol.kind !== 'func') continue
    const impl = bindings.get(symbol.name)
    if (byID.get(impl)?.kind !== 'func') throw Error('missing consensus implementation for ' + id)
    if (impl.startsWith('internal/service/app/consensus/wire.')) continue // F23 by default
    set(id, ...(decisions.get(impl) ?? ['consensus/node', 'F25']))
  }
  // An alias exposes an implementation decision even when it has a new name.
  for (const [id, symbol] of byID) {
    const owner = symbol.owner?.slice(prefix.length)
    if (decisions.has(id) || !decisions.has(owner) || symbol.kind !== 'alias') continue
    const [target, ticket] = decisions.get(owner)
    set(id, target.replace(/^internal\/(service|core)\//, ticket.startsWith('S') ? 'pkg/v1/' : ''), ticket)
  }
  inheritMethods(byID, decisions, read)
  return decisions
}
