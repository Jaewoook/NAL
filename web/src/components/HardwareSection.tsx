import { HARDWARE_NODES } from '../data/hardware';
import type { HardwareNode } from '../types/nal';
import { SketchBox } from './SketchBox';
import { HardwareSketch } from './SketchIllustrations';

export interface HardwareSectionProps {
  onFocusNode: (nodeId: string) => void;
}

const FINISH_FILLS: Record<HardwareNode['finishTint'], string> = {
  'space-gray': '#F5F5F7',
  'sky-blue': '#EFF6FF',
  'soft-purple': '#F5F0FF',
  starlight: '#FCF8EE',
};

export function HardwareSection({ onFocusNode }: HardwareSectionProps) {
  const handleInspect = (diagramNodeId: string) => {
    onFocusNode(diagramNodeId);
    const target = document.getElementById('architecture');
    if (target && typeof target.scrollIntoView === 'function') {
      const prefersReducedMotion =
        typeof window !== 'undefined' &&
        typeof window.matchMedia === 'function' &&
        window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      target.scrollIntoView({
        behavior: prefersReducedMotion ? 'auto' : 'smooth',
        block: 'start',
      });
    }
  };

  return (
    <section
      id="hardware"
      aria-labelledby="hardware-heading"
      className="mx-auto max-w-6xl px-5 py-12 sm:px-8 sm:py-16"
    >
      <div className="flex flex-col gap-2 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <h2
            id="hardware-heading"
            className="text-3xl font-extrabold tracking-tight text-[#1D1D1F] sm:text-4xl"
          >
            Hardware Nodes
          </h2>
          <p className="mt-1.5 text-sm text-[#6E6E73] sm:text-base">
            Four quiet physical machines separating ingress, bare-metal AI compute, storage, and
            edge DNS.
          </p>
        </div>
      </div>

      <div className="mt-8 grid grid-cols-1 gap-5 sm:grid-cols-2 lg:grid-cols-4">
        {HARDWARE_NODES.map((node, idx) => (
          <SketchBox
            key={node.id}
            seed={701 + idx * 17}
            stroke="#1D1D1F"
            fill={FINISH_FILLS[node.finishTint]}
            strokeWidth={1.5}
            roughness={1.2}
            radius={18}
            className="h-full"
            contentClassName="flex h-full flex-col justify-between p-5"
          >
            <div>
              <div className="flex justify-center py-2">
                <HardwareSketch kind={node.illustration} />
              </div>

              <div className="mt-2 text-center">
                <h3 className="text-base font-bold text-[#1D1D1F]">{node.name}</h3>
                <div className="mt-1 flex flex-wrap items-center justify-center gap-1.5 text-xs font-medium text-[#6E6E73]">
                  <span>{node.subtitle}</span>
                  {node.highlightStat && (
                    <span className="font-mono-spec relative inline-flex items-center justify-center px-2.5 py-0.5 text-[11px] font-semibold text-[#005BB5]">
                      <svg
                        viewBox="0 0 64 28"
                        fill="none"
                        aria-hidden="true"
                        className="pointer-events-none absolute inset-0 h-full w-full overflow-visible"
                      >
                        <path
                          d="M 10 5 C 24 1, 52 2, 58 11 C 63 20, 44 27, 22 25 C 6 24, 1 16, 6 9 C 9 5, 16 4, 24 4"
                          stroke="#0071E3"
                          strokeWidth="1.5"
                          strokeLinecap="round"
                        />
                      </svg>
                      <span>{node.highlightStat}</span>
                    </span>
                  )}
                </div>
              </div>

              <dl className="mt-4 space-y-1.5 border-t border-[#1D1D1F]/10 pt-3.5 text-xs">
                <div className="flex justify-between gap-2">
                  <dt className="text-[#6E6E73]">CPU</dt>
                  <dd className="font-mono-spec text-right font-medium text-[#1D1D1F]">
                    {node.specs.processor}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-[#6E6E73]">Memory</dt>
                  <dd className="font-mono-spec text-right font-medium text-[#1D1D1F]">
                    {node.specs.memory}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-[#6E6E73]">Storage</dt>
                  <dd className="font-mono-spec text-right font-medium text-[#1D1D1F]">
                    {node.specs.storage}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-[#6E6E73]">Network</dt>
                  <dd className="font-mono-spec text-right font-medium text-[#1D1D1F]">
                    {node.specs.network}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="mt-4 pt-2 text-center">
              {node.diagramNodeId ? (
                <button
                  type="button"
                  onClick={() => {
                    if (node.diagramNodeId) {
                      handleInspect(node.diagramNodeId);
                    }
                  }}
                  aria-label={`Inspect ${node.shortName} in architecture`}
                  className="inline-flex items-center gap-1 rounded-full px-3 py-1 text-xs font-semibold text-[#005BB5] transition-colors hover:bg-[#0071E3]/10 focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3]"
                >
                  <span>Inspect in diagram</span>
                  <span aria-hidden="true">↑</span>
                </button>
              ) : (
                <span className="font-mono-spec inline-block rounded-full bg-[#1D1D1F]/5 px-3 py-1 text-[11px] text-[#57575C]">
                  {node.role}
                </span>
              )}
            </div>
          </SketchBox>
        ))}
      </div>
    </section>
  );
}
