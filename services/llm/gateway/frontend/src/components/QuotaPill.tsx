import { useEffect, useState } from 'react';
import type { QuotaSnapshot } from '../types';
import { QuotaRing, toQuotaPercent } from './QuotaRing';

export interface QuotaPillProps {
  quota: QuotaSnapshot;
  imageGenEnabled: boolean;
}

export function QuotaPill({ quota, imageGenEnabled }: QuotaPillProps) {
  const [isQuotaOpen, setIsQuotaOpen] = useState(false);

  useEffect(() => {
    if (!isQuotaOpen) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setIsQuotaOpen(false);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [isQuotaOpen]);

  const isExhausted = quota.tier === 'exhausted';
  const isFallback = quota.tier === 'fallback';

  const tier1Pct = toQuotaPercent(quota.tier1_remaining, quota.tier1_limit);
  const tier2Pct = toQuotaPercent(quota.tier2_remaining, quota.tier2_limit);
  const webSearchPct = toQuotaPercent(quota.web_search_remaining, quota.web_search_limit);
  const imageUploadPct = toQuotaPercent(quota.image_upload_remaining, quota.image_upload_limit);
  const imageGenPct = toQuotaPercent(quota.image_gen_remaining, quota.image_gen_limit);

  const activePercent = isExhausted ? 0 : isFallback ? tier2Pct : tier1Pct;
  const activeTone = isExhausted ? 'exhausted' : isFallback ? 'fallback' : 'primary';
  const quotaLabel = isExhausted ? '0%' : isFallback ? `${tier2Pct}% fast` : `${tier1Pct}%`;

  const resetTimeDisplay = (() => {
    if (!quota.reset_at) {
      return null;
    }
    const d = new Date(quota.reset_at);
    if (Number.isNaN(d.getTime())) {
      return null;
    }
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  })();

  return (
    <div className="relative shrink-0">
      <button
        type="button"
        data-testid="quota-pill"
        aria-label={`Usage quota ${quotaLabel}`}
        aria-expanded={isQuotaOpen}
        onClick={() => setIsQuotaOpen((v) => !v)}
        className="flex items-center gap-1.5 rounded-full border border-zinc-200 bg-white/80 px-2.5 py-1 text-xs text-zinc-700 transition-colors hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-900/80 dark:text-zinc-300 dark:hover:bg-zinc-800"
      >
        <QuotaRing percent={activePercent} size={16} strokeWidth={2.25} tone={activeTone} />
        <span className="whitespace-nowrap font-medium tabular-nums">{quotaLabel}</span>
      </button>

      {isQuotaOpen && (
        <>
          <button
            type="button"
            data-backdrop="true"
            aria-label="Close quota menu"
            onClick={() => setIsQuotaOpen(false)}
            className="fixed inset-0 z-40 cursor-default"
          />
          <div
            data-testid="quota-popover"
            className="absolute right-0 bottom-full z-50 mb-2 w-[min(16rem,calc(100dvw-1.5rem))] space-y-2 rounded-xl border border-zinc-200 bg-white p-3 text-left shadow-xl dark:border-zinc-800 dark:bg-zinc-900"
          >
            <p className="text-xs font-semibold tracking-wide text-zinc-500 uppercase dark:text-zinc-400">
              3-Hour Usage Quota
            </p>
            <div className="space-y-1.5 text-sm">
              <div
                className="flex items-center justify-between"
                title={`${quota.tier1_remaining} / ${quota.tier1_limit} remaining`}
              >
                <span className="text-zinc-600 dark:text-zinc-300">Priority chat</span>
                <span className="flex items-center gap-2 font-medium tabular-nums text-zinc-900 dark:text-zinc-100">
                  <QuotaRing percent={tier1Pct} size={15} strokeWidth={2.25} tone="primary" />
                  <span className="w-9 text-right">{tier1Pct}%</span>
                </span>
              </div>
              <div
                className="flex items-center justify-between"
                title={`${quota.tier2_remaining} / ${quota.tier2_limit} remaining`}
              >
                <span className="text-zinc-600 dark:text-zinc-300">Fast fallback</span>
                <span className="flex items-center gap-2 font-medium tabular-nums text-zinc-900 dark:text-zinc-100">
                  <QuotaRing percent={tier2Pct} size={15} strokeWidth={2.25} tone="fallback" />
                  <span className="w-9 text-right">{tier2Pct}%</span>
                </span>
              </div>
              <div
                className="flex items-center justify-between"
                title={`${quota.web_search_remaining} / ${quota.web_search_limit} remaining`}
              >
                <span className="text-zinc-600 dark:text-zinc-300">Web search</span>
                <span className="flex items-center gap-2 font-medium tabular-nums text-zinc-900 dark:text-zinc-100">
                  <QuotaRing percent={webSearchPct} size={15} strokeWidth={2.25} tone="primary" />
                  <span className="w-9 text-right">{webSearchPct}%</span>
                </span>
              </div>
              <div
                className="flex items-center justify-between"
                title={`${quota.image_upload_remaining} / ${quota.image_upload_limit} remaining`}
              >
                <span className="text-zinc-600 dark:text-zinc-300">Image upload</span>
                <span className="flex items-center gap-2 font-medium tabular-nums text-zinc-900 dark:text-zinc-100">
                  <QuotaRing percent={imageUploadPct} size={15} strokeWidth={2.25} tone="primary" />
                  <span className="w-9 text-right">{imageUploadPct}%</span>
                </span>
              </div>
              {imageGenEnabled && (
                <div
                  className="flex items-center justify-between"
                  title={`${quota.image_gen_remaining} / ${quota.image_gen_limit} remaining`}
                >
                  <span className="text-zinc-600 dark:text-zinc-300">Image gen</span>
                  <span className="flex items-center gap-2 font-medium tabular-nums text-zinc-900 dark:text-zinc-100">
                    <QuotaRing percent={imageGenPct} size={15} strokeWidth={2.25} tone="primary" />
                    <span className="w-9 text-right">{imageGenPct}%</span>
                  </span>
                </div>
              )}
            </div>
            {resetTimeDisplay !== null && (
              <p className="border-t border-zinc-100 pt-1 text-xs text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
                Window resets at {resetTimeDisplay}
              </p>
            )}
          </div>
        </>
      )}
    </div>
  );
}
