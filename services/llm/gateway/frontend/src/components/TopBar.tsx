import { ChevronDown, LogIn, Sparkles } from 'lucide-react';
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
      <div className="mx-auto flex max-w-4xl items-center justify-between gap-2 px-4 py-3">
        <div className="flex min-w-0 items-center gap-2">
          <button
            type="button"
            onClick={onNewChat}
            className="flex shrink-0 items-center gap-2 text-zinc-900 hover:opacity-80 dark:text-zinc-100"
          >
            <Sparkles className="h-5 w-5 text-violet-600 dark:text-violet-400" />
            <span className="font-semibold tracking-tight">Atlas AI</span>
          </button>
          <span className="rounded-full border border-zinc-200 bg-zinc-100 px-2 py-0.5 text-xs text-zinc-600 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-400">
            Guest
          </span>

          <div className="relative ml-1">
            <select
              aria-label="Select guest model"
              value={isExhausted || isFallback ? fallbackModel.id : selectedModelId}
              onChange={(e) => onSelectModel(e.currentTarget.value)}
              disabled={isExhausted || isFallback}
              className="max-w-[180px] cursor-pointer appearance-none truncate rounded-md bg-transparent py-1 pr-6 pl-2 text-sm text-zinc-700 hover:bg-zinc-100 focus:ring-2 focus:ring-violet-500/40 focus:outline-none disabled:cursor-default disabled:opacity-70 dark:text-zinc-200 dark:hover:bg-zinc-800"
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
            <ChevronDown className="pointer-events-none absolute top-1/2 right-1 h-4 w-4 -translate-y-1/2 text-zinc-500" />
          </div>

          {isFallback && (
            <span className="rounded border border-amber-200 bg-amber-100 px-1.5 py-0.5 text-[10px] font-medium tracking-wide text-amber-700 uppercase dark:border-amber-800 dark:bg-amber-900/40 dark:text-amber-300">
              Fast
            </span>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <a
            href="/oauth/oidc/login"
            data-testid="sign-in-link"
            className="flex items-center gap-1.5 rounded-lg bg-zinc-900 px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 dark:bg-zinc-100 dark:text-zinc-900"
          >
            <LogIn className="h-4 w-4" />
            <span className="hidden sm:inline">Sign in with NAL Account</span>
            <span className="sm:hidden">Sign in</span>
          </a>
        </div>
      </div>
    </header>
  );
}
