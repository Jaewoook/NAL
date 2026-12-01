import { type ReactNode, useEffect, useRef, useState } from 'react';
import {
  DIAGRAM_NODES,
  findInspectableById,
  getEdgeById,
  getFlowHighlightState,
  getFlowLabel,
  TRAFFIC_FLOWS,
} from '../data/architecture';
import { cn } from '../lib/cn';
import type { DiagramComponent, DiagramNode, FlowId } from '../types/nal';
import { SketchBox } from './SketchBox';

export interface ArchitectureDiagramProps {
  selectedId: string | null;
  onSelectId: (id: string | null) => void;
}

function isDiagramNode(item: DiagramNode | DiagramComponent): item is DiagramNode {
  return 'components' in item;
}

interface HostZoneCardProps {
  node: DiagramNode;
  seed: number;
  componentSeedBase: number;
  componentSeedStep: number;
  activeFlow: FlowId;
  isDimmed: boolean;
  isSelected: boolean;
  onToggleNode: (nodeId: string) => void;
  renderComponent: (comp: DiagramComponent, seed: number) => ReactNode;
}

function HostZoneCard({
  node,
  seed,
  componentSeedBase,
  componentSeedStep,
  activeFlow,
  isDimmed,
  isSelected,
  onToggleNode,
  renderComponent,
}: HostZoneCardProps) {
  const isHighlighted = activeFlow !== 'all' && node.highlightFlows.includes(activeFlow);
  const emphasized = isSelected || isHighlighted;

  return (
    <div
      data-testid={`diagram-node-${node.id}`}
      data-dimmed={isDimmed ? 'true' : 'false'}
      className={cn(
        'flex flex-col transition-opacity duration-200 motion-reduce:transition-none',
        isDimmed ? 'opacity-70' : 'opacity-100'
      )}
    >
      <SketchBox
        seed={seed}
        stroke={emphasized ? '#0071E3' : '#1D1D1F'}
        fill={isHighlighted ? node.activeFill : node.defaultFill}
        strokeWidth={emphasized ? 2 : 1.5}
        roughness={1.25}
        radius={18}
        className="h-full"
        contentClassName="flex h-full flex-col justify-between p-4 sm:p-5"
      >
        <div>
          <button
            type="button"
            onClick={() => onToggleNode(node.id)}
            aria-pressed={isSelected}
            className="w-full rounded-lg text-left focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2"
          >
            <span className="flex items-baseline justify-between gap-2">
              <span className="text-base font-bold text-[#1D1D1F]">{node.name}</span>
              {node.badgeText && (
                <span
                  className={cn(
                    'font-mono-spec text-[11px]',
                    node.badgeAccent ? 'text-[#005BB5]' : 'text-[#6E6E73]'
                  )}
                >
                  {node.badgeText}
                </span>
              )}
            </span>
            <span className="block text-xs text-[#6E6E73]">
              {node.badgeText ? node.role : node.subtitle}
            </span>
          </button>

          <div className="mt-3.5 space-y-2.5">
            {node.components.map((comp, idx) =>
              renderComponent(comp, componentSeedBase + idx * componentSeedStep)
            )}
          </div>
        </div>

        {node.footerNote && (
          <div className="font-sketch mt-5 text-base text-[#6E6E73]">{node.footerNote}</div>
        )}
      </SketchBox>
    </div>
  );
}

export function ArchitectureDiagram({ selectedId, onSelectId }: ArchitectureDiagramProps) {
  const [activeFlow, setActiveFlow] = useState<FlowId>('all');
  const sectionHeadingRef = useRef<HTMLHeadingElement | null>(null);
  const clearButtonRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && selectedId !== null) {
        if (document.activeElement === clearButtonRef.current) {
          sectionHeadingRef.current?.focus();
        }
        onSelectId(null);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [selectedId, onSelectId]);

  const highlight = getFlowHighlightState(activeFlow);
  const inspected = findInspectableById(selectedId);
  const currentFlowMeta = TRAFFIC_FLOWS.find((f) => f.id === activeFlow) ?? TRAFFIC_FLOWS[0];

  const nodeById = new Map(DIAGRAM_NODES.map((node) => [node.id, node]));
  const ingressNode = nodeById.get('ingress');
  const axisNode = nodeById.get('axis');
  const atlasNode = nodeById.get('atlas');
  const nasNode = nodeById.get('nas');

  if (!ingressNode || !axisNode || !atlasNode || !nasNode) {
    return null;
  }

  const isNodeDimmed = (node: DiagramNode) => {
    if (activeFlow === 'all' || highlight.activeNodeIds.has(node.id)) return false;
    if (selectedId === node.id) return false;
    if (node.components.some((c) => c.id === selectedId)) return false;
    return true;
  };

  const isComponentActive = (compId: string) =>
    selectedId === compId || (activeFlow !== 'all' && highlight.activeComponentIds.has(compId));

  const isComponentDimmed = (compId: string) =>
    activeFlow !== 'all' && !highlight.activeComponentIds.has(compId) && selectedId !== compId;

  const ingressEdge = getEdgeById('edge-external-ingress');
  const aiEdge = getEdgeById('edge-ai-inference');
  const securityEdge = getEdgeById('edge-security-sync');
  const storageEdge = getEdgeById('edge-nas-storage');

  const ingressEdgeActive =
    activeFlow === 'all' || (ingressEdge ? highlight.activeEdgeIds.has(ingressEdge.id) : false);
  const aiEdgeActive =
    activeFlow === 'all' || (aiEdge ? highlight.activeEdgeIds.has(aiEdge.id) : false);
  const securityEdgeActive = securityEdge ? highlight.activeEdgeIds.has(securityEdge.id) : false;
  const storageEdgeActive =
    activeFlow === 'all' || (storageEdge ? highlight.activeEdgeIds.has(storageEdge.id) : false);

  const activeAxisAtlasEdge = activeFlow === 'security' ? securityEdge : aiEdge;
  const topAxisToAtlasActive = activeFlow === 'security' ? securityEdgeActive : aiEdgeActive;
  const topAxisToAtlasBidirectional = Boolean(
    activeFlow === 'security' && activeAxisAtlasEdge?.bidirectional
  );

  const handleToggleNode = (nodeId: string) => {
    onSelectId(selectedId === nodeId ? null : nodeId);
  };

  const handleClearSelection = () => {
    onSelectId(null);
    sectionHeadingRef.current?.focus();
  };

  const renderComponentButton = (comp: DiagramComponent, seed: number) => {
    const active = isComponentActive(comp.id);
    const dimmed = isComponentDimmed(comp.id);
    const selected = selectedId === comp.id;

    return (
      <button
        key={comp.id}
        type="button"
        onClick={() => onSelectId(selected ? null : comp.id)}
        aria-pressed={selected}
        data-dimmed={dimmed ? 'true' : 'false'}
        className={cn(
          'w-full rounded-xl text-left transition-all duration-200 focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2 motion-reduce:transform-none motion-reduce:transition-none',
          dimmed ? 'opacity-70' : 'opacity-100 hover:-translate-y-0.5'
        )}
      >
        <SketchBox
          as="span"
          seed={seed}
          stroke={active ? '#0071E3' : '#1D1D1F'}
          fill={active ? '#EBF5FF' : '#FFFFFF'}
          strokeWidth={active ? 1.9 : 1.3}
          roughness={1.15}
          radius={12}
          padding={3}
          contentClassName="px-3.5 py-2.5"
        >
          <span className="flex items-start justify-between gap-2">
            <span className="block">
              <span className="block text-sm font-semibold text-[#1D1D1F]">{comp.name}</span>
              <span className="mt-0.5 block text-xs text-[#6E6E73]">{comp.subtitle}</span>
            </span>
            {comp.featured && (
              <span className="font-mono-spec shrink-0 rounded-full bg-[#0071E3]/10 px-2 py-0.5 text-[10px] font-medium text-[#005BB5]">
                Core
              </span>
            )}
          </span>
        </SketchBox>
      </button>
    );
  };

  return (
    <section
      id="architecture"
      aria-labelledby="architecture-heading"
      className="mx-auto max-w-6xl px-5 py-12 sm:px-8 sm:py-16"
    >
      <div className="text-center">
        <h2
          ref={sectionHeadingRef}
          id="architecture-heading"
          tabIndex={-1}
          className="text-3xl font-extrabold tracking-tight text-[#1D1D1F] focus:outline-none sm:text-4xl"
        >
          System Architecture
        </h2>
        <p className="mx-auto mt-2.5 max-w-xl text-sm text-[#6E6E73] sm:text-base">
          Filter a traffic path or click any host and component to read its field note.
        </p>
      </div>

      {/* Hand-drawn Flow Filter Pills */}
      <fieldset className="mt-7 flex flex-wrap items-center justify-center gap-2.5 border-0 p-0">
        <legend className="sr-only">Architecture traffic flow filters</legend>
        {TRAFFIC_FLOWS.map((flow, idx) => {
          const isActive = activeFlow === flow.id;
          return (
            <button
              key={flow.id}
              type="button"
              onClick={() => setActiveFlow(flow.id)}
              aria-pressed={isActive}
              className="rounded-full transition-transform duration-150 hover:-translate-y-0.5 focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2 motion-reduce:transform-none motion-reduce:transition-none"
            >
              <SketchBox
                as="span"
                seed={101 + idx * 7}
                stroke={isActive ? '#0071E3' : '#1D1D1F'}
                fill={isActive ? '#EBF5FF' : '#F5F5F7'}
                strokeWidth={isActive ? 1.9 : 1.25}
                roughness={1.05}
                radius={20}
                padding={2}
                contentClassName={cn(
                  'px-4 py-1.5 text-xs font-semibold sm:text-sm',
                  isActive ? 'text-[#005BB5]' : 'text-[#1D1D1F]'
                )}
              >
                {flow.label}
              </SketchBox>
            </button>
          );
        })}
      </fieldset>

      {/* Open Freeform 3-Column Interactive Whiteboard */}
      <div className="mt-10 grid grid-cols-1 items-stretch gap-5 lg:grid-cols-[minmax(0,1fr)_56px_minmax(0,1.25fr)_92px_minmax(0,1.15fr)] lg:gap-0">
        <HostZoneCard
          node={ingressNode}
          seed={201}
          componentSeedBase={210}
          componentSeedStep={11}
          activeFlow={activeFlow}
          isDimmed={isNodeDimmed(ingressNode)}
          isSelected={selectedId === ingressNode.id}
          onToggleNode={handleToggleNode}
          renderComponent={renderComponentButton}
        />

        {/* Connector 1: Ingress -> Axis */}
        <div
          aria-hidden="true"
          className="hidden lg:flex lg:flex-col lg:items-center lg:justify-center"
        >
          <span
            className={cn(
              'font-mono-spec mb-1 text-center text-[9px] leading-tight font-medium',
              ingressEdgeActive ? 'text-[#005BB5]' : 'text-[#8E8E93] opacity-50'
            )}
          >
            {ingressEdge?.label}
          </span>
          <svg viewBox="0 0 56 44" fill="none" className="h-11 w-14 overflow-visible">
            <path
              d="M 2 22 C 18 20, 34 24, 50 22"
              stroke={ingressEdgeActive ? '#0071E3' : '#8E8E93'}
              strokeWidth={ingressEdgeActive ? 2 : 1.4}
              strokeDasharray="6 5"
              strokeLinecap="round"
              className={cn(ingressEdgeActive ? 'ink-flow-active' : 'opacity-40')}
            />
            <path
              d="M 44 16 L 52 22 L 44 28"
              stroke={ingressEdgeActive ? '#0071E3' : '#8E8E93'}
              strokeWidth={ingressEdgeActive ? 2 : 1.4}
              strokeLinecap="round"
              strokeLinejoin="round"
              className={cn(!ingressEdgeActive && 'opacity-40')}
            />
          </svg>
        </div>

        <HostZoneCard
          node={axisNode}
          seed={301}
          componentSeedBase={315}
          componentSeedStep={13}
          activeFlow={activeFlow}
          isDimmed={isNodeDimmed(axisNode)}
          isSelected={selectedId === axisNode.id}
          onToggleNode={handleToggleNode}
          renderComponent={renderComponentButton}
        />

        {/* Connector 2: Axis -> Atlas (top) and Axis -> Synology NAS (bottom diagonal) */}
        <div
          aria-hidden="true"
          className="relative hidden lg:flex lg:flex-col lg:justify-between lg:py-8"
        >
          <div className="flex flex-col items-center">
            <span
              className={cn(
                'font-mono-spec mb-1 text-center text-[10px] leading-tight font-medium',
                topAxisToAtlasActive ? 'text-[#005BB5]' : 'text-[#8E8E93] opacity-50'
              )}
            >
              {activeAxisAtlasEdge?.label}
            </span>
            <svg viewBox="0 0 92 28" fill="none" className="h-7 w-full overflow-visible">
              <path
                d="M 6 14 C 30 11, 60 17, 86 14"
                stroke={topAxisToAtlasActive ? '#0071E3' : '#8E8E93'}
                strokeWidth={topAxisToAtlasActive ? 2.1 : 1.4}
                strokeDasharray="6 5"
                strokeLinecap="round"
                className={cn(topAxisToAtlasActive ? 'ink-flow-active' : 'opacity-40')}
              />
              {topAxisToAtlasBidirectional && (
                <path
                  data-testid="edge-axis-atlas-left-arrow"
                  d="M 13 8 L 4 14 L 13 20"
                  stroke="#0071E3"
                  strokeWidth={2.1}
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              )}
              <path
                d="M 79 8 L 88 14 L 79 20"
                stroke={topAxisToAtlasActive ? '#0071E3' : '#8E8E93'}
                strokeWidth={topAxisToAtlasActive ? 2.1 : 1.4}
                strokeLinecap="round"
                strokeLinejoin="round"
                className={cn(!topAxisToAtlasActive && 'opacity-40')}
              />
            </svg>
          </div>

          <div className="flex flex-col items-center pb-2">
            <svg viewBox="0 0 92 64" fill="none" className="h-16 w-full overflow-visible">
              <path
                d="M 2 10 C 30 20, 58 42, 86 52"
                stroke={storageEdgeActive ? '#0071E3' : '#8E8E93'}
                strokeWidth={storageEdgeActive ? 2 : 1.4}
                strokeDasharray="6 5"
                strokeLinecap="round"
                className={cn(storageEdgeActive ? 'ink-flow-active' : 'opacity-40')}
              />
              <path
                d="M 78 44 L 88 53 L 76 56"
                stroke={storageEdgeActive ? '#0071E3' : '#8E8E93'}
                strokeWidth={storageEdgeActive ? 2 : 1.4}
                strokeLinecap="round"
                strokeLinejoin="round"
                className={cn(!storageEdgeActive && 'opacity-40')}
              />
            </svg>
            <span
              className={cn(
                'font-mono-spec -mt-1 text-center text-[10px] leading-tight font-medium',
                storageEdgeActive ? 'text-[#005BB5]' : 'text-[#8E8E93] opacity-50'
              )}
            >
              {storageEdge?.label}
            </span>
          </div>
        </div>

        {/* Column 3: Atlas (top) + Synology DS925+ (bottom) */}
        <div className="flex flex-col gap-5">
          <HostZoneCard
            node={atlasNode}
            seed={401}
            componentSeedBase={415}
            componentSeedStep={17}
            activeFlow={activeFlow}
            isDimmed={isNodeDimmed(atlasNode)}
            isSelected={selectedId === atlasNode.id}
            onToggleNode={handleToggleNode}
            renderComponent={renderComponentButton}
          />

          <HostZoneCard
            node={nasNode}
            seed={501}
            componentSeedBase={515}
            componentSeedStep={19}
            activeFlow={activeFlow}
            isDimmed={isNodeDimmed(nasNode)}
            isSelected={selectedId === nasNode.id}
            onToggleNode={handleToggleNode}
            renderComponent={renderComponentButton}
          />
        </div>
      </div>

      {/* Softened Ivory Apple Notes-Style Field Note Inspector */}
      <div
        className="mx-auto mt-8 max-w-3xl"
        data-testid="field-note-inspector"
        aria-live="polite"
        aria-atomic="true"
      >
        <SketchBox
          seed={601}
          stroke="#1D1D1F"
          fill="#FFFDF5"
          strokeWidth={1.45}
          roughness={1.15}
          radius={16}
          contentClassName="overflow-hidden p-5 sm:p-6"
        >
          <div className="border-l-4 border-[#F59E0B] pl-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <span className="font-sketch text-lg font-bold text-[#B45309]">Field Note</span>
                <span aria-hidden="true" className="text-[#D2D2D7]">
                  ·
                </span>
                <span className="text-sm font-bold text-[#1D1D1F]">
                  {inspected ? inspected.name : currentFlowMeta.summary}
                </span>
              </div>

              {inspected && (
                <button
                  ref={clearButtonRef}
                  type="button"
                  onClick={handleClearSelection}
                  className="font-mono-spec rounded-full px-2.5 py-0.5 text-[11px] font-medium text-[#6E6E73] transition-colors hover:bg-[#1D1D1F]/5 hover:text-[#1D1D1F] focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2 motion-reduce:transition-none"
                >
                  Clear (Esc)
                </button>
              )}
            </div>

            {inspected ? (
              <div className="mt-2.5">
                <div className="text-xs font-medium text-[#6E6E73]">
                  {inspected.role}
                  {!isDiagramNode(inspected) && ` · ${inspected.subtitle}`}
                </div>
                <ul className="mt-2.5 space-y-1.5 text-sm leading-relaxed text-[#1D1D1F]">
                  {inspected.details.map((line) => (
                    <li key={line} className="flex items-start gap-2">
                      <span
                        aria-hidden="true"
                        className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-[#0071E3]"
                      />
                      <span>{line}</span>
                    </li>
                  ))}
                </ul>
                <div className="mt-3.5 flex flex-wrap items-center gap-1.5">
                  {inspected.flows.map((flowId) => (
                    <span
                      key={flowId}
                      className="font-mono-spec rounded-full bg-[#0071E3]/10 px-2.5 py-0.5 text-[10px] font-medium text-[#005BB5]"
                    >
                      {getFlowLabel(flowId)}
                    </span>
                  ))}
                </div>
              </div>
            ) : (
              <p className="mt-2 text-sm leading-relaxed text-[#6E6E73]">
                {currentFlowMeta.description}
              </p>
            )}
          </div>
        </SketchBox>
      </div>
    </section>
  );
}
