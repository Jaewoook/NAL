import type { LabService } from '../types/nal';

export const SITE_URL = 'https://nal.jaewook.dev';
export const GITHUB_REPO_URL = 'https://github.com/Jaewoook/NAL';

export const LAB_SERVICES: LabService[] = [
  {
    id: 'homebrew-nal',
    name: 'Homebrew NAL Tap',
    displayUrl: 'homebrew-nal.jaewook.dev',
    url: 'https://homebrew-nal.jaewook.dev',
    ctaLabel: 'Visit Tap',
    category: 'Public Registry',
    description:
      'Self-hosted Homebrew tap registry serving custom CLI formulae and casks directly through NAL.',
    thumbnail: 'homebrew-tap',
  },
  {
    id: 'draw',
    name: 'DRAW',
    displayUrl: 'draw-docs.jaewook.dev',
    url: 'https://draw-docs.jaewook.dev',
    ctaLabel: 'Open Docs',
    category: 'Hosted Web Project',
    description:
      'Drawing Read Analysis Write — documentation site for a PDF editor for technical drawings built as a university capstone project, hosted on NAL.',
    thumbnail: 'draw-blueprint',
  },
];
