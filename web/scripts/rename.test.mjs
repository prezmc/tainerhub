// Tests for src/rename.ts (renaming a stack). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { renamedVolume, stackNameProblem } from '../src/rename.ts'

test('new stack names follow compose project names', () => {
  assert.equal(stackNameProblem('store', 'shop'), '')
  assert.equal(stackNameProblem('store-2_b', 'shop'), '')
  assert.match(stackNameProblem('', 'shop'), /Enter a name/)
  assert.match(stackNameProblem('shop', 'shop'), /called shop already/)
  assert.match(stackNameProblem('Store', 'shop'), /lowercase/)
  assert.match(stackNameProblem('-store', 'shop'), /starting with a letter or digit/)
  assert.match(stackNameProblem('my store', 'shop'), /lowercase/)
  assert.match(stackNameProblem('../x', 'shop'), /lowercase/)
  assert.match(stackNameProblem('a'.repeat(64), 'shop'), /63/)
  assert.equal(stackNameProblem('a'.repeat(63), 'shop'), '')
})

test('copied volumes take the new name', () => {
  assert.equal(renamedVolume('shop_data', 'shop', 'store'), 'store_data')
  assert.equal(renamedVolume('shop_db_data', 'shop', 'store'), 'store_db_data')
  assert.equal(renamedVolume('shopping_data', 'shop', 'store'), 'shopping_data')
})
