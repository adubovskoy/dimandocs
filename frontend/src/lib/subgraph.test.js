import { test } from 'node:test'
import assert from 'node:assert/strict'
import { computeSubgraph } from './subgraph.js'

const nodes = [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'd' }]
const edges = [
  { source: 'a', target: 'b', type: 'link' },
  { source: 'b', target: 'c', type: 'similar' },
  { source: 'c', target: 'd', type: 'link' },
]

test('includes matches and their 1-hop neighbors', () => {
  const r = computeSubgraph(nodes, edges, ['a'])
  assert.deepEqual(r.nodes.map((n) => n.id).sort(), ['a', 'b'])
  assert.equal(r.edges.length, 1)
  assert.equal(r.edges[0].source, 'a')
  assert.ok(r.matched.has('a'))
})

test('keeps an edge only when both endpoints are in the subset', () => {
  const r = computeSubgraph(nodes, edges, ['b'])
  assert.deepEqual(r.nodes.map((n) => n.id).sort(), ['a', 'b', 'c'])
  assert.deepEqual(r.edges.map((e) => e.type).sort(), ['link', 'similar'])
})

test('empty matches yield an empty subgraph', () => {
  const r = computeSubgraph(nodes, edges, [])
  assert.equal(r.nodes.length, 0)
  assert.equal(r.edges.length, 0)
})
