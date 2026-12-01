import { SITE_URL } from '../data/labServices';
import { cn } from '../lib/cn';

export interface NalLogoProps {
  className?: string;
}

export function NalLogo({ className }: NalLogoProps) {
  return (
    <a
      href={SITE_URL}
      aria-label="NAL — Network Attached Laboratory"
      className={cn(
        'group inline-flex items-center gap-3 rounded-xl py-1 pr-2 text-left transition-opacity hover:opacity-85 focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3]',
        className
      )}
    >
      <svg
        viewBox="0 0 68 68"
        fill="none"
        className="h-12 w-12 shrink-0 transition-transform duration-200 group-hover:-rotate-2 motion-reduce:transform-none motion-reduce:transition-none"
        aria-hidden="true"
      >
        {/* Hand-sketched circular outer ring */}
        <path
          d="M 34 4.5 C 50.5 4, 64 16.5, 63.5 34.5 C 63 51, 50.5 63.8, 33.5 63.5 C 16.5 63.2, 4.2 50.5, 4.6 33.5 C 5 16.8, 17.8 5, 34 4.5"
          stroke="#1D1D1F"
          strokeWidth="2.1"
          strokeLinecap="round"
        />
        <path
          d="M 34.8 6.4 C 49.8 6.2, 61.8 18, 61.5 34 C 61.2 49.5, 49.2 61.8, 33.8 61.6 C 18.2 61.4, 6.4 49.2, 6.7 33.8 C 7 18.4, 19.2 6.8, 34.8 6.4"
          stroke="#0071E3"
          strokeWidth="0.9"
          strokeOpacity="0.4"
          strokeLinecap="round"
        />

        {/* Connected N-A-L node-graph strokes echoing assets/images/logo.png */}
        <path
          d="M 18 46.5 L 18.4 22.5 L 28.2 45.2 L 36.2 21.2 L 44.4 45.2 L 44.8 22.8"
          stroke="#1D1D1F"
          strokeWidth="2.3"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        {/* L horizontal foot */}
        <path
          d="M 44.4 45.2 L 53.6 45.2"
          stroke="#0D9488"
          strokeWidth="2.3"
          strokeLinecap="round"
        />
        {/* A crossbar */}
        <path d="M 30 35.8 L 42.4 35.8" stroke="#0071E3" strokeWidth="2.3" strokeLinecap="round" />

        {/* Node dots */}
        <circle cx="18.4" cy="22.5" r="2.7" fill="#FFFFFF" stroke="#6366F1" strokeWidth="2" />
        <circle cx="18" cy="46.5" r="2.7" fill="#6366F1" />
        <circle cx="28.2" cy="45.2" r="2.7" fill="#0071E3" />
        <circle cx="36.2" cy="21.2" r="3.2" fill="#F59E0B" />
        <circle cx="36.2" cy="35.8" r="3" fill="#0071E3" stroke="#FFFFFF" strokeWidth="1.2" />
        <circle cx="44.8" cy="22.8" r="2.7" fill="#FFFFFF" stroke="#0D9488" strokeWidth="2" />
        <circle cx="44.4" cy="45.2" r="2.7" fill="#0D9488" />
        <circle cx="53.6" cy="45.2" r="2.9" fill="#F59E0B" />
      </svg>

      <span className="block leading-none">
        <span className="block text-2xl font-extrabold tracking-tight text-[#1D1D1F]">NAL</span>
        <span className="mt-0.5 block text-[10px] font-semibold tracking-[0.16em] text-[#6E6E73] uppercase">
          Network Attached Laboratory
        </span>
      </span>
    </a>
  );
}
