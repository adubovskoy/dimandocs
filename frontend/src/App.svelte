<script>
  import Index from './routes/Index.svelte'
  import Document from './routes/Document.svelte'
  import Graph from './routes/Graph.svelte'
  import { setNavTarget } from './lib/navTarget.js'

  let currentPath = $state(window.location.pathname)

  function handleNavigation() {
    currentPath = window.location.pathname
  }

  // Handle browser back/forward
  $effect(() => {
    window.addEventListener('popstate', handleNavigation)
    return () => window.removeEventListener('popstate', handleNavigation)
  })

  // Navigation function for links. Optional target = { anchor, snippet } is
  // stashed for the destination Document view to scroll to and highlight.
  function navigate(href, target = null) {
    if (target) setNavTarget(target)
    window.history.pushState({}, '', href)
    currentPath = href.split('#')[0]
  }

  // Make navigate available globally for child components
  if (typeof window !== 'undefined') {
    window.__navigate = navigate
  }

  // Parse route
  let route = $derived.by(() => {
    if (currentPath.startsWith('/doc/')) {
      return { type: 'document', path: currentPath.slice(5) }
    }
    if (currentPath === '/graph') {
      return { type: 'graph' }
    }
    return { type: 'index' }
  })
</script>

<div class="min-h-screen">
  {#if route.type === 'index'}
    <Index />
  {:else if route.type === 'document'}
    <Document path={route.path} />
  {:else if route.type === 'graph'}
    <Graph />
  {/if}
</div>
