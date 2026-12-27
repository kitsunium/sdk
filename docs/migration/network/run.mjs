import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { checkConsumer } from '../consumer.mjs'

const root = fileURLToPath(new URL('../../../', import.meta.url))
const fixtures = ['transport_test.go', 'peer_test.go']
const sources = Object.fromEntries(fixtures.map(name =>
  [name, readFileSync(new URL('testdata/' + name, import.meta.url))]))
checkConsumer(root, sources, [
  'TestStream', 'TestDatagram', 'TestInstanceIsolation', 'TestOptionRefusal',
  'TestBindRecovery', 'TestStartCancellation', 'TestShutdownInFlight',
  'TestDeadline', 'TestPeerAdmission', 'TestPeerCredentials',
  'TestPacketDrain', 'TestDrainBudget', 'TestMultipleListeners', 'TestCancelDuringBind',
], { primitivesOnly: true })
