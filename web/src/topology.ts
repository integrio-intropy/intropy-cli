import type { Topology, TopologyMessage } from './api'

// Lookups over a declared topology's messages, mirroring internal/topology:
// a topic carries messages, each with its own contract, and a record older
// than message wiring gives the topic one contract of its own instead.

/** Every message the topology's messagegroups section declares. */
export function messages(topology: Topology): TopologyMessage[] {
  return (topology.messagegroups ?? []).flatMap((g) => g.messages ?? [])
}

/** The messages travelling one topic, in section order. */
export function topicMessages(topology: Topology, pubsub: string, topic: string): TopologyMessage[] {
  return messages(topology).filter((m) => m.channel?.pubsub === pubsub && m.channel?.topic === topic)
}

/** The distinct contracts carried on a topic, sorted: its messages', or the
 *  topic's own on an older record. */
export function topicContracts(topology: Topology, pubsub: string, topic: string): string[] {
  const fromMessages = topicMessages(topology, pubsub, topic)
    .map((m) => m.contract)
    .filter((c): c is string => !!c)
  if (fromMessages.length > 0) return [...new Set(fromMessages)].sort()
  const own = topology.topics?.find((t) => t.pubsub === pubsub && t.topic === topic)?.contract
  return own ? [own] : []
}

/** Another system on the far end of a registry message: one that subscribes
 *  to what this system publishes, or publishes what it subscribes to. */
export interface PeerLink {
  /** The topic in this system the message travels. */
  pubsub: string
  topic: string
  /** The peer system's name and its directory (Topology.path). */
  system: string
  path: string
  /** 'subscribes' when the peer consumes this system's message; 'publishes'
   *  when it produces a message this system consumes. */
  role: 'publishes' | 'subscribes'
  message: string
  /** The version each side declares; they differ when one has fallen behind. */
  schema: string
  peerSchema?: string
}

// peerLinks joins one system's registry messages against the other systems'
// declared topologies. Only a message that carries a registry pin (schema)
// crosses systems: its name is the registry's, so the same name elsewhere is
// the same message. Unpinned messages are internal and never joined. A
// message published here links to every peer that subscribes to it; one only
// subscribed here links to every peer that publishes it.
export function peerLinks(topology: Topology, others: Topology[]): PeerLink[] {
  const links: PeerLink[] = []
  for (const m of messages(topology)) {
    if (!m.schema || !m.channel) continue
    const publishedHere = (m.publishers ?? []).length > 0
    const subscribedHere = (m.subscribers ?? []).length > 0
    for (const peer of others) {
      if (peer.path === topology.path) continue
      for (const pm of messages(peer)) {
        if (pm.name !== m.name) continue
        const role =
          publishedHere && (pm.subscribers ?? []).length > 0
            ? 'subscribes'
            : subscribedHere && !publishedHere && (pm.publishers ?? []).length > 0
              ? 'publishes'
              : undefined
        if (!role) continue
        links.push({
          pubsub: m.channel.pubsub,
          topic: m.channel.topic,
          system: peer.system,
          path: peer.path,
          role,
          message: m.name,
          schema: m.schema,
          peerSchema: pm.schema,
        })
      }
    }
  }
  return links
}
