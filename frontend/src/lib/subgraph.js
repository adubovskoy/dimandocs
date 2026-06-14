// computeSubgraph returns the subset of the graph to display for a search:
// the matched nodes, their direct (1-hop) neighbors, and every edge whose
// endpoints are both in that subset.
//
// nodes:   array of { id, ... }
// edges:   array of { source, target, ... }
// matchIds: iterable of node ids that matched the search
// returns { nodes, edges, matched: Set<id> }
export function computeSubgraph(nodes, edges, matchIds) {
  const matched = new Set(matchIds)
  const keep = new Set(matched)
  for (const e of edges) {
    if (matched.has(e.source)) keep.add(e.target)
    if (matched.has(e.target)) keep.add(e.source)
  }
  const subNodes = nodes.filter((n) => keep.has(n.id))
  const subEdges = edges.filter((e) => keep.has(e.source) && keep.has(e.target))
  return { nodes: subNodes, edges: subEdges, matched }
}
