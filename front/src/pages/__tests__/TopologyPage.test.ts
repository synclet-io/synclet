import type { TopologyData } from '@features/topology/types'
import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import TopologyPage from '../TopologyPage.vue'

const push = vi.fn()
vi.mock('vue-router', async importOriginal => ({
  ...await importOriginal<typeof import('vue-router')>(),
  useRouter: () => ({ push }),
}))

const data = ref<TopologyData>({
  sources: [{ id: 's1', kind: 'source', name: 'Postgres', health: 'healthy', enabled: true }],
  connections: [{ id: 'c1', kind: 'connection', name: 'PG to BQ', health: 'failing', enabled: true }],
  destinations: [{ id: 'd1', kind: 'destination', name: 'BigQuery', health: 'healthy', enabled: true }],
  edges: [],
})
vi.mock('@features/topology/useTopology', () => ({
  useTopology: () => ({ data, isLoading: ref(false) }),
}))

function mountPage() {
  return mount(TopologyPage, { global: { stubs: { RouterLink: true } } })
}

describe('topologyPage', () => {
  it('renders every node as a focusable button with an accessible name', () => {
    const nodes = mountPage().findAll('g[role="button"]')
    expect(nodes).toHaveLength(3)
    for (const node of nodes)
      expect(node.attributes('tabindex')).toBe('0')
    expect(nodes[1].attributes('aria-label')).toBe('connection PG to BQ, failing')
  })

  it('opens the node from its link', async () => {
    const links = mountPage().findAll('g[role="link"]')
    expect(links.map(l => l.attributes('aria-label'))).toEqual([
      'Open source Postgres',
      'Open connection PG to BQ',
      'Open destination BigQuery',
    ])
    await links[0].trigger('keydown', { key: 'Enter' })
    expect(push).toHaveBeenCalledWith('/sources/s1')
    await links[1].trigger('click')
    expect(push).toHaveBeenCalledWith('/connections/c1')
    await links[2].trigger('click')
    expect(push).toHaveBeenCalledWith('/destinations/d1')
  })

  it('shows the tooltip while a node has focus', async () => {
    const wrapper = mountPage()
    const node = wrapper.findAll('g[role="button"]')[1]
    await node.trigger('focus')
    expect(wrapper.text()).toContain('Health:')
    await node.trigger('blur')
    expect(wrapper.text()).not.toContain('Health:')
  })

  describe('with two flows', () => {
    beforeEach(() => {
      push.mockClear()
      data.value = {
        sources: [
          { id: 's1', kind: 'source', name: 'Postgres', health: 'healthy', enabled: true },
          { id: 's2', kind: 'source', name: 'Stripe', health: 'healthy', enabled: true },
        ],
        connections: [
          { id: 'c1', kind: 'connection', name: 'PG to BQ', health: 'healthy', enabled: true },
          { id: 'c2', kind: 'connection', name: 'Stripe to BQ', health: 'healthy', enabled: true },
        ],
        destinations: [{ id: 'd1', kind: 'destination', name: 'BigQuery', health: 'healthy', enabled: true }],
        edges: [
          { from: 's1', to: 'c1', connectionId: 'c1' },
          { from: 'c1', to: 'd1', connectionId: 'c1' },
          { from: 's2', to: 'c2', connectionId: 'c2' },
          { from: 'c2', to: 'd1', connectionId: 'c2' },
        ],
      }
    })

    function nodeNames(wrapper: ReturnType<typeof mountPage>) {
      return wrapper.findAll('g[role="button"]').map(n => n.attributes('aria-label'))
    }

    it('dims what the hovered node does not reach', async () => {
      const wrapper = mountPage()
      await wrapper.findAll('g[role="button"]')[0].element.parentElement!.dispatchEvent(new MouseEvent('mousemove'))
      await wrapper.vm.$nextTick()

      const dimmed = wrapper.findAll('g[role="button"]')
        .filter(n => n.element.parentElement!.classList.contains('opacity-30'))
        .map(n => n.attributes('aria-label'))
      expect(dimmed).toEqual(['source Stripe, healthy', 'connection Stripe to BQ, healthy'])

      const edges = wrapper.findAll('path[fill="none"]')
      expect(edges.filter(e => e.classes().includes('stroke-primary'))).toHaveLength(2)
      expect(edges.filter(e => e.classes().includes('opacity-20'))).toHaveLength(2)
    })

    it('keeps only the flows of a clicked node until it is clicked again', async () => {
      const wrapper = mountPage()
      await wrapper.findAll('g[role="button"]')[1].trigger('click')

      expect(nodeNames(wrapper)).toEqual([
        'source Stripe, healthy',
        'connection Stripe to BQ, healthy',
        'destination BigQuery, healthy',
      ])
      expect(wrapper.findAll('path[fill="none"]')).toHaveLength(2)
      expect(wrapper.find('g[aria-pressed="true"]').attributes('aria-label')).toBe('source Stripe, healthy')
      expect(push).not.toHaveBeenCalled()

      await wrapper.find('g[aria-pressed="true"]').trigger('click')
      expect(nodeNames(wrapper)).toHaveLength(5)
    })

    it('returns to the whole topology from Show all', async () => {
      const wrapper = mountPage()
      await wrapper.findAll('g[role="button"]')[0].trigger('keydown', { key: 'Enter' })
      expect(nodeNames(wrapper)).toHaveLength(3)

      const showAll = wrapper.findAll('button').find(b => b.text() === 'Show all')!
      await showAll.trigger('click')
      expect(nodeNames(wrapper)).toHaveLength(5)
    })
  })
})
