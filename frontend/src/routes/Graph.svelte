<script>
  import { onMount, onDestroy } from 'svelte'
  import cytoscape from 'cytoscape'
  import fcose from 'cytoscape-fcose'
  import { getGraph } from '../lib/api.js'
  import { search, debounce } from '../lib/api.js'
  import { computeSubgraph } from '../lib/subgraph.js'

  cytoscape.use(fcose)

  let container
  let cy = null
  let loading = $state(true)
  let error = $state(null)
  let meta = $state(null)
  let nodeCount = $state(0)
  let edgeCount = $state(0)

  // Reactive UI state
  let active = $state(null) // { id, title, group, connections: [...] }
  let pinned = $state(false)
  let simThreshold = $state(0)

  let searchQuery = $state('')
  let searchActive = $state(false)
  let noMatches = $state(false)

  // Non-reactive graph data for panel lookups
  let allEdges = []
  const titleById = new Map()
  let pinnedId = null

  // Non-reactive caches for search/subgraph.
  let allNodes = []
  // Reactive: the panel's "Jump to match" guard reads this in the template.
  let resultByPath = $state(new Map())
  const layoutOpts = { name: 'fcose', animate: false, randomize: true, packComponents: true, nodeRepulsion: 9000, idealEdgeLength: 110, nodeSeparation: 130, numIter: 2500 }

  let makeElements = null

  const palette = ['#6366f1', '#22c55e', '#f59e0b', '#ef4444', '#06b6d4', '#a855f7', '#ec4899', '#84cc16']
  const truncate = (s, n = 26) => (s && s.length > n ? s.slice(0, n - 1) + '…' : s || '')

  function fit() {
    if (cy) cy.fit(undefined, 40)
  }

  function buildConnections(id) {
    const out = []
    for (const e of allEdges) {
      let other = null
      let mine = false
      if (e.source === id) { other = e.target; mine = true }
      else if (e.target === id) { other = e.source; mine = false }
      else continue
      const matches = (e.matches || []).map((m) => ({
        self: mine ? m.sourceSection : m.targetSection,
        other: mine ? m.targetSection : m.sourceSection,
        otherAnchor: mine ? m.targetAnchor : m.sourceAnchor,
        otherSnippet: mine ? m.targetSnippet : m.sourceSnippet,
        score: m.score,
      }))
      out.push({
        otherId: other,
        otherTitle: titleById.get(other) || other,
        type: e.type,
        weight: e.weight,
        matches,
      })
    }
    out.sort((a, b) => b.weight - a.weight)
    return out
  }

  function focus(id) {
    active = id
      ? { id, title: titleById.get(id) || id, connections: buildConnections(id) }
      : null
    if (!cy) return
    cy.batch(() => {
      cy.elements().removeClass('focus nbr faded')
      if (!id) return
      const node = cy.getElementById(id)
      if (node.empty()) return
      const nb = node.closedNeighborhood()
      cy.elements().not(nb).addClass('faded')
      node.addClass('focus')
      node.neighborhood('node').addClass('nbr')
    })
  }

  function applyThreshold() {
    if (!cy) return
    cy.batch(() => {
      cy.edges('[type="similar"]').forEach((e) => {
        if (e.data('weight') < simThreshold) e.addClass('hidden')
        else e.removeClass('hidden')
      })
    })
  }

  function rebuild(nodes, edges, matched) {
    if (!cy || !makeElements) return
    cy.elements().remove()
    cy.add(makeElements(nodes, edges))
    cy.batch(() => {
      matched.forEach((id) => {
        const node = cy.getElementById(id)
        const r = resultByPath.get(id)
        const score = r && typeof r.Score === 'number' ? ` · ${r.Score.toFixed(2)}` : ''
        node.data('matchLabel', `${node.data('label')}${score}`)
        node.addClass('match')
      })
    })
    cy.one('layoutstop', fit)
    cy.layout(layoutOpts).run()
  }

  function restoreFull() {
    if (!cy || !makeElements) return
    cy.elements().remove()
    cy.add(makeElements(allNodes, allEdges))
    cy.one('layoutstop', fit)
    cy.layout(layoutOpts).run()
  }

  async function runSearch() {
    const q = searchQuery.trim()
    if (!q) {
      clearSearch()
      return
    }
    let results = []
    try {
      results = await search(q)
    } catch (e) {
      error = e.message
      return
    }
    resultByPath = new Map(results.map((r) => [r.RelPath, r]))
    const { nodes, edges, matched } = computeSubgraph(allNodes, allEdges, results.map((r) => r.RelPath))
    noMatches = matched.size === 0
    if (noMatches) {
      // Keep the full graph on screen; just signal no matches.
      return
    }
    pinned = false
    pinnedId = null
    focus(null)
    rebuild(nodes, edges, matched)
    searchActive = true
  }

  const debouncedSearch = debounce(runSearch, 300)

  function clearSearch() {
    searchQuery = ''
    noMatches = false
    if (searchActive) {
      searchActive = false
      resultByPath = new Map()
      pinned = false
      pinnedId = null
      focus(null)
      restoreFull()
    }
  }

  function openDoc(id) {
    if (id && window.__navigate) window.__navigate(`/doc/${id}`)
  }

  function openSection(id, anchor, snippet) {
    if (!id || !window.__navigate) return
    const href = anchor ? `/doc/${id}#${anchor}` : `/doc/${id}`
    window.__navigate(href, { anchor: anchor || '', snippet: snippet || '' })
  }

  onMount(async () => {
    try {
      const data = await getGraph()
      const nodes = Array.isArray(data?.nodes) ? data.nodes : []
      const edges = Array.isArray(data?.edges) ? data.edges : []
      meta = data?.meta ?? null
      // Default the slider to the configured minimum similarity (dimandocs.json).
      if (meta && typeof meta.similarityThreshold === 'number') {
        simThreshold = meta.similarityThreshold
      }
      nodeCount = nodes.length
      edgeCount = edges.length
      allEdges = edges
      allNodes = nodes
      nodes.forEach((n) => titleById.set(n.id, n.title || n.relPath))

      const groups = [...new Set(nodes.map((n) => n.group))]
      const colorFor = (g) => palette[Math.max(0, groups.indexOf(g)) % palette.length]

      const buildElements = (ns, es) => [
        ...ns.map((n) => {
          const full = n.title || n.relPath
          return {
            data: { id: n.id, label: truncate(full), fullLabel: full, relPath: n.relPath, group: n.group, degree: n.degree, color: colorFor(n.group) },
          }
        }),
        ...es.map((e, i) => ({
          data: { id: `e${i}`, source: e.source, target: e.target, type: e.type, weight: e.weight },
        })),
      ]
      // Expose for rebuilds outside onMount.
      makeElements = buildElements
      const elements = buildElements(nodes, edges)

      if (nodeCount === 0) {
        loading = false
        return
      }

      cy = cytoscape({
        container,
        elements,
        minZoom: 0.1,
        maxZoom: 3,
        style: [
          {
            selector: 'node',
            style: {
              'background-color': 'data(color)',
              label: 'data(label)',
              'font-size': 8,
              color: '#94a3b8',
              'text-opacity': 0.4,
              'text-valign': 'bottom',
              'text-halign': 'center',
              'text-margin-y': 2,
              width: 'mapData(degree, 0, 10, 14, 46)',
              height: 'mapData(degree, 0, 10, 14, 46)',
            },
          },
          {
            selector: 'node.nbr',
            style: {
              label: 'data(label)',
              'font-size': 9,
              color: '#cbd5e1',
              'text-opacity': 1,
              'text-valign': 'bottom',
              'text-halign': 'center',
              'text-margin-y': 3,
              'text-background-color': '#0f172a',
              'text-background-opacity': 0.65,
              'text-background-padding': 2,
              'text-background-shape': 'roundrectangle',
            },
          },
          {
            selector: 'node.focus',
            style: {
              label: 'data(fullLabel)',
              'font-size': 13,
              color: '#f8fafc',
              'text-opacity': 1,
              'text-wrap': 'wrap',
              'text-max-width': 200,
              'text-valign': 'bottom',
              'text-halign': 'center',
              'text-margin-y': 4,
              'text-background-color': '#0f172a',
              'text-background-opacity': 0.95,
              'text-background-padding': 3,
              'text-background-shape': 'roundrectangle',
              'border-width': 3,
              'border-color': '#f8fafc',
              'z-index': 9999,
            },
          },
          {
            selector: 'node.match',
            style: {
              'border-width': 4,
              'border-color': '#facc15',
              label: 'data(matchLabel)',
              'font-size': 10,
              color: '#facc15',
              'text-opacity': 1,
              'text-valign': 'bottom',
              'text-halign': 'center',
              'text-margin-y': 3,
            },
          },
          { selector: 'node.faded', style: { opacity: 0.2 } },
          {
            selector: 'edge[type="link"]',
            style: { 'line-color': '#94a3b8', width: 'mapData(weight, 0, 1, 1.5, 4)', 'curve-style': 'bezier' },
          },
          {
            selector: 'edge[type="similar"]',
            style: { 'line-color': '#64748b', 'line-style': 'dashed', opacity: 0.7, width: 'mapData(weight, 0.3, 1, 1, 4)', 'curve-style': 'bezier' },
          },
          { selector: 'edge.faded', style: { opacity: 0.06 } },
          { selector: '.hidden', style: { display: 'none' } },
        ],
        layout: layoutOpts,
      })

      cy.one('layoutstop', fit)
      applyThreshold()

      cy.on('mouseover', 'node', (e) => {
        if (!pinned) focus(e.target.id())
      })
      cy.on('mouseout', 'node', () => {
        if (!pinned) focus(null)
      })
      cy.on('tap', 'node', (e) => {
        const id = e.target.id()
        if (pinned && pinnedId === id) {
          pinned = false
          pinnedId = null
          focus(null)
        } else {
          pinned = true
          pinnedId = id
          focus(id)
        }
      })
      cy.on('tap', (e) => {
        if (e.target === cy) {
          pinned = false
          pinnedId = null
          focus(null)
        }
      })
    } catch (e) {
      error = e.message
    } finally {
      loading = false
    }
  })

  onDestroy(() => {
    if (cy) cy.destroy()
  })
</script>

<div class="min-h-screen flex flex-col">
  <header class="bg-slate-800 dark:bg-slate-950 text-white px-4 py-3 flex items-center gap-4 flex-wrap">
    <a href="/" onclick={(e) => { e.preventDefault(); window.__navigate('/') }} class="text-xl font-bold">📚 DimanDocs</a>
    <span class="text-slate-400 text-sm">Knowledge Graph · {nodeCount} nodes · {edgeCount} edges</span>
    {#if edgeCount > 0}
      <label class="text-slate-400 text-xs flex items-center gap-2">
        min similarity
        <input type="range" min="0" max="1" step="0.01" bind:value={simThreshold} oninput={applyThreshold} class="w-28" />
        <span class="tabular-nums w-8">{simThreshold.toFixed(2)}</span>
      </label>
    {/if}
    <span class="flex items-center gap-2">
      <input
        type="search"
        placeholder="Search graph…"
        bind:value={searchQuery}
        oninput={debouncedSearch}
        class="px-2 py-1 rounded bg-slate-700 text-slate-100 placeholder-slate-400 text-sm w-44"
      />
      {#if searchActive || noMatches}
        <button onclick={clearSearch} class="px-2 py-1 rounded bg-slate-700 hover:bg-slate-600 text-slate-200 text-xs">Clear</button>
      {/if}
      {#if noMatches}
        <span class="text-amber-400 text-xs">no matches</span>
      {/if}
    </span>
    <span class="text-slate-500 text-xs flex items-center gap-3 ml-auto">
      <span class="flex items-center gap-1"><span class="inline-block w-4 h-0.5 bg-slate-400"></span> link</span>
      <span class="flex items-center gap-1"><span class="inline-block w-4 border-t border-dashed border-slate-500"></span> similar</span>
      <button onclick={fit} class="px-2 py-1 rounded bg-slate-700 hover:bg-slate-600 text-slate-200" title="Fit graph to view">Fit</button>
    </span>
  </header>

  {#if loading}
    <div class="flex items-center justify-center flex-1 py-12">
      <div class="animate-spin rounded-full h-8 w-8 border-b-2 border-blue-500"></div>
    </div>
  {:else if error}
    <div class="m-4 bg-red-100 dark:bg-red-900/30 border border-red-400 text-red-700 dark:text-red-400 px-4 py-3 rounded-lg">{error}</div>
  {:else if nodeCount === 0}
    <div class="flex-1 flex items-center justify-center text-slate-500 dark:text-slate-400">No documents to graph.</div>
  {/if}

  <div bind:this={container} class="flex-1 bg-slate-50 dark:bg-slate-900" style="min-height: 70vh;"></div>

  {#if !loading && !error && nodeCount > 0 && !active}
    <div class="fixed top-16 left-3 z-20 text-xs text-slate-500 dark:text-slate-400 bg-white/80 dark:bg-slate-800/80 rounded px-2 py-1 pointer-events-none">
      Hover a node to inspect its connections · click to pin
    </div>
  {/if}

  {#if active}
    <aside class="fixed top-16 right-3 z-20 w-80 max-h-[80vh] overflow-auto rounded-lg shadow-xl bg-white/97 dark:bg-slate-800/97 border border-slate-200 dark:border-slate-700 text-sm">
        <div class="sticky top-0 bg-white dark:bg-slate-800 px-3 py-2 border-b border-slate-200 dark:border-slate-700">
          <div class="flex items-start justify-between gap-2">
            <h3 class="font-semibold text-slate-900 dark:text-white leading-tight">{active.title}</h3>
            {#if pinned}<span class="text-xs text-amber-600 dark:text-amber-400 shrink-0">📌 pinned</span>{/if}
          </div>
          <button onclick={() => openDoc(active.id)} class="mt-1 text-xs text-blue-600 dark:text-blue-400 hover:underline">Open document →</button>
          {#if resultByPath.has(active.id)}
            <button
              onclick={() => openSection(active.id, resultByPath.get(active.id).Anchor, resultByPath.get(active.id).ChunkText)}
              class="mt-1 ml-3 text-xs text-amber-600 dark:text-amber-400 hover:underline"
            >Jump to match →</button>
          {/if}
          <div class="text-xs text-slate-500 mt-0.5">{active.connections.length} connection{active.connections.length === 1 ? '' : 's'}</div>
        </div>
        <ul class="divide-y divide-slate-100 dark:divide-slate-700">
          {#each active.connections as c}
            <li class="px-3 py-2 hover:bg-slate-50 dark:hover:bg-slate-700/50">
              <button class="w-full text-left" onclick={() => openDoc(c.otherId)}>
                <div class="flex items-center justify-between gap-2">
                  <span class="font-medium text-slate-800 dark:text-slate-100 truncate">{c.otherTitle}</span>
                  <span class="shrink-0 text-[10px] uppercase tracking-wide px-1.5 py-0.5 rounded {c.type === 'link' ? 'bg-slate-200 dark:bg-slate-600 text-slate-700 dark:text-slate-200' : 'bg-indigo-100 dark:bg-indigo-900/50 text-indigo-700 dark:text-indigo-300'}">{c.type}{c.type === 'similar' ? ` ${c.weight.toFixed(2)}` : ''}</span>
                </div>
              </button>
              {#if c.matches && c.matches.length}
                <ul class="mt-1 space-y-0.5">
                  {#each c.matches as m}
                    <li class="text-xs text-slate-500 dark:text-slate-400">
                      <button
                        type="button"
                        class="w-full text-left hover:text-blue-600 dark:hover:text-blue-400"
                        title="Jump to “{m.other}” in {c.otherTitle}"
                        onclick={() => openSection(c.otherId, m.otherAnchor, m.otherSnippet)}
                      >
                        <span class="text-slate-700 dark:text-slate-300">{m.self}</span>
                        <span class="text-slate-400"> → </span>
                        <span class="text-slate-700 dark:text-slate-300">{m.other}</span>
                        <span class="text-slate-400 tabular-nums"> · {m.score.toFixed(2)}</span>
                      </button>
                    </li>
                  {/each}
                </ul>
              {/if}
            </li>
          {/each}
          {#if active.connections.length === 0}
            <li class="px-3 py-3 text-xs text-slate-500">No connections.</li>
          {/if}
        </ul>
      </aside>
    {/if}

  {#if !loading && meta && !meta.similarityEnabled}
    <div class="px-4 py-2 text-xs text-amber-700 dark:text-amber-400 bg-amber-50 dark:bg-amber-900/20">
      Similarity edges unavailable — embeddings are not indexed. Set <code>OPENAI_API_KEY</code> and run
      <code>./dimandocs index</code>, then restart. Showing explicit links only.
    </div>
  {/if}
</div>
