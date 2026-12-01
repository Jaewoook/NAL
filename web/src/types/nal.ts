export type FlowId = 'all' | 'ingress' | 'ai' | 'security' | 'storage';

export interface DiagramComponent {
  id: string;
  name: string;
  subtitle: string;
  role: string;
  details: string[];
  flows: Exclude<FlowId, 'all'>[];
  featured?: boolean;
}

export interface DiagramNode {
  id: string;
  name: string;
  subtitle: string;
  role: string;
  badgeText?: string;
  badgeAccent?: boolean;
  defaultFill: string;
  activeFill: string;
  highlightFlows: Exclude<FlowId, 'all'>[];
  footerNote?: string;
  details: string[];
  flows: Exclude<FlowId, 'all'>[];
  components: DiagramComponent[];
}

export interface DiagramEdge {
  id: string;
  label: string;
  flows: Exclude<FlowId, 'all'>[];
  bidirectional?: boolean;
}

export interface TrafficFlow {
  id: FlowId;
  label: string;
  summary: string;
  description: string;
}

export interface FlowHighlightState {
  activeNodeIds: Set<string>;
  activeComponentIds: Set<string>;
  activeEdgeIds: Set<string>;
}

export type HardwareIllustrationId = 'mac-mini' | 'mac-studio' | 'synology-nas' | 'raspberry-pi';

export interface HardwareNode {
  id: string;
  name: string;
  shortName: string;
  subtitle: string;
  role: string;
  illustration: HardwareIllustrationId;
  finishTint: 'space-gray' | 'sky-blue' | 'soft-purple' | 'starlight';
  highlightStat?: string;
  diagramNodeId?: string;
  specs: {
    processor: string;
    memory: string;
    storage: string;
    network: string;
  };
}

export type LabServiceThumbnailId = 'homebrew-tap' | 'draw-blueprint';

export interface LabService {
  id: string;
  name: string;
  displayUrl: string;
  url: string;
  ctaLabel: string;
  category: string;
  description: string;
  thumbnail: LabServiceThumbnailId;
}
