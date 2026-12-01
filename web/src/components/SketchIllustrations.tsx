import type { HardwareIllustrationId, LabServiceThumbnailId } from '../types/nal';

export function HardwareSketch({ kind }: { kind: HardwareIllustrationId }) {
  switch (kind) {
    case 'mac-mini':
      return (
        <svg viewBox="0 0 120 74" fill="none" className="h-16 w-28" aria-hidden="true">
          {/* Hand-drawn Apple Mac Mini */}
          <path
            d="M 18 35 C 19 25, 29 22, 60 22 C 91 22, 101 25, 102 35 L 101 47 C 100 54, 91 56, 60 56 C 29 56, 20 54, 19 47 Z"
            fill="#FFFFFF"
            stroke="#1D1D1F"
            strokeWidth="1.7"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <path
            d="M 20 38 C 34 42, 86 42, 100 38"
            stroke="#1D1D1F"
            strokeWidth="1.2"
            strokeOpacity="0.35"
            strokeLinecap="round"
          />
          {/* Subtle top emblem & front LED */}
          <circle cx="60" cy="31" r="3.4" fill="#1D1D1F" fillOpacity="0.18" />
          <circle cx="88" cy="48" r="1.4" fill="#1D1D1F" />
          <path
            d="M 28 57 C 42 59, 78 59, 92 57"
            stroke="#1D1D1F"
            strokeWidth="1.2"
            strokeOpacity="0.25"
            strokeLinecap="round"
          />
        </svg>
      );

    case 'mac-studio':
      return (
        <svg viewBox="0 0 120 74" fill="none" className="h-16 w-28" aria-hidden="true">
          {/* Hand-drawn Apple Mac Studio */}
          <path
            d="M 24 22 C 25 14, 34 12, 60 12 C 86 12, 95 14, 96 22 L 95 52 C 94 59, 86 61, 60 61 C 34 61, 26 59, 25 52 Z"
            fill="#FFFFFF"
            stroke="#1D1D1F"
            strokeWidth="1.7"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <path
            d="M 25 25 C 38 29, 82 29, 95 25"
            stroke="#0071E3"
            strokeWidth="1.2"
            strokeOpacity="0.4"
            strokeLinecap="round"
          />
          {/* Front Thunderbolt / SD ports */}
          <path d="M 35 47 L 35 52" stroke="#1D1D1F" strokeWidth="1.8" strokeLinecap="round" />
          <path d="M 41 47 L 41 52" stroke="#1D1D1F" strokeWidth="1.8" strokeLinecap="round" />
          <path d="M 49 49.5 L 59 49.5" stroke="#1D1D1F" strokeWidth="1.8" strokeLinecap="round" />
          <circle cx="84" cy="49.5" r="1.5" fill="#0071E3" />
          <circle cx="60" cy="20" r="3.2" fill="#0071E3" fillOpacity="0.2" />
        </svg>
      );

    case 'synology-nas':
      return (
        <svg viewBox="0 0 120 74" fill="none" className="h-16 w-28" aria-hidden="true">
          {/* Hand-drawn 4-bay Synology NAS */}
          <path
            d="M 26 20 L 42 12 L 92 14 L 92 54 L 78 62 L 26 60 Z"
            fill="#FFFFFF"
            stroke="#1D1D1F"
            strokeWidth="1.7"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <path
            d="M 26 20 L 78 22 L 78 62"
            stroke="#1D1D1F"
            strokeWidth="1.4"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <path d="M 78 22 L 92 14" stroke="#1D1D1F" strokeWidth="1.4" strokeLinecap="round" />
          {/* 4 drive bays */}
          {[33, 44, 55, 66].map((x) => (
            <rect
              key={x}
              x={x}
              y="26"
              width="8"
              height="28"
              rx="1.5"
              fill="#F5F0FF"
              stroke="#1D1D1F"
              strokeWidth="1.2"
            />
          ))}
          <circle cx="84" cy="26" r="1.4" fill="#6366F1" />
          <circle cx="84" cy="31" r="1.4" fill="#10B981" />
        </svg>
      );

    case 'raspberry-pi':
      return (
        <svg viewBox="0 0 120 74" fill="none" className="h-16 w-28" aria-hidden="true">
          {/* Hand-drawn Raspberry Pi 3B+ PCB */}
          <rect
            x="22"
            y="16"
            width="74"
            height="44"
            rx="5"
            fill="#E8F5E9"
            stroke="#1D1D1F"
            strokeWidth="1.7"
          />
          {/* GPIO header pins */}
          <rect x="28" y="20" width="42" height="6" rx="1" fill="#1D1D1F" fillOpacity="0.82" />
          {/* SoC chip */}
          <rect
            x="43"
            y="32"
            width="16"
            height="16"
            rx="2"
            fill="#FFFFFF"
            stroke="#1D1D1F"
            strokeWidth="1.4"
          />
          {/* Ethernet + USB ports on right edge */}
          <rect
            x="82"
            y="22"
            width="17"
            height="12"
            rx="1.5"
            fill="#F5F5F7"
            stroke="#1D1D1F"
            strokeWidth="1.4"
          />
          <rect
            x="84"
            y="38"
            width="15"
            height="14"
            rx="1.5"
            fill="#F5F5F7"
            stroke="#1D1D1F"
            strokeWidth="1.4"
          />
          {/* Status LEDs */}
          <circle cx="30" cy="52" r="2" fill="#F59E0B" />
          <circle cx="37" cy="52" r="2" fill="#10B981" />
        </svg>
      );

    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

export function LabServiceThumbnail({ kind }: { kind: LabServiceThumbnailId }) {
  switch (kind) {
    case 'homebrew-tap':
      return (
        <div
          aria-hidden="true"
          className="flex h-32 w-full items-center justify-center rounded-xl bg-[#FFFBEB] p-4 sm:h-full sm:w-44 sm:shrink-0"
        >
          <svg viewBox="0 0 140 100" fill="none" className="h-24 w-32">
            {/* Airy sketched terminal window */}
            <rect
              x="14"
              y="14"
              width="86"
              height="60"
              rx="8"
              fill="#FFFFFF"
              stroke="#1D1D1F"
              strokeWidth="1.7"
            />
            <path d="M 14 28 L 100 28" stroke="#1D1D1F" strokeWidth="1.3" />
            <circle cx="24" cy="21" r="2.2" fill="#F59E0B" />
            <circle cx="32" cy="21" r="2.2" fill="#D2D2D7" />
            <circle cx="40" cy="21" r="2.2" fill="#D2D2D7" />
            {/* Prompt glyph >_ */}
            <path
              d="M 26 42 L 35 48 L 26 54"
              stroke="#1D1D1F"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            <path d="M 41 54 L 54 54" stroke="#D97706" strokeWidth="2" strokeLinecap="round" />
            {/* Sketched package cask box */}
            <path
              d="M 78 52 L 102 42 L 124 52 L 124 78 L 102 88 L 78 78 Z"
              fill="#FEF3C7"
              stroke="#1D1D1F"
              strokeWidth="1.7"
              strokeLinejoin="round"
            />
            <path
              d="M 78 52 L 102 62 L 124 52 M 102 62 L 102 88"
              stroke="#1D1D1F"
              strokeWidth="1.4"
              strokeLinejoin="round"
            />
            <path d="M 90 47 L 112 57" stroke="#D97706" strokeWidth="1.5" strokeLinecap="round" />
          </svg>
        </div>
      );

    case 'draw-blueprint':
      return (
        <div
          aria-hidden="true"
          className="flex h-32 w-full items-center justify-center rounded-xl bg-[#EFF6FF] p-4 sm:h-full sm:w-44 sm:shrink-0"
        >
          <svg viewBox="0 0 140 100" fill="none" className="h-24 w-32">
            {/* Technical blueprint sheet */}
            <rect
              x="18"
              y="14"
              width="88"
              height="72"
              rx="6"
              fill="#FFFFFF"
              stroke="#1D1D1F"
              strokeWidth="1.7"
            />
            {/* Inner CAD grid & drawing geometry */}
            <path
              d="M 32 30 L 82 30 L 82 70 L 32 70 Z"
              fill="#EFF6FF"
              stroke="#0071E3"
              strokeWidth="1.4"
              strokeDasharray="4 3"
            />
            <circle cx="57" cy="50" r="14" stroke="#0071E3" strokeWidth="1.5" />
            <path d="M 32 70 L 82 30" stroke="#0071E3" strokeWidth="1.2" strokeOpacity="0.6" />
            {/* Ruler along left */}
            <path
              d="M 10 22 L 10 78 M 7 28 L 13 28 M 7 40 L 13 40 M 7 52 L 13 52 M 7 64 L 13 64"
              stroke="#1D1D1F"
              strokeWidth="1.4"
              strokeLinecap="round"
            />
            {/* Apple Pencil sketching diagonally */}
            <path
              d="M 86 62 L 118 30 L 125 37 L 93 69 L 82 72 Z"
              fill="#FFFFFF"
              stroke="#1D1D1F"
              strokeWidth="1.7"
              strokeLinejoin="round"
            />
            <path d="M 111 37 L 118 44" stroke="#0071E3" strokeWidth="1.6" />
          </svg>
        </div>
      );

    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}
