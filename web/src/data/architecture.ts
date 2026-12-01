import type {
  DiagramComponent,
  DiagramEdge,
  DiagramNode,
  FlowHighlightState,
  FlowId,
  TrafficFlow,
} from '../types/nal';

export const TRAFFIC_FLOWS: TrafficFlow[] = [
  {
    id: 'all',
    label: 'All',
    summary: 'Complete 3-host NAL topology',
    description:
      'Distributed multi-node homelab separating zero-trust ingress & container workloads (Axis), bare-metal Apple Silicon AI compute (Atlas), and central RAID persistence (Synology DS925+).',
  },
  {
    id: 'ingress',
    label: 'Zero-Trust Ingress',
    summary: 'Outbound tunnel & SSO authentication',
    description:
      'External traffic enters exclusively through an outbound Cloudflare Tunnel with zero open router ports, terminates TLS at Nginx Proxy Manager, and authenticates via Authentik OIDC & Passkeys.',
  },
  {
    id: 'ai',
    label: 'Local AI Inference',
    summary: 'Axis AI Gateway → Atlas bare-metal oMLX',
    description:
      'Open WebUI and coding agents route OpenAI/Anthropic-compatible requests through AI Gateway (LiteLLM) on Axis, forwarding inference over private LAN to bare-metal oMLX on Atlas (M5 Max · 128GB).',
  },
  {
    id: 'security',
    label: 'Security & Monitoring',
    summary: 'Multi-node vulnerability scanning & host telemetry',
    description:
      'Native macOS launchd daemons on Axis and Atlas coordinate CVE/update scanning, rollback protection, real-time anomaly detection, and heartbeat telemetry across hosts.',
  },
  {
    id: 'storage',
    label: 'Storage & Backup',
    summary: 'Central RAID 5 persistence & encrypted backups',
    description:
      'Axis persists shared state and archives to the Synology DS925+ (32TB RAID 5) over wired LAN, paired with automated encrypted volume and database backups.',
  },
];

export const DIAGRAM_NODES: DiagramNode[] = [
  {
    id: 'ingress',
    name: 'Clients & Ingress',
    subtitle: 'Zero-Trust Edge & Private LAN',
    role: 'Access Boundary',
    defaultFill: '#F5F5F7',
    activeFill: '#F3F8FF',
    highlightFlows: ['ingress'],
    footerNote: 'Zero open router ports',
    details: [
      'Outbound-only Cloudflare Tunnel — zero open ports on the home router.',
      'Public Lab Services and SSO-protected workloads share the same zero-trust ingress gateway.',
      'Private home LAN fabric handles internal DNS resolution and inter-host communication.',
    ],
    flows: ['ingress'],
    components: [
      {
        id: 'cloudflare-edge',
        name: 'Cloudflare Edge',
        subtitle: 'Outbound Zero-Trust Tunnel',
        role: 'External Web Ingress',
        details: [
          'Connects via outbound cloudflared tunnel with zero port forwarding.',
          'Routes public Lab Services and SSO-gated lab workloads to Axis.',
        ],
        flows: ['ingress'],
      },
      {
        id: 'home-lan',
        name: 'Home LAN',
        subtitle: 'Isolated Private Fabric',
        role: 'Local Network Access',
        details: [
          'Dedicated wired gigabit and 2.5GbE interconnect between physical hosts.',
          'Local DNS zone resolution keeps internal traffic off the public internet.',
        ],
        flows: ['ingress'],
      },
    ],
  },
  {
    id: 'axis',
    name: 'Axis',
    subtitle: 'Apple Mac Mini (M2 · 16GB)',
    role: 'Ingress Gateway & Container Virtualization Host',
    badgeText: 'Mac Mini M2 · 16GB',
    defaultFill: '#FFFFFF',
    activeFill: '#FFFFFF',
    highlightFlows: [],
    details: [
      'Apple M2 with 16GB Unified Memory, 256GB SSD, and 1Gbps wired Ethernet.',
      'Runs isolated Docker Compose stacks with named volumes (no bind mounts).',
      'Hosts native macOS launchd Security Hub and Server Monitor daemons.',
    ],
    flows: ['ingress', 'ai', 'security', 'storage'],
    components: [
      {
        id: 'ai-gateway',
        name: 'AI Gateway (LiteLLM)',
        subtitle: 'Unified Inference Proxy & Key Portal',
        role: 'Local AI Control Plane',
        featured: true,
        details: [
          'Translates OpenAI and Anthropic protocols for editors, agents, and chat clients.',
          'Issues SSO-backed virtual API keys with usage accounting in PostgreSQL.',
          'Forwards local model inference over private LAN to bare-metal oMLX on Atlas.',
        ],
        flows: ['ai'],
      },
      {
        id: 'open-webui',
        name: 'Open WebUI',
        subtitle: 'On-Premise AI Chat Interface',
        role: 'Local LLM Workspace',
        details: [
          'Authentik SSO-protected chat workspace routed through AI Gateway.',
          'Keeps prompts and local model sessions inside the homelab boundary.',
        ],
        flows: ['ai'],
      },
      {
        id: 'ingress-sso',
        name: 'Ingress & Authentik SSO',
        subtitle: 'Tunnel · Nginx Proxy · OIDC / Passkeys',
        role: 'Zero-Trust Access & Identity',
        details: [
          'Cloudflare Tunnel + Nginx Proxy Manager handle TLS termination and routing.',
          'Authentik provides central OIDC, Passkeys, and RBAC for all private services.',
        ],
        flows: ['ingress'],
      },
      {
        id: 'axis-security-db',
        name: 'Security Hub, Monitor & PostgreSQL',
        subtitle: 'Host Daemons & Shared Persistence',
        role: 'Observability & State',
        details: [
          'Security Hub coordinates multi-node Docker/Homebrew/CVE scans with 60s rollback protection.',
          'Server Monitor tracks real-time CPU/memory telemetry, anomalies, and heartbeats.',
          'Shared PostgreSQL instance stores state for Auth, AI Gateway, and Hub.',
        ],
        flows: ['security', 'storage'],
      },
    ],
  },
  {
    id: 'atlas',
    name: 'Atlas',
    subtitle: 'Apple Mac Studio (M5 Max · 128GB)',
    role: 'Dedicated Local AI Compute Server',
    badgeText: 'M5 Max · 128GB',
    badgeAccent: true,
    defaultFill: '#F5F5F7',
    activeFill: '#F0F7FF',
    highlightFlows: ['ai', 'security'],
    details: [
      'Apple M5 Max with 128GB Unified Memory, 1TB SSD, and 2.5Gbps wired Ethernet.',
      'Runs oMLX natively on bare metal via launchd for zero virtualization overhead.',
      'Protected by a host-level pfctl firewall accepting inference traffic strictly from Axis.',
    ],
    flows: ['ai', 'security'],
    components: [
      {
        id: 'omlx',
        name: 'Bare-Metal oMLX Engine',
        subtitle: 'Apple Silicon M5 Max GPU · pfctl Axis-Only',
        role: 'Native MLX Inference Server',
        featured: true,
        details: [
          'Dedicated 128GB unified memory pool for large local language models.',
          'Supports continuous batching and prefix caching with zero container overhead.',
          'Host pfctl ingress rules restrict API access exclusively to Axis on the LAN.',
        ],
        flows: ['ai'],
      },
      {
        id: 'atlas-daemons',
        name: 'Atlas Host Daemons',
        subtitle: 'Security Hub Agent & Server Monitor',
        role: 'Remote Node Telemetry & Patching',
        details: [
          'Security Hub LAN Agent reports package/daemon health back to Axis.',
          'Server Monitor streams Apple Silicon hardware telemetry and spike alerts.',
        ],
        flows: ['security'],
      },
    ],
  },
  {
    id: 'nas',
    name: 'Synology DS925+',
    subtitle: 'AMD Ryzen V1500B · 8GB ECC · 32TB RAID 5',
    role: 'Central Persistence & Storage (NAS)',
    badgeText: '32TB RAID 5',
    defaultFill: '#F5F5F7',
    activeFill: '#F3F8FF',
    highlightFlows: ['storage'],
    details: [
      '8GB ECC RAM, 32TB HDD array in RAID 5, and 2.5Gbps wired LAN link.',
      'Stores central archives, model artifacts, and encrypted Docker volume snapshots.',
      'Supports repeatable full-volume restoration via scripted backup workflows.',
    ],
    flows: ['storage'],
    components: [
      {
        id: 'nas-storage',
        name: 'Central Volume Storage & Backups',
        subtitle: '32TB RAID 5 · Encrypted Volume Snapshots',
        role: 'Persistent Storage Anchor',
        details: [
          'Automated snapshots and data scrubbing across the 32TB RAID 5 array.',
          'Encrypted volume tarballs and PostgreSQL dumps synced off-host for disaster recovery.',
        ],
        flows: ['storage'],
      },
    ],
  },
];

export const DIAGRAM_EDGES: DiagramEdge[] = [
  {
    id: 'edge-external-ingress',
    label: 'Zero-Trust Tunnel & LAN',
    flows: ['ingress'],
  },
  {
    id: 'edge-ai-inference',
    label: 'LAN: oMLX Inference',
    flows: ['ai'],
  },
  {
    id: 'edge-security-sync',
    label: 'LAN: Hub ↔ Agent',
    flows: ['security'],
    bidirectional: true,
  },
  {
    id: 'edge-nas-storage',
    label: 'LAN: Backups',
    flows: ['storage'],
  },
];

export function getFlowLabel(flowId: FlowId): string {
  return TRAFFIC_FLOWS.find((flow) => flow.id === flowId)?.label ?? flowId;
}

export function getEdgeById(id: string): DiagramEdge | undefined {
  return DIAGRAM_EDGES.find((edge) => edge.id === id);
}

export function getFlowHighlightState(activeFlow: FlowId): FlowHighlightState {
  if (activeFlow === 'all') {
    return {
      activeNodeIds: new Set(DIAGRAM_NODES.map((n) => n.id)),
      activeComponentIds: new Set(DIAGRAM_NODES.flatMap((n) => n.components.map((c) => c.id))),
      activeEdgeIds: new Set(DIAGRAM_EDGES.map((e) => e.id)),
    };
  }

  return {
    activeNodeIds: new Set(
      DIAGRAM_NODES.filter((n) => n.flows.includes(activeFlow)).map((n) => n.id)
    ),
    activeComponentIds: new Set(
      DIAGRAM_NODES.flatMap((n) =>
        n.components.filter((c) => c.flows.includes(activeFlow)).map((c) => c.id)
      )
    ),
    activeEdgeIds: new Set(
      DIAGRAM_EDGES.filter((e) => e.flows.includes(activeFlow)).map((e) => e.id)
    ),
  };
}

export function findInspectableById(id: string | null): DiagramNode | DiagramComponent | null {
  if (!id) return null;

  const node = DIAGRAM_NODES.find((n) => n.id === id);
  if (node) return node;

  for (const item of DIAGRAM_NODES) {
    const comp = item.components.find((c) => c.id === id);
    if (comp) return comp;
  }

  return null;
}
