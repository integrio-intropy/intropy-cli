import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import {
  Background,
  Controls,
  Handle,
  MarkerType,
  MiniMap,
  Position,
  ReactFlow,
  ReactFlowProvider,
  useNodesInitialized,
  useNodesState,
  useReactFlow,
  type Edge,
  type Node,
  type NodeProps,
} from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import {
  api,
  type DaprComponent,
  type IntegrationDetail,
  type RunState,
  type SystemInfo,
  type TemplateList,
  type TemplateSummary,
  type Topology,
  type TopologyReport,
} from '../api'
import {
  CreateDrawer,
  optionLabel,
  slotCandidates,
  slotDataFlows,
  templateEntries,
  type SlotKind,
} from './CreateDrawer'
import { SeedDrawer } from './SeedDrawer'
import { SubscriptionEdge, type SubscriptionEdgeData } from './SubscriptionEdge'
import { peerLinks, topicContracts, topicMessages, type PeerLink } from '../topology'
import {
  CloudIcon,
  CycleIcon,
  FileUploadIcon,
  HardDriveIcon,
  HubIcon,
  InputIcon,
  MemoryIcon,
  OutputIcon,
  SyncAltIcon,
} from '../icons'
import { Combobox, type ComboOption } from './Combobox'
import { FlowDetail, type FlowSelection } from './FlowDetail'

interface Props {
  selected: string | null
  onSelect: (path: string) => void
  /** Resolved app theme; drives React Flow's chrome (controls, minimap, edges). */
  theme: 'light' | 'dark'
}

// Layout geometry. The layout is deterministic: components and the topics
// they publish/subscribe flow left-to-right by declared depth inside the
// system boundary, and external systems (via ports) sit outside it.
const NODE_W = 300
const NODE_H = 84
const COL_GAP = 28
const ROW_GAP = 28
const GROUP_HEADER = 44
const GROUP_PAD = 20
const INFRA_W = 200
const INFRA_H = 76
const EXT_W = 184
const EXT_H = 72
const EXT_GAP = 96
const EXT_VGAP = 24

const WORKSPACE_KEY = '__workspace__'

/** Which way data crosses the system boundary for a component. */
type DataFlow = 'in' | 'out' | 'both' | 'internal'

// Boundary direction by declared component kind, used only to pick the card's
// directional glyph — never to invent wiring; every edge on the canvas comes
// from the declared topology.
const KIND_DATA_FLOW: Record<string, DataFlow> = {
  extractor: 'in',
  gateway: 'in',
  loader: 'out',
  transactional: 'both',
  transactionalintegration: 'both',
  aggregator: 'internal',
}

// dataFlowFor resolves a component kind to its boundary direction, ignoring
// case and hyphens (the topology library kebab-cases kinds, e.g.
// "transactional-integration").
function dataFlowFor(kind: string): DataFlow | undefined {
  return KIND_DATA_FLOW[kind.toLowerCase().replace(/-/g, '')]
}

// seedsFiles tells whether a component takes test files: an inbound block that
// sweeps a dev folder. A gateway is inbound too, but its items are pushed to
// it over HTTP — it has no folder to seed.
function seedsFiles(kind: string | undefined, flow: DataFlow | undefined): boolean {
  return flow === 'in' && kind?.toLowerCase() !== 'gateway'
}

// Directional glyph per data flow; integrations with no known flow keep the
// generic chip icon rather than guessing a direction.
const DATA_FLOW_ICONS: Record<DataFlow, typeof MemoryIcon> = {
  in: InputIcon,
  out: OutputIcon,
  both: SyncAltIcon,
  internal: CycleIcon,
}

interface IntNodeData extends Record<string, unknown> {
  name: string
  template: string
  dataFlow?: DataFlow
  selected: boolean
  /** Cron expression badge for schedule-triggered components (declared topology only). */
  trigger?: string
  /** Scaffolded but not in the declared topology yet — rendered muted/dashed
   *  until `sys create` re-assembles the host and the topology is refreshed. */
  ghost?: boolean
  /** The node offers test-file seeding. Set at graph build: 'ready' for a
   *  declared extractor (the seed drawer resolves ports and dev folders),
   *  'ghost' for a scaffolded one (identified as an extractor but without
   *  declared wiring to seed against — a disabled, explained button). */
  seed?: 'ready' | 'ghost'
}

interface SlotNodeData extends Record<string, unknown> {
  kind: SlotKind
}

interface GroupNodeData extends Record<string, unknown> {
  title: string
  count: number
}

interface ExtNodeData extends Record<string, unknown> {
  name: string
  type: string
  direction?: DaprComponent['direction']
  /** Declared port name — the inspector's join key to the topology's
   *  ports[] and messageDocs. */
  port?: string
  /** Another system on the far end of a registry message: its directory, the
   *  key a click opens it by, and which end it is. */
  system?: string
  role?: PeerLink['role']
  /** Some message to or from the peer is declared at a different schema
   *  version on each side. */
  drift?: boolean
  /** Tooltip: each message the node stands for, with its version. */
  detail?: string
}

interface TopicNodeData extends Record<string, unknown> {
  name: string
  /** Pub/sub component the topic lives on — with name, the inspector's join
   *  key into the topology's topics[]. */
  pubsub?: string
  /** Data entity carried on the topic, e.g. "RawProduct". */
  entity?: string
  /** The topic's contract, or a count when its messages carry several. */
  contract?: string
  /** Tooltip lines past the name: each message with its contract. */
  detail?: string
}

// systemKey identifies a system by its root directory, the one grouping key
// that stays unique when two directories declare the same system name (e.g. a
// copied system). Integrations scaffolded at the workspace root fall under a
// "Workspace" pseudo-system.
function systemKey(it: IntegrationDetail): string {
  return it.systemPath || WORKSPACE_KEY
}

function systemLabel(it: IntegrationDetail): string {
  return [it.domain, it.system].filter(Boolean).join(' / ') || 'Workspace'
}

// topologyFor picks the declared topology for a system: the record its host
// produced, which carries the system directory as its path. The Workspace
// pseudo-system maps to a record at the root ('.').
function topologyFor(key: string, topologies: Topology[]): Topology | undefined {
  const path = key === WORKSPACE_KEY ? '.' : key
  return topologies.find((t) => t.path === path)
}

export function FlowView({ selected, onSelect, theme }: Props) {
  const [graph, setGraph] = useState<IntegrationDetail[] | null>(null)
  const [systemList, setSystemList] = useState<SystemInfo[] | null>(null)
  const [report, setReport] = useState<TopologyReport | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [system, setSystem] = useState<string | null>(null)
  const [workspaceName, setWorkspaceName] = useState<string | null>(null)
  const [nodes, setNodes, onNodesChange] = useNodesState<Node>([])
  // What the inspector panel shows: a clicked topic or port node.
  const [inspect, setInspect] = useState<FlowSelection | null>(null)
  // The template picked from a placeholder slot's menu: the create drawer's form.
  const [draft, setDraft] = useState<TemplateSummary | null>(null)
  // The library listing the slot menus offer, fetched when a menu first opens
  // rather than with the view: a cold library cache means a clone.
  const [templates, setTemplates] = useState<TemplateList | null>(null)
  const [templatesError, setTemplatesError] = useState<string | null>(null)
  const templatesRequested = useRef(false)
  const loadTemplates = useCallback(() => {
    if (templatesRequested.current) return
    templatesRequested.current = true
    api
      .listTemplates()
      .then(setTemplates)
      .catch((e: unknown) => {
        templatesRequested.current = false
        setTemplatesError(e instanceof Error ? e.message : String(e))
      })
  }, [])
  // A clicked seed action: which component the seed drawer targets.
  const [seeding, setSeeding] = useState<string | null>(null)
  // The banner's host re-assembly (sys update / sys create) in flight, and
  // the force checkbox a 409 offers, as the create and seed drawers do.
  const [syncing, setSyncing] = useState(false)
  const [syncError, setSyncError] = useState<string | null>(null)
  const [syncErrorStatus, setSyncErrorStatus] = useState<number | null>(null)
  const [syncForce, setSyncForce] = useState(false)
  // The selected system's host process, as the dashboard last knew it, plus
  // the start/stop click in flight and the run log panel's visibility.
  const [run, setRun] = useState<RunState | null>(null)
  const [runBusy, setRunBusy] = useState(false)
  const [runError, setRunError] = useState<string | null>(null)
  const [logsOpen, setLogsOpen] = useState(false)

  // A different system means different topics/ports — drop the inspector,
  // any half-open create drawer, and stale sync/run errors.
  useEffect(() => {
    setInspect(null)
    setDraft(null)
    setSeeding(null)
    setSyncError(null)
    setSyncErrorStatus(null)
    setSyncForce(false)
    setRunError(null)
  }, [system])

  useEffect(() => {
    const fail = (e: unknown) => setError(e instanceof Error ? e.message : String(e))
    api.flow().then(setGraph).catch(fail)
    api.systems().then(setSystemList).catch(fail)
    // The workspace pseudo-system labels itself after the served folder;
    // a miss keeps the generic fallback rather than failing the view.
    api
      .health()
      .then((h) => setWorkspaceName(h.workspace || null))
      .catch(() => {})
    // The first topology fetch runs each host's graph verb (a dotnet build),
    // so this request can take a while — the loading state covers it.
    api.topologies().then(setReport).catch(fail)
  }, [])

  const refresh = () => {
    setRefreshing(true)
    api
      .refreshTopologies()
      .then(setReport)
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setRefreshing(false))
  }

  const topologies = useMemo(() => report?.topologies ?? [], [report])

  // The dropdown lists every system present, with an integration count. When
  // a declared topology covers a group its system name is the authoritative
  // label, overriding the folder-derived one. Systems that end up sharing a
  // label are qualified with their directory so the options stay tellable
  // apart — the underlying keys are always distinct.
  const systems = useMemo<ComboOption[]>(() => {
    if (!graph) return []
    const opts = new Map<string, ComboOption>()
    for (const it of graph) {
      const key = systemKey(it)
      const opt = opts.get(key) ?? { value: key, label: systemLabel(it), count: 0 }
      opt.count = (opt.count ?? 0) + 1
      opts.set(key, opt)
    }
    // Declared systems with no blocks yet (a host-only scaffold) still get an
    // option — they render as the empty slot skeleton, the create surface's
    // best onboarding moment.
    for (const s of systemList ?? []) {
      if (!opts.has(s.path)) opts.set(s.path, { value: s.path, label: s.name, count: 0 })
    }
    // A workspace with nothing in it at all still offers the workspace
    // pseudo-system, so the canvas opens as the fillable slot skeleton
    // instead of a dead end — the first block scaffolds at the root.
    if (opts.size === 0) {
      opts.set(WORKSPACE_KEY, { value: WORKSPACE_KEY, label: 'Workspace', count: 0 })
    }
    // The pseudo-system labels itself after the served folder; a topology
    // declared at the root (below) still overrides with its system name.
    const ws = opts.get(WORKSPACE_KEY)
    if (ws && workspaceName) ws.label = workspaceName
    for (const opt of opts.values()) {
      const t = topologyFor(opt.value, topologies)
      if (t) opt.label = t.system
    }
    const byLabel = new Map<string, ComboOption[]>()
    for (const opt of opts.values()) {
      byLabel.set(opt.label, [...(byLabel.get(opt.label) ?? []), opt])
    }
    for (const dup of byLabel.values()) {
      if (dup.length > 1) for (const opt of dup) opt.label = `${opt.label} (${opt.value})`
    }
    return [...opts.values()].sort((a, b) => a.label.localeCompare(b.label))
  }, [graph, systemList, topologies, workspaceName])

  // Default to the first system once data lands.
  useEffect(() => {
    if (system === null && systems.length > 0) setSystem(systems[0].value)
  }, [systems, system])

  const items = useMemo(
    () => (graph && system ? graph.filter((it) => systemKey(it) === system) : []),
    [graph, system],
  )

  // Only a declared topology contributes wiring — there is no inferred
  // fallback. A system without one still renders: a synthetic empty record
  // makes every scaffolded block a ghost and shows the slot skeleton, so a
  // brand-new system is a fillable shape instead of a dead end.
  const declared = useMemo(
    () => (system ? topologyFor(system, topologies) : undefined),
    [system, topologies],
  )
  const effective = useMemo<Topology | undefined>(() => {
    if (declared) return declared
    if (!system) return undefined
    const label = systems.find((o) => o.value === system)?.label ?? system
    return {
      path: system === WORKSPACE_KEY ? '.' : system,
      apiVersion: 'topology.intropy.io/v1',
      system: label,
    }
  }, [declared, system, systems])
  const built = useMemo(
    () =>
      effective
        ? buildDeclaredGraph(effective, items, topologies)
        : { nodes: [] as Node[], edges: [] as Edge[], ghosts: [] as IntegrationDetail[] },
    [effective, items, topologies],
  )

  // Mark the nodes that offer seeding. A declared extractor (an inbound kind
  // other than a gateway, see seedsFiles) is 'ready' — the drawer resolves its
  // in-ports and dev folders. A ghost identified as one is 'ghost' — a disabled,
  // explained button: without declared wiring there is no port to seed.
  // Ghosts of unknown kind get nothing: the data model cannot always tell
  // "known extractor, undeclared" from "unknown kind", so it errs on
  // absence rather than a misleading disabled button.
  const seededNodes = useMemo(() => {
    const ready = new Set(
      (effective?.components ?? [])
        .filter((c) => seedsFiles(c.kind, dataFlowFor(c.kind)))
        .map((c) => c.name),
    )
    const ghostPaths = new Set(
      built.ghosts
        .filter((g) =>
          seedsFiles(g.blockKind, g.dataFlow ?? (g.blockKind ? dataFlowFor(g.blockKind) : undefined)),
        )
        .map((g) => g.path),
    )
    return built.nodes.map((n) => {
      if (n.type !== 'integration') return n
      const d = n.data as IntNodeData
      const seed = d.ghost
        ? ghostPaths.has(n.id)
          ? ('ghost' as const)
          : undefined
        : ready.has(d.name)
          ? ('ready' as const)
          : undefined
      return seed === d.seed ? n : { ...n, data: { ...d, seed } }
    })
  }, [built, effective])
  useEffect(() => setNodes(seededNodes), [seededNodes, setNodes])

  // After a create, the new scaffold shows up as a ghost through the normal
  // join — the placeholder→ghost transition is a data refresh, not UI state.
  const handleCreated = () => {
    setDraft(null)
    api.flow().then(setGraph).catch((e: unknown) =>
      setError(e instanceof Error ? e.message : String(e)),
    )
  }

  const sysDir = system === WORKSPACE_KEY ? '.' : system
  const hasHost = (systemList ?? []).some((s) => s.path === sysDir)

  // Track the selected system's host process. Poll on a steady interval
  // while a host is selected so a start, stop, or crash surfaces without the
  // user clicking anything; start/stop clicks also set the state directly
  // from their response, so the interval only ever reconciles.
  useEffect(() => {
    if (!sysDir || !hasHost) {
      setRun(null)
      return
    }
    let alive = true
    const pull = () =>
      api
        .runState(sysDir)
        .then((st) => {
          if (alive) setRun(st)
        })
        .catch(() => {})
    pull()
    const tick = setInterval(pull, 2000)
    return () => {
      alive = false
      clearInterval(tick)
    }
  }, [sysDir, hasHost])

  const runClick = () => {
    if (!sysDir || runBusy) return
    setRunBusy(true)
    setRunError(null)
    const call = run?.running ? api.stopSystem(sysDir) : api.startSystem(sysDir)
    call
      .then(setRun)
      .catch((e: unknown) => setRunError(e instanceof Error ? e.message : String(e)))
      .finally(() => setRunBusy(false))
  }

  // Re-assemble the host (sys update, or sys create when the system has no
  // host yet), then refresh the topology so the ghosts turn into declared
  // nodes — the banner's one click that closes the create loop.
  const syncHost = (force = false) => {
    if (!sysDir) return
    setSyncing(true)
    setSyncError(null)
    setSyncErrorStatus(null)
    api
      .syncSystem(sysDir, force)
      .then((resp) => {
        setSyncing(false)
        setSyncForce(false)
        refresh()
        // The create branch writes a new host scaffold: pick it up so the
        // picker and the button label agree with the workspace again.
        api.systems().then(setSystemList).catch(() => {})
        if (resp.action === 'create' && resp.hostDir) {
          // A new host changes every sibling's systemPath (the group key),
          // so the stale flow data would leave a duplicate picker entry.
          // Re-fetch and follow the selection onto the host's system dir.
          api.flow().then(setGraph).catch(() => {})
          const slash = resp.hostDir.lastIndexOf('/')
          setSystem(slash >= 0 ? resp.hostDir.slice(0, slash) : '.')
        }
      })
      .catch((e: unknown) => {
        setSyncing(false)
        setSyncError(e instanceof Error ? e.message : String(e))
        setSyncErrorStatus(
          e instanceof Error && 'status' in e && typeof e.status === 'number'
            ? e.status
            : null,
        )
      })
  }

  // Reflect the shared selection without disturbing dragged positions.
  useEffect(() => {
    setNodes((ns) =>
      ns.map((n) =>
        n.type === 'integration'
          ? { ...n, data: { ...n.data, selected: n.id === selected } }
          : n,
      ),
    )
  }, [selected, setNodes])

  if (error) {
    return <div className="banner error">{error}</div>
  }
  if (!graph || report === null) {
    return <p className="empty">Loading… (building system hosts on first run)</p>
  }

  return (
    <div className="flow-view">
      <div className="flow-toolbar">
        <span className="flow-toolbar-label">System</span>
        <Combobox
          value={system}
          options={systems}
          onChange={setSystem}
          placeholder="Select a system…"
        />
        {hasHost && (
          <button
            type="button"
            className={`flow-run${run?.running ? ' running' : ''}`}
            onClick={runClick}
            disabled={runBusy}
            title={
              run?.running
                ? 'Stop the system host (SIGTERM the dotnet run process group)'
                : 'Start the system host locally (dotnet run --project <host>)'
            }
          >
            {runBusy
              ? run?.running
                ? 'Stopping…'
                : 'Starting…'
              : run?.running
                ? 'Stop'
                : 'Start'}
          </button>
        )}
        {hasHost && run?.running && (
          <span
            className={`flow-run-status${run.ready ? '' : ' starting'}`}
            title={`pid ${run.pid} · started ${run.startedAt}`}
          >
            <span className="flow-run-dot" />
            {run.ready ? 'running' : 'starting'}
          </span>
        )}
        {hasHost && run && !run.running && run.exitError && (
          <span className="flow-run-status crashed" title={run.exitError}>
            <span className="flow-run-dot" />
            exited
          </span>
        )}
        {hasHost && run && run.logs.length > 0 && (
          <button
            type="button"
            className="flow-logs-toggle"
            onClick={() => setLogsOpen((o) => !o)}
            title="Show the host's stdout/stderr tail"
          >
            {logsOpen ? 'Hide logs' : 'Logs'}
          </button>
        )}
        <button
          type="button"
          className="flow-refresh"
          onClick={refresh}
          disabled={refreshing}
          title="Re-run each system host's graph verb"
        >
          {refreshing ? 'Refreshing…' : 'Refresh topology'}
        </button>
      </div>
      {runError && <div className="banner error">{runError}</div>}
      {logsOpen && run && (
        <pre className="flow-run-logs">
          {run.logs.join('\n') || 'no output yet'}
        </pre>
      )}
      {report.errors?.length ? (
        <div className="banner error">
          {report.errors.map((e) => (
            <div key={e}>{e}</div>
          ))}
        </div>
      ) : null}
      {effective && !declared && (
        <div className="banner hint">
          No declared topology for this system yet — its components render
          from their scaffold records until the host's graph verb declares
          them.
        </div>
      )}
      {built.ghosts.length > 0 && (
        <div className="banner hint">
          {built.ghosts.length === 1
            ? '1 scaffolded component is'
            : `${built.ghosts.length} scaffolded components are`}{' '}
          not in the declared topology yet.
          <button
            type="button"
            className="flow-refresh"
            onClick={() => syncHost()}
            disabled={syncing || refreshing}
            title={
              hasHost
                ? 'Fold the new components into the system host (sys update), then refresh the topology'
                : 'Assemble a system host from the scaffolds (sys create), then refresh the topology'
            }
          >
            {syncing
              ? hasHost
                ? 'Updating host…'
                : 'Creating host…'
              : hasHost
                ? 'Update host & refresh'
                : 'Create host & refresh'}
          </button>
        </div>
      )}
      {syncError && (
        <div className="banner error">
          {syncError}
          {syncErrorStatus === 409 && (
            <div className="banner-actions">
              <label className="force-row">
                <input
                  type="checkbox"
                  checked={syncForce}
                  onChange={(e) => setSyncForce(e.target.checked)}
                />
                overwrite the files listed above
              </label>
              <button
                type="button"
                className="flow-refresh"
                onClick={() => syncHost(true)}
                disabled={syncing || !syncForce}
              >
                {syncing ? 'Retrying…' : 'Retry with overwrite'}
              </button>
            </div>
          )}
        </div>
      )}
      {effective ? (
        <div className="flow-canvas">
          <ReactFlowProvider>
            <FlowCanvas
              nodes={nodes}
              edges={built.edges}
              onNodesChange={onNodesChange}
              onSelect={onSelect}
              onInspect={(sel) => {
                setInspect(sel)
                if (sel) setDraft(null)
              }}
              slotMenu={{
                list: templates,
                error: templatesError,
                load: loadTemplates,
                onPick: (template) => {
                  setDraft(template)
                  setInspect(null)
                  setSeeding(null)
                },
              }}
              onSeed={(component) => {
                setSeeding(component)
                setDraft(null)
                setInspect(null)
              }}
              onOpenSystem={(path) => setSystem(path === '.' ? WORKSPACE_KEY : path)}
              fitSignal={system ?? ''}
              theme={theme}
            />
          </ReactFlowProvider>
          {inspect && declared && (
            <FlowDetail
              selection={inspect}
              topology={declared}
              onClose={() => setInspect(null)}
            />
          )}
          {seeding && declared && (
            <SeedDrawer
              target={{ component: seeding }}
              topology={declared}
              onClose={() => setSeeding(null)}
              onRefreshTopology={refresh}
            />
          )}
          {draft && system && (
            <CreateDrawer
              template={draft}
              systemPath={system === WORKSPACE_KEY ? '.' : system}
              systemLabel={systems.find((o) => o.value === system)?.label ?? system}
              onClose={() => setDraft(null)}
              onCreated={handleCreated}
            />
          )}
        </div>
      ) : (
        <p className="empty">Select a system.</p>
      )}
    </div>
  )
}

// FlowCanvas hosts the React Flow instance so it can refit the viewport once
// nodes are measured, and again whenever the selected system changes — the
// `fitView` prop alone fits at init while the async node list is still empty.
function FlowCanvas({
  nodes,
  edges,
  onNodesChange,
  onSelect,
  onInspect,
  slotMenu,
  onSeed,
  onOpenSystem,
  fitSignal,
  theme,
}: {
  nodes: Node[]
  edges: Edge[]
  onNodesChange: Parameters<typeof ReactFlow>[0]['onNodesChange']
  onSelect: (path: string) => void
  onInspect: (selection: FlowSelection | null) => void
  slotMenu: SlotMenu
  onSeed: (component: string) => void
  onOpenSystem: (path: string) => void
  fitSignal: string
  theme: 'light' | 'dark'
}) {
  const rf = useReactFlow()
  const initialized = useNodesInitialized()

  useEffect(() => {
    if (initialized) rf.fitView({ padding: 0.2 })
  }, [initialized, fitSignal, rf])

  // The seed action and the slot menus are callbacks for many nodes, handed
  // down through React context: node data is serialized state, so the
  // callbacks travel the providers the NODE_TYPES renderers read.
  return (
    <SeedContext.Provider value={onSeed}>
      <SlotMenuContext.Provider value={slotMenu}>
        <ReactFlow
          nodes={nodes}
          edges={edges}
          onNodesChange={onNodesChange}
          nodeTypes={NODE_TYPES}
          edgeTypes={EDGE_TYPES}
          colorMode={theme}
          // The canvas shows the declared topology and never edits it: a
          // handle is an anchor, not something to drag a new edge out of.
          nodesConnectable={false}
          minZoom={0.3}
          proOptions={{ hideAttribution: true }}
          onNodeClick={(_, node) => {
            if (node.type === 'integration') onSelect(node.id)
            if (node.type === 'topic') {
              const d = node.data as TopicNodeData
              if (d.pubsub) onInspect({ kind: 'topic', pubsub: d.pubsub, topic: d.name })
            }
            if (node.type === 'external') {
              const d = node.data as ExtNodeData
              if (d.port) onInspect({ kind: 'port', name: d.port })
              if (d.system) onOpenSystem(d.system)
            }
          }}
          onPaneClick={() => onInspect(null)}
        >
          <Background gap={20} />
          <Controls showInteractive={false} />
          <MiniMap pannable zoomable />
        </ReactFlow>
      </SlotMenuContext.Provider>
    </SeedContext.Provider>
  )
}

// SeedContext carries the canvas's seed callback to the node renderers —
// the one channel node data (serialized state) cannot provide.
const SeedContext = createContext<(component: string) => void>(() => {})

/** What a slot's template menu reads: the library listing (fetched on first
 *  open) and the callback a picked template goes to. */
interface SlotMenu {
  list: TemplateList | null
  error: string | null
  load: () => void
  onPick: (template: TemplateSummary) => void
}

const SlotMenuContext = createContext<SlotMenu>({
  list: null,
  error: null,
  load: () => {},
  onPick: () => {},
})


// refName extracts the display name from an entity ref: "component:pim-extractor"
// → "pim-extractor", "system:default/pim" → "pim".
function refName(ref: string): string {
  const rest = ref.slice(ref.indexOf(':') + 1)
  const slash = rest.lastIndexOf('/')
  return slash >= 0 ? rest.slice(slash + 1) : rest
}

// buildDeclaredGraph renders a system's declared topology (v1): components and
// the topics they publish/subscribe laid out left-to-right by flow depth
// inside the boundary, external systems (via ports) outside it. Nothing
// here is inferred — every node and edge comes straight from the record's
// inline wiring, or, for the systems on the far end of a registry message,
// from those systems' own declared topologies (others).
function buildDeclaredGraph(
  topo: Topology,
  items: IntegrationDetail[],
  others: Topology[],
): { nodes: Node[]; edges: Edge[]; ghosts: IntegrationDetail[] } {
  const comps = topo.components ?? []

  // Metadata lookup: ports carry the external system a component's inline
  // reference resolves against. A topic's contracts come from its messages.
  const portMeta = new Map((topo.ports ?? []).map((c) => [c.name, c]))

  // A topic node is identified by its (pubsub, topic) pair; a component by ref.
  const topicId = (pubsub: string, topic: string): string => `topic:${pubsub}/${topic}`

  // Map component refs to integration paths so clicking a declared node
  // selects the scaffolded integration when one exists. The declared name is
  // the component's appId, and the scaffold record's appId is the same value
  // — the directory name is not, since a scaffold can be rendered under a
  // folder that differs from its --name. The path-shaped fallback keeps
  // matching scaffolds whose record predates the appId value.
  const joinProject = (base: string, project: string): string => {
    if (project === '.' || project === '') return base
    return base === '.' ? project : `${base}/${project}`
  }
  const byAppId = new Map<string, string>()
  for (const it of items) {
    const appId = it.values?.appId
    if (typeof appId === 'string' && appId !== '') byAppId.set(appId, it.path)
  }
  const scaffoldPath = (name: string): string | undefined =>
    byAppId.get(name) ??
    (items.some((it) => it.path === joinProject(topo.path, name))
      ? joinProject(topo.path, name)
      : undefined)
  const nodeId = new Map<string, string>()
  for (const c of comps) {
    nodeId.set(`component:${c.name}`, scaffoldPath(c.name) ?? `component:${c.name}`)
  }

  // Collect the unique topics the components reference, and the internal flow
  // edges (component ⇄ topic) that decide layout depth.
  const topicRefs = new Map<string, { pubsub: string; topic: string }>()
  const flowEdges: Array<{ from: string; to: string }> = []
  for (const c of comps) {
    const cref = `component:${c.name}`
    for (const p of c.publishes ?? []) {
      const tid = topicId(p.pubsub, p.topic)
      topicRefs.set(tid, { pubsub: p.pubsub, topic: p.topic })
      flowEdges.push({ from: cref, to: tid })
    }
    for (const s of c.subscribes ?? []) {
      const tid = topicId(s.pubsub, s.topic)
      topicRefs.set(tid, { pubsub: s.pubsub, topic: s.topic })
      flowEdges.push({ from: tid, to: cref })
    }
  }
  for (const tid of topicRefs.keys()) nodeId.set(tid, tid)

  // Longest-path layering over the internal flow edges decides each node's
  // column. Kahn-style relaxation; anything left by a cycle lands in column 0
  // rather than failing the render.
  const internal = new Set<string>([
    ...comps.map((c) => `component:${c.name}`),
    ...topicRefs.keys(),
  ])
  const succ = new Map<string, string[]>()
  const indeg = new Map<string, number>()
  for (const r of internal) {
    succ.set(r, [])
    indeg.set(r, 0)
  }
  for (const e of flowEdges) {
    if (!internal.has(e.from) || !internal.has(e.to)) continue
    succ.get(e.from)?.push(e.to)
    indeg.set(e.to, (indeg.get(e.to) ?? 0) + 1)
  }
  const depth = new Map<string, number>()
  const queue = [...internal].filter((r) => indeg.get(r) === 0)
  for (const r of queue) depth.set(r, 0)
  while (queue.length > 0) {
    const r = queue.shift()!
    for (const n of succ.get(r) ?? []) {
      depth.set(n, Math.max(depth.get(n) ?? 0, (depth.get(r) ?? 0) + 1))
      indeg.set(n, indeg.get(n)! - 1)
      if (indeg.get(n) === 0) queue.push(n)
    }
  }
  for (const r of internal) if (!depth.has(r)) depth.set(r, 0)

  const cols = Math.max(1, Math.max(...[...depth.values()], 0) + 1)
  // At least three columns, so the create slots always sit in their archetype
  // positions (in → process → out) even when the declared graph is narrower —
  // an empty system renders as the fillable slot skeleton.
  const effCols = Math.max(cols, 3)
  const extractorCol = 0
  const loaderCol = Math.max(2, cols - 1)
  const transactionalCol = Math.min(loaderCol - 1, Math.max(1, Math.round(loaderCol / 2)))
  const contentTop = GROUP_HEADER
  const groupWidth = GROUP_PAD * 2 + effCols * NODE_W + (effCols - 1) * COL_GAP
  const colX = (d: number) => GROUP_PAD + d * (NODE_W + COL_GAP)

  const nodes: Node[] = []
  const edges: Edge[] = []
  const groupId = 'system'

  // Scaffolded-but-undeclared components: blocks whose scaffold record lives
  // in this system but whose name the declared topology does not carry —
  // brand new (pre `sys create`) or renamed. They render as ghosts in their
  // block kind's column, wireless, until the host declares them.
  const declaredPaths = new Set(
    comps.map((c) => scaffoldPath(c.name) ?? joinProject(topo.path, c.name)),
  )
  const ghosts = items.filter((it) => !declaredPaths.has(it.path))
  const ghostCol = (g: IntegrationDetail): number => {
    const flow = g.dataFlow ?? (g.blockKind ? dataFlowFor(g.blockKind) : undefined)
    return flow === 'in' ? extractorCol : flow === 'out' ? loaderCol : transactionalCol
  }

  // Placeholder slots, pinned to a shared bottom rail below the flow: one per
  // archetype column. Clicking one opens the create drawer offering every
  // block template on that side of the boundary (an inbound edge offers
  // extractor and gateway alike); the slots are affordances, never part of
  // the graph.
  const slotDefs: Array<{ kind: SlotKind; col: number }> = [
    { kind: 'edge-in', col: extractorCol },
    { kind: 'core', col: transactionalCol },
    { kind: 'edge-out', col: loaderCol },
  ]

  // Column stacks center vertically against the tallest column: a lone
  // extractor sits level with the middle of the loader stack (and the topic
  // centered between them) instead of hugging the top, and the stack grows
  // out from the middle as blocks are added. Centering needs each column's
  // row count up front — the stack's height decides its starting offset.
  // Slots never count: they pin to the bottom rail (below), so they must not
  // push their column's stack off centre.
  const colRows: number[] = new Array<number>(effCols).fill(0)
  for (const c of comps) colRows[depth.get(`component:${c.name}`) ?? 0]++
  for (const [tid] of topicRefs) colRows[depth.get(tid) ?? 0]++
  for (const g of ghosts) colRows[ghostCol(g)]++
  const maxRows = Math.max(1, ...colRows)

  const rowsInCol: number[] = new Array<number>(effCols).fill(0)
  const place = (d: number): { x: number; y: number; row: number } => {
    const row = rowsInCol[d]++
    const offset = ((maxRows - colRows[d]) * (NODE_H + ROW_GAP)) / 2
    return { x: colX(d), y: contentTop + offset + row * (NODE_H + ROW_GAP), row }
  }

  // Component positions, keyed by ref, so externals can anchor to the
  // component they touch instead of the far edge of the canvas.
  const compPos = new Map<string, { x: number; y: number; col: number }>()
  for (const c of comps) {
    const ref = `component:${c.name}`
    const col = depth.get(ref) ?? 0
    const pos = place(col)
    compPos.set(ref, { x: pos.x, y: pos.y, col })
    nodes.push({
      id: nodeId.get(ref)!,
      type: 'integration',
      parentId: groupId,
      extent: 'parent',
      position: { x: pos.x, y: pos.y },
      data: {
        name: c.name,
        template: c.kind,
        dataFlow: dataFlowFor(c.kind),
        selected: false,
      } satisfies IntNodeData,
    })
  }

  // Vertical centering per topic: the average card-centre y of the
  // components wired to it, minus the topic's own half height. A topic's
  // place is between its publisher and subscribers, not on a row of its own.
  const topicY = new Map<string, number>()
  for (const [tid] of topicRefs) {
    const neighbours = comps
      .filter(
        (c) =>
          (c.publishes ?? []).some((p) => topicId(p.pubsub, p.topic) === tid) ||
          (c.subscribes ?? []).some((s) => topicId(s.pubsub, s.topic) === tid),
      )
      .map((c) => compPos.get(`component:${c.name}`))
      .filter((p): p is { x: number; y: number; col: number } => p !== undefined)
    if (neighbours.length === 0) continue
    const centre =
      neighbours.reduce((sum, p) => sum + p.y + NODE_H / 2, 0) / neighbours.length
    topicY.set(tid, centre - INFRA_H / 2)
  }

  for (const [tid, ref] of topicRefs) {
    const pos = place(depth.get(tid) ?? 0)
    const contracts = topicContracts(topo, ref.pubsub, ref.topic)
    const carried = topicMessages(topo, ref.pubsub, ref.topic)
    nodes.push({
      id: nodeId.get(tid)!,
      type: 'topic',
      parentId: groupId,
      extent: 'parent',
      // Topics are narrower than component cards; center them in the column.
      // Rows share them across the topic's neighbours, so centre vertically
      // on the average of the wired components rather than taking the row.
      position: { x: pos.x + (NODE_W - INFRA_W) / 2, y: topicY.get(tid) ?? pos.y },
      style: { width: INFRA_W, height: INFRA_H },
      data: {
        name: ref.topic,
        pubsub: ref.pubsub,
        contract: contracts.length > 1 ? `${carried.length} messages` : contracts[0],
        detail: carried.length > 0 ? carried.map((m) => `${m.name} · ${m.contract ?? '—'}`).join('\n') : undefined,
      } satisfies TopicNodeData,
    })
  }

  for (const g of ghosts) {
    const flow = g.dataFlow ?? (g.blockKind ? dataFlowFor(g.blockKind) : undefined)
    const pos = place(ghostCol(g))
    nodes.push({
      id: g.path,
      type: 'integration',
      parentId: groupId,
      extent: 'parent',
      position: { x: pos.x, y: pos.y },
      data: {
        name: g.name,
        template: g.blockKind || g.template,
        dataFlow: flow,
        selected: false,
        ghost: true,
      } satisfies IntNodeData,
    })
  }

  // The slot rail: one shared baseline below the deepest node, so the slots
  // align across columns instead of drifting with each column's stack. An
  // empty system has no node bottom — the rail is the content top.
  const nodeBottom = Math.max(
    0,
    ...colRows.map((rows) =>
      rows === 0
        ? 0
        : contentTop +
          ((maxRows - rows) * (NODE_H + ROW_GAP)) / 2 +
          (rows - 1) * (NODE_H + ROW_GAP) +
          NODE_H,
    ),
  )
  const slotY = nodeBottom === 0 ? contentTop : nodeBottom + ROW_GAP
  for (const s of slotDefs) {
    nodes.push({
      id: `slot:${s.kind}`,
      type: 'slot',
      parentId: groupId,
      extent: 'parent',
      position: { x: colX(s.col), y: slotY },
      style: { width: NODE_W, height: NODE_H },
      draggable: false,
      selectable: false,
      data: { kind: s.kind } satisfies SlotNodeData,
    })
  }

  const groupHeight = slotY + NODE_H + GROUP_PAD
  nodes.unshift({
    id: groupId,
    type: 'group',
    position: { x: 0, y: 0 },
    data: { title: topo.system, count: comps.length + ghosts.length } satisfies GroupNodeData,
    style: { width: groupWidth, height: groupHeight },
    draggable: false,
    selectable: false,
  })

  // Topic publish/subscribe edges. A publish leaves the component's right
  // ('ext') handle for the topic; a subscribe leaves the topic's right ('out')
  // handle for the subscriber.
  for (const c of comps) {
    const cref = `component:${c.name}`
    const comp = nodeId.get(cref)!
    for (const p of c.publishes ?? []) {
      const target = nodeId.get(topicId(p.pubsub, p.topic))
      if (!target) continue
      edges.push({
        id: `e:pub:${c.name}:${p.pubsub}/${p.topic}`,
        source: comp,
        sourceHandle: 'ext',
        target,
        targetHandle: 'in',
        markerEnd: { type: MarkerType.ArrowClosed },
        className: 'rf-edge-ext',
      })
    }
    for (const s of c.subscribes ?? []) {
      const source = nodeId.get(topicId(s.pubsub, s.topic))
      if (!source) continue
      edges.push({
        id: `e:sub:${s.pubsub}/${s.topic}:${c.name}`,
        type: 'subscription',
        source,
        sourceHandle: 'out',
        target: comp,
        targetHandle: 'in',
        markerEnd: { type: MarkerType.ArrowClosed },
        className: 'rf-edge-ext',
        data: { subscription: s } satisfies SubscriptionEdgeData,
      })
    }
  }

  // Externals sit outside the boundary: a source (input port) directly left
  // of its component, a destination (output port) on a rail off the
  // boundary's right edge, aligned with its component's row and bumped down
  // when rows collide. Sources flow in on the left, destinations out on the
  // right — the same in → process → out reading as the columns inside.
  const railX = groupWidth + EXT_GAP
  const railYs: number[] = []
  const railY = (want: number): number => {
    let y = want
    while (railYs.some((used) => Math.abs(used - y) < EXT_H + EXT_VGAP)) {
      y += EXT_H + EXT_VGAP
    }
    railYs.push(y)
    return y
  }
  const pushExternal = (id: string, data: ExtNodeData, x: number, y: number): void => {
    if (nodes.some((n) => n.id === id)) return
    nodes.push({
      id,
      type: 'external',
      position: { x, y },
      style: { width: EXT_W, height: EXT_H },
      data,
      draggable: true,
    })
  }

  for (const c of comps) {
    const cref = `component:${c.name}`
    const comp = nodeId.get(cref)!
    const anchor = compPos.get(cref)!
    for (const use of c.ports ?? []) {
      const port = portMeta.get(use.port)
      const isInput = use.direction === 'in'
      const extId = `ext:${use.port}`
      const data: ExtNodeData = {
        name: port?.externalSystem ? refName(port.externalSystem) : use.port,
        type: 'port',
        direction: isInput ? 'input' : undefined,
        port: use.port,
      }
      if (isInput) {
        pushExternal(extId, data, anchor.x - EXT_W - EXT_GAP, anchor.y)
        edges.push({
          id: `e:port:${c.name}:${use.port}`,
          source: extId,
          sourceHandle: 'out',
          target: comp,
          targetHandle: 'in',
          markerEnd: { type: MarkerType.ArrowClosed },
          className: 'rf-edge-ext',
        })
      } else {
        pushExternal(extId, data, railX, railY(anchor.y))
        edges.push({
          id: `e:port:${c.name}:${use.port}`,
          source: comp,
          sourceHandle: 'ext',
          target: extId,
          targetHandle: 'in',
          markerEnd: { type: MarkerType.ArrowClosed },
          className: 'rf-edge-ext',
        })
      }
    }
  }

  // Systems on the far end of a registry message sit outside the boundary
  // like ports do: a publisher on the left feeding the topic, a subscriber
  // on the right rail fed by it. One node per peer and role, one edge per
  // topic; the node lists the messages it stands for.
  const leftX = -EXT_W - EXT_GAP
  const leftYs: number[] = []
  const leftY = (want: number): number => {
    let y = want
    while (leftYs.some((used) => Math.abs(used - y) < EXT_H + EXT_VGAP)) y += EXT_H + EXT_VGAP
    leftYs.push(y)
    return y
  }
  for (const n of nodes) {
    if (n.type === 'external' && (n.data as ExtNodeData).direction === 'input') leftYs.push(n.position.y)
  }
  const peers = new Map<string, { link: PeerLink; lines: string[]; drift: boolean; topics: Set<string> }>()
  for (const link of peerLinks(topo, others)) {
    const tid = topicId(link.pubsub, link.topic)
    if (!nodeId.has(tid)) continue
    const key = `peer:${link.role}:${link.path}`
    const peer = peers.get(key) ?? { link, lines: [], drift: false, topics: new Set<string>() }
    const drift = link.peerSchema !== link.schema
    peer.drift ||= drift
    peer.lines.push(
      drift
        ? `${link.message}\n  here ${link.schema}\n  there ${link.peerSchema ?? 'no pin'}`
        : `${link.message} @ ${link.schema}`,
    )
    peer.topics.add(tid)
    peers.set(key, peer)
  }
  for (const [id, { link, lines, drift, topics }] of peers) {
    const topicNode = nodes.find((n) => n.id === [...topics][0])
    const want = (topicNode?.position.y ?? contentTop) + (INFRA_H - EXT_H) / 2
    const subscriber = link.role === 'subscribes'
    pushExternal(
      id,
      {
        name: link.system,
        type: 'system',
        system: link.path,
        role: link.role,
        drift,
        detail: lines.join('\n'),
      },
      subscriber ? railX : leftX,
      subscriber ? railY(want) : leftY(want),
    )
    for (const tid of topics) {
      edges.push(
        subscriber
          ? {
              id: `e:${id}:${tid}`,
              source: tid,
              sourceHandle: 'out',
              target: id,
              targetHandle: 'in',
              markerEnd: { type: MarkerType.ArrowClosed },
              className: `rf-edge-ext rf-edge-peer${drift ? ' drift' : ''}`,
            }
          : {
              id: `e:${id}:${tid}`,
              source: id,
              sourceHandle: 'out',
              target: tid,
              targetHandle: 'in',
              markerEnd: { type: MarkerType.ArrowClosed },
              className: `rf-edge-ext rf-edge-peer${drift ? ' drift' : ''}`,
            },
      )
    }
  }

  return { nodes, edges, ghosts }
}

function GroupNode({ data }: NodeProps) {
  const { title, count } = data as GroupNodeData
  return (
    <div className="rf-group">
      <div className="rf-group-title">
        <span>{title}</span>
        <span className="count">{count}</span>
      </div>
    </div>
  )
}

function IntegrationNode({ data }: NodeProps) {
  const { name, template, dataFlow, selected, trigger, ghost, seed } = data as IntNodeData
  const onSeed = useContext(SeedContext)
  const Icon = dataFlow ? DATA_FLOW_ICONS[dataFlow] : MemoryIcon
  return (
    <div className={`rf-int${selected ? ' selected' : ''}${ghost ? ' ghost' : ''}`}>
      <div className="rf-int-head">
        <Icon className="rf-int-icon" aria-hidden />
        <span className="rf-int-name">{name}</span>
        {template && <span className="rf-int-tag">{template}</span>}
        {trigger && (
          <span className="rf-int-tag" title="schedule trigger">
            {trigger}
          </span>
        )}
        {ghost && (
          <span
            className="rf-int-tag ghost-tag"
            title="scaffolded, not in the declared topology yet"
          >
            scaffolded
          </span>
        )}
        {/* The seed action sits last: the first tag's auto margin pushes the
            whole trailing cluster right, and the button hangs off its end. */}
        {seed === 'ready' && (
          <button
            type="button"
            className="rf-int-seed nodrag"
            title="Seed a test file into this extractor's dev folder"
            onClick={(e) => {
              // The card click selects the integration; the action is not a
              // selection.
              e.stopPropagation()
              onSeed(name)
            }}
          >
            <FileUploadIcon aria-hidden />
          </button>
        )}
        {seed === 'ghost' && (
          <button
            type="button"
            className="rf-int-seed"
            disabled
            title="Seeding needs the declared topology — update the host and refresh first"
          >
            <FileUploadIcon aria-hidden />
          </button>
        )}
      </div>

      <Handle type="target" position={Position.Left} id="in" />
      <Handle type="source" position={Position.Bottom} id="infra" />
      <Handle type="source" position={Position.Right} id="ext" />
    </div>
  )
}

// SlotNode is a create placeholder: one per archetype column, low-contrast
// until hovered. Clicking it opens a menu of the block templates for that
// column in place; picking one opens the create drawer on that template's
// form. It has no handles — a slot carries no wiring.
const SLOT_LABELS: Record<SlotKind, { name: string; hint: string }> = {
  'edge-in': { name: 'Edge block', hint: 'scaffold an inbound block' },
  core: { name: 'Core block', hint: 'scaffold a core block' },
  'edge-out': { name: 'Edge block', hint: 'scaffold an outbound block' },
}

function SlotNode({ data }: NodeProps) {
  const { kind } = data as SlotNodeData
  const menu = useContext(SlotMenuContext)
  const [open, setOpen] = useState(false)
  const [showAll, setShowAll] = useState(false)
  const rootRef = useRef<HTMLDivElement>(null)

  // Close on outside click or Escape, as the Combobox does.
  useEffect(() => {
    if (!open) return
    function onDoc(e: MouseEvent) {
      if (rootRef.current && !rootRef.current.contains(e.target as globalThis.Node)) {
        setOpen(false)
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onDoc)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDoc)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const options = menu.list
    ? showAll
      ? templateEntries(menu.list)
      : slotCandidates(menu.list, kind)
    : []

  return (
    <div className="rf-slot-wrap" ref={rootRef}>
      <button
        type="button"
        className={`rf-slot${open ? ' open' : ''}`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => {
          if (!open) {
            menu.load()
            setShowAll(false)
          }
          setOpen((o) => !o)
        }}
      >
        <span className="rf-slot-plus" aria-hidden>
          +
        </span>
        <span className="rf-slot-text">
          <span className="rf-slot-name">{SLOT_LABELS[kind].name}</span>
          <span className="rf-slot-hint">{SLOT_LABELS[kind].hint}</span>
        </span>
      </button>
      {open && (
        <div className="combo-pop rf-slot-menu nodrag nowheel nopan" role="menu">
          {menu.error && <div className="combo-empty">{menu.error}</div>}
          {!menu.list && !menu.error && <div className="combo-empty">loading templates…</div>}
          {menu.list && options.length === 0 && (
            <div className="combo-empty">
              no block template in {menu.list.owner}/{menu.list.repo}@{menu.list.version}{' '}
              carries <code>intropy.io/data-flow: {slotDataFlows(kind).join(' | ')}</code>
            </div>
          )}
          {options.length > 0 && (
            <ul className="combo-list">
              {options.map((o) => (
                <li key={o.name}>
                  <button
                    type="button"
                    role="menuitem"
                    className="combo-option"
                    title={o.description}
                    onClick={() => {
                      setOpen(false)
                      menu.onPick(o)
                    }}
                  >
                    <span className="combo-option-label">{optionLabel(o)}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          {menu.list && !showAll && (
            <button
              type="button"
              className="drawer-show-all rf-slot-menu-all"
              onClick={() => setShowAll(true)}
            >
              show all templates
            </button>
          )}
        </div>
      )}
    </div>
  )
}

// TopicNode is a declared pub/sub topic: the first-class hop between
// components a declared topology makes visible. Contract topics show their
// contract ref; internal ones their data entity. The node draws as a
// horizontal cylinder — the message-channel glyph — so a topic reads as
// infrastructure between components, never as another component card.
function TopicNode({ data }: NodeProps) {
  const { name, entity, contract, detail } = data as TopicNodeData
  // Topic names share a long common prefix, so lead with the short entity and
  // keep the full topic/contract in a tooltip. Fall back to the name when a
  // topic declares no entity.
  const primary = entity ?? name
  const secondary = contract ?? name
  const tip = [name, detail ?? contract].filter(Boolean).join('\n')
  return (
    <div className="rf-infra pubsub rf-topic-cyl" title={tip}>
      {/* Silhouette: a rectangle with both ends bulging as elliptical arcs;
          the extra arc is the near cap's seam, making the left end read as
          the visible face of the cylinder. */}
      <svg className="rf-cyl" viewBox="0 0 200 76" aria-hidden focusable="false">
        <path className="rf-cyl-body" d="M 12 3 H 188 A 9 35 0 0 1 188 73 H 12 A 9 35 0 0 1 12 3 Z" />
        <path className="rf-cyl-seam" d="M 12 3 A 9 35 0 0 1 12 73" />
      </svg>
      <Handle type="target" position={Position.Left} id="in" />
      <HubIcon className="rf-infra-icon" aria-hidden />
      <div className="rf-infra-text">
        <span className="rf-infra-name">{primary}</span>
        <span className="rf-infra-kind">{secondary}</span>
      </div>
      <Handle type="source" position={Position.Right} id="out" />
    </div>
  )
}

function ExternalNode({ data }: NodeProps) {
  const { name, type, direction, role, drift, detail } = data as ExtNodeData
  const isDisk = /localstorage|localfile|disk|file/i.test(type)
  const Icon = role ? HubIcon : isDisk ? HardDriveIcon : CloudIcon
  const kind = role
    ? role === 'subscribes'
      ? 'subscriber'
      : 'publisher'
    : direction === 'input'
      ? 'source'
      : isDisk
        ? 'disk'
        : 'external'
  const title = role
    ? `${name} ${role} — click to open it${drift ? '\nschema versions differ' : ''}\n${detail ?? ''}`
    : undefined
  return (
    <div className={`rf-ext${role ? ' peer' : ''}${drift ? ' drift' : ''}`} title={title}>
      <Handle type="target" position={Position.Left} id="in" />
      <Handle type="target" position={Position.Top} id="top" />
      <Handle type="source" position={Position.Right} id="out" />
      <Icon className="rf-ext-icon" aria-hidden />
      <div className="rf-ext-text">
        <span className="rf-ext-name">{name}</span>
        <span className="rf-ext-kind" title={type}>
          {kind}
        </span>
      </div>
    </div>
  )
}

const NODE_TYPES = {
  group: GroupNode,
  integration: IntegrationNode,
  external: ExternalNode,
  topic: TopicNode,
  slot: SlotNode,
}

const EDGE_TYPES = {
  subscription: SubscriptionEdge,
}
