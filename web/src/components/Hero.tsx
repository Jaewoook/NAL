import { GITHUB_REPO_URL } from '../data/labServices';
import { NalLogo } from './NalLogo';
import { SketchBox } from './SketchBox';

export function Hero() {
  return (
    <header className="mx-auto max-w-6xl px-5 pt-6 pb-16 sm:px-8 sm:pt-8 sm:pb-24">
      {/* Minimal top bar */}
      <nav aria-label="Primary" className="flex items-center justify-between">
        <NalLogo />
        <a
          href={GITHUB_REPO_URL}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-sm font-medium text-[#1D1D1F] transition-colors hover:bg-[#F5F5F7] focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2 motion-reduce:transition-none"
        >
          <span>GitHub</span>
          <span aria-hidden="true" className="text-xs text-[#6E6E73]">
            ↗
          </span>
        </a>
      </nav>

      {/* Airy Apple iPad mini sketch hero */}
      <div className="relative mx-auto mt-14 max-w-3xl text-center sm:mt-20">
        {/* Handwritten margin annotation + curved arrow (shown on large screens with ample margin) */}
        <div
          aria-hidden="true"
          className="pointer-events-none hidden lg:absolute lg:top-10 lg:-left-8 lg:flex lg:flex-col lg:items-center"
        >
          <span className="font-sketch -rotate-6 text-xl font-semibold text-[#0071E3]">
            4 physical nodes
          </span>
          <svg viewBox="0 0 68 42" fill="none" className="-mt-1 ml-8 h-9 w-14 text-[#0071E3]">
            <path
              d="M 6 6 C 18 28, 38 34, 58 26"
              stroke="currentColor"
              strokeWidth="1.8"
              strokeLinecap="round"
            />
            <path
              d="M 51 20 L 60 26 L 52 33"
              stroke="currentColor"
              strokeWidth="1.8"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        </div>

        <h1 className="text-4xl font-extrabold tracking-tight text-[#1D1D1F] sm:text-6xl sm:leading-[1.08]">
          <span className="block">Network Attached</span>
          <span className="pencil-highlight mt-1">Laboratory.</span>
        </h1>

        <p className="mx-auto mt-6 max-w-xl text-base leading-relaxed text-[#6E6E73] sm:text-lg">
          Zero-trust ingress, bare-metal local AI inference, and resilient RAID storage — running
          quietly across a distributed multi-node homelab.
        </p>

        <div className="mt-9 flex flex-wrap items-center justify-center gap-3.5">
          <a
            href="#architecture"
            className="inline-flex items-center gap-2 rounded-full bg-[#0071E3] px-6 py-3 text-sm font-semibold text-white shadow-sm transition-colors hover:bg-[#005BB5] focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2 motion-reduce:transition-none"
          >
            <span>Explore Architecture</span>
            <span aria-hidden="true">↓</span>
          </a>

          <a
            href={GITHUB_REPO_URL}
            target="_blank"
            rel="noopener noreferrer"
            className="rounded-full focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2"
          >
            <SketchBox
              as="span"
              seed={19}
              stroke="#1D1D1F"
              fill="#F5F5F7"
              strokeWidth={1.3}
              roughness={1.1}
              radius={22}
              padding={2}
              contentClassName="inline-flex items-center gap-1.5 px-5 py-2.5 text-sm font-semibold text-[#1D1D1F] transition-colors hover:text-[#005BB5] motion-reduce:transition-none"
            >
              <span>View on GitHub</span>
              <span aria-hidden="true" className="text-xs">
                ↗
              </span>
            </SketchBox>
          </a>
        </div>
      </div>
    </header>
  );
}
