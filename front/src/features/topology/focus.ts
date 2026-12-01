import type { TopologyData } from './types'

export interface TopologyRelation {
  nodeIds: Set<string>
  connectionIds: Set<string>
}

/** The node itself, the connections it takes part in, and the sources and destinations of those connections. */
export function relatedTo(data: TopologyData, nodeId: string): TopologyRelation {
  const connectionIds = new Set<string>()
  for (const edge of data.edges) {
    if (edge.connectionId === nodeId || edge.from === nodeId || edge.to === nodeId)
      connectionIds.add(edge.connectionId)
  }

  const nodeIds = new Set<string>([nodeId])
  for (const edge of data.edges) {
    if (connectionIds.has(edge.connectionId)) {
      nodeIds.add(edge.from)
      nodeIds.add(edge.to)
    }
  }

  return { nodeIds, connectionIds }
}

/** The part of the topology related to one node. */
export function focusOn(data: TopologyData, nodeId: string): TopologyData {
  const { nodeIds, connectionIds } = relatedTo(data, nodeId)

  return {
    sources: data.sources.filter(n => nodeIds.has(n.id)),
    connections: data.connections.filter(n => nodeIds.has(n.id)),
    destinations: data.destinations.filter(n => nodeIds.has(n.id)),
    edges: data.edges.filter(e => connectionIds.has(e.connectionId)),
  }
}
