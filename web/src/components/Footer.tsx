import { GITHUB_REPO_URL, SITE_URL } from '../data/labServices';

export function Footer() {
  return (
    <footer className="mx-auto max-w-6xl px-5 pt-8 pb-14 sm:px-8">
      <div className="flex flex-wrap items-center justify-center gap-x-3 gap-y-2 border-t border-[#1D1D1F]/10 pt-8 text-xs text-[#6E6E73]">
        <a
          href={SITE_URL}
          className="font-mono-spec rounded transition-colors hover:text-[#1D1D1F] focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3]"
        >
          nal.jaewook.dev
        </a>
        <span aria-hidden="true">·</span>
        <a
          href={GITHUB_REPO_URL}
          target="_blank"
          rel="noopener noreferrer"
          className="rounded font-medium transition-colors hover:text-[#1D1D1F] focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3]"
        >
          GitHub ↗
        </a>
      </div>
    </footer>
  );
}
