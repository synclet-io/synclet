import type { TopologyData, TopologyNode } from '../types'
import { describe, expect, it } from 'vitest'
import { focusOn, relatedTo } from '../focus'

function node(id: string, kind: TopologyNode['kind']): TopologyNode {
  return { id, kind, name: id, health: 'healthy', enabled: true }
}

function flow(connectionId: string, sourceId: string, destinationId: string) {
  return [
    { from: sourceId, to: connectionId, connectionId },
    { from: connectionId, to: destinationId, connectionId },
  ]
}

const data: TopologyData = {
  sources: [node('s1', 'source'), node('s2', 'source'), node('s3', 'source')],
  connections: [node('c1', 'connection'), node('c2', 'connection'), node('c3', 'connection')],
  destinations: [node('d1', 'destination'), node('d2', 'destination')],
  edges: [...flow('c1', 's1', 'd1'), ...flow('c2', 's1', 'd2'), ...flow('c3', 's2', 'd1')],
}

function ids(nodes: TopologyNode[]): string[] {
  return nodes.map(n => n.id)
}

describe('relatedTo', () => {
  it('follows a source through its connections to their destinations', () => {
    const related = relatedTo(data, 's1')
    expect([...related.connectionIds].sort()).toEqual(['c1', 'c2'])
    expect([...related.nodeIds].sort()).toEqual(['c1', 'c2', 'd1', 'd2', 's1'])
  })

  it('gives a connection its two ends', () => {
    const related = relatedTo(data, 'c3')
    expect([...related.connectionIds]).toEqual(['c3'])
    expect([...related.nodeIds].sort()).toEqual(['c3', 'd1', 's2'])
  })

  it('follows a destination back to the sources that feed it', () => {
    expect([...relatedTo(data, 'd1').nodeIds].sort()).toEqual(['c1', 'c3', 'd1', 's1', 's2'])
  })

  it('keeps a node without connections alone', () => {
    const related = relatedTo(data, 's3')
    expect([...related.nodeIds]).toEqual(['s3'])
    expect(related.connectionIds.size).toBe(0)
  })
})

describe('focusOn', () => {
  it('keeps only the flows of the node', () => {
    const focused = focusOn(data, 'd2')
    expect(ids(focused.sources)).toEqual(['s1'])
    expect(ids(focused.connections)).toEqual(['c2'])
    expect(ids(focused.destinations)).toEqual(['d2'])
    expect(focused.edges).toEqual(flow('c2', 's1', 'd2'))
  })
})
