import test from 'node:test'
import assert from 'node:assert/strict'
import { isNewer, versionAtLeast } from '../src/lib/versions.ts'

test('release precedence', () => {
  for (const [a, b] of [['v0.1.53', 'v0.1.53-rc.1'], ['v1.0-rc.10', '1.0-rc.9'], ['1-beta', '1-1'], ['v1.0.10', 'v1.0.9']]) {
    assert.ok(isNewer(a, b))
    assert.equal(isNewer(b, a), false)
    assert.equal(versionAtLeast(b, a), false)
    assert.ok(versionAtLeast(a, b))
  }
  assert.ok(versionAtLeast('v1.0.1+123', '1.0.1'))
  assert.equal(isNewer('v1.0.1+123', '1.0.1'), false)
  assert.equal(versionAtLeast('dev', 'v1.0.1'), false)
  assert.equal(isNewer('1.0.1', 'dev'), undefined)
  assert.equal(isNewer('', '1.0.1'), undefined)
  assert.equal(isNewer('latest', 'dev'), undefined)
  assert.equal(versionAtLeast('dev', 'dev'), false)
})
