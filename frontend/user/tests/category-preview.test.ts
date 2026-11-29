import assert from 'node:assert/strict'
import test from 'node:test'
import { loadCategoryPreview } from '../src/utils/categoryPreview.ts'

test('category preview checks later pages for available products and stops after three', async () => {
  const calls: number[] = []
  const pages = [
    [{ id: 1, is_sold_out: true }, { id: 2, stock_status: 'low_stock' }],
    [{ id: 3, stock_status: 'out_of_stock' }, { id: 4, stock_status: 'unlimited' }, { id: 5, stock_status: 'in_stock' }],
  ]
  const items = await loadCategoryPreview(async page => {
    calls.push(page)
    return { products: pages[page - 1], totalPages: 3 }
  }, 3, () => true)
  assert.deepEqual(items.map(({ id }) => id), [2, 4, 5])
  assert.deepEqual(calls, [1, 2])
})

test('category preview uses sold-out products only to fill the available slots', async () => {
  const items = await loadCategoryPreview(async () => ({
    products: [{ id: 1, is_sold_out: true }, { id: 2, stock_status: 'in_stock' }, { id: 3, stock_status: 'out_of_stock' }, { id: 4, is_sold_out: true }],
    totalPages: 1,
  }), 3, () => true)
  assert.deepEqual(items.map(({ id }) => id), [2, 1, 3])
})

test('category preview leaves empty categories empty', async () => {
  const items = await loadCategoryPreview(async () => ({ products: [], totalPages: 0 }), 3, () => true)
  assert.deepEqual(items, [])
})

test('a superseded preview ignores a late response', async () => {
  let current = true
  const items = await loadCategoryPreview(async () => {
    current = false
    return { products: [{ id: 1 }], totalPages: 1 }
  }, 3, () => current)
  assert.deepEqual(items, [])
})
