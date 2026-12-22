import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { checkConsumer } from '../consumer.mjs'

const root = fileURLToPath(new URL('../../../', import.meta.url))
checkConsumer(root, {
  'primitives_test.go': readFileSync(new URL('testdata/primitives_test.go', import.meta.url)),
}, [
  'TestInjectProbe', 'TestCustomForwardStats', 'TestTimeAndTransition', 'TestTypedEvent', 'TestFence',
], { primitivesOnly: true })
