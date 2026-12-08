import { ChevronDown, Sparkles, SquarePen } from 'lucide-react';
import type { FallbackModel, GuestModel, QuotaSnapshot } from '../types';

export interface TopBarProps {
  models: GuestModel[];
  selectedModelId: string;
  onSelectModel: (id: string) => void;
  fallbackModel: FallbackModel;
  quota: QuotaSnapshot;
  onNewChat: () => void;
}

export function TopBar({
  models,
  selectedModelId,
  onSelectModel,
  fallbackModel,
  quota,
  onNewChat,
}: TopBarProps) {
  const isExhausted = quota.tier === 'exhausted';
  const isFallback = quota.tier === 'fallback';

  return (
    <header className="sticky top-0 z-50 border-b border-zinc-200 bg-white/80 backdrop-blur dark:border-zinc-800 dark:bg-zinc-950/80">
      <div className="@container safe-top-bar mx-auto max-w-4xl pb-2.5">
        <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-2">
          <a
            href="https://nal.jaewook.dev"
            data-testid="brand-link"
            className="order-1 inline-flex min-h-[var(--target-size)] shrink-0 items-center gap-1.5 rounded-lg px-1 py-1 text-zinc-900 transition-opacity hover:opacity-80 dark:text-zinc-100"
          >
            <Sparkles
              aria-hidden="true"
              className="h-5 w-5 shrink-0 text-violet-600 dark:text-violet-400"
            />
            <span className="font-semibold tracking-tight">Atlas AI</span>
          </a>

          <button
            type="button"
            onClick={onNewChat}
            aria-label="New chat"
            title="New chat"
            className="order-2 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-zinc-600 transition-colors hover:bg-zinc-100 hover:text-zinc-900 @md:order-3 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
          >
            <SquarePen aria-hidden="true" className="h-4 w-4" />
          </button>

          <div className="order-3 flex w-full min-w-0 items-center gap-2 @md:order-2 @md:w-auto @md:flex-1">
            <div className="relative min-w-0 flex-1 @md:max-w-[220px]">
              <select
                aria-label="Select model"
                value={isExhausted || isFallback ? fallbackModel.id : selectedModelId}
                onChange={(e) => onSelectModel(e.currentTarget.value)}
                disabled={isExhausted || isFallback}
                className="w-full cursor-pointer appearance-none truncate rounded-md border border-zinc-200/80 bg-zinc-50/70 py-1.5 pr-7 pl-2.5 text-base text-zinc-700 hover:bg-zinc-100 focus:ring-2 focus:ring-violet-500/40 focus:outline-none disabled:cursor-default disabled:opacity-70 sm:text-sm @md:border-transparent @md:bg-transparent dark:border-zinc-800 dark:bg-zinc-900/70 dark:text-zinc-200 dark:hover:bg-zinc-800 @md:dark:border-transparent @md:dark:bg-transparent"
              >
                {isFallback || isExhausted ? (
                  <option value={fallbackModel.id}>{fallbackModel.id} · Fast Mode</option>
                ) : (
                  models.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.display_name || m.id}
                    </option>
                  ))
                )}
              </select>
              <ChevronDown
                aria-hidden="true"
                className="pointer-events-none absolute top-1/2 right-2 h-4 w-4 -translate-y-1/2 text-zinc-500"
              />
            </div>

            {isFallback && (
              <span className="shrink-0 rounded border border-amber-200 bg-amber-100 px-1.5 py-0.5 text-[10px] font-medium tracking-wide text-amber-700 uppercase dark:border-amber-800 dark:bg-amber-900/40 dark:text-amber-300">
                Fast
              </span>
            )}
          </div>
        </div>
      </div>
    </header>
  );
}
