import { AlertTriangle, Clock, Globe, ImagePlus, Send, Square, Wand2, X } from 'lucide-react';
import { type ChangeEvent, type KeyboardEvent, useRef } from 'react';
import type { FallbackModel, GuestModel, QuotaSnapshot } from '../types';
import { QuotaPill } from './QuotaPill';
import { QuotaRing, toQuotaPercent } from './QuotaRing';

export interface ComposerProps {
  input: string;
  onInputChange: (v: string) => void;
  onSend: () => void;
  onStop: () => void;
  isStreaming: boolean;
  verified: boolean;
  quota: QuotaSnapshot;
  selectedModel: GuestModel | undefined;
  fallbackModel: FallbackModel;
  webSearchEnabled: boolean;
  webSearchActive: boolean;
  onToggleWebSearch: () => void;
  imageUploadEnabled: boolean;
  attachedImagePreview: string | null;
  onAttachImage: (file: File) => void;
  onRemoveImage: () => void;
  imageGenEnabled: boolean;
  imageGenMode: boolean;
  onToggleImageGenMode: () => void;
  statusNotice: string | null;
}

function Banners({
  quota,
  fallbackModel,
  statusNotice,
}: {
  quota: QuotaSnapshot;
  fallbackModel: FallbackModel;
  statusNotice: string | null;
}) {
  const tier1Pct = toQuotaPercent(quota.tier1_remaining, quota.tier1_limit);
  const tier2Pct = toQuotaPercent(quota.tier2_remaining, quota.tier2_limit);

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
    <div className="space-y-2">
      {statusNotice !== null && (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/30 dark:text-rose-300"
        >
          <AlertTriangle aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0" />
          <span>{statusNotice}</span>
        </div>
      )}

      {quota.tier === 'exhausted' && (
        <div
          data-testid="exhausted-banner"
          className="space-y-1.5 rounded-xl border border-zinc-200 bg-zinc-50 p-4 dark:border-zinc-800 dark:bg-zinc-900"
        >
          <div className="flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-zinc-100">
            <Clock
              aria-hidden="true"
              className="h-4 w-4 shrink-0 text-violet-600 dark:text-violet-400"
            />
            <span>Usage limit reached for this 3-hour window</span>
          </div>
          <p className="text-xs text-zinc-500 dark:text-zinc-400">
            Resets {resetTimeDisplay === null ? 'soon' : `at ${resetTimeDisplay}`}. NAL member?{' '}
            <a
              href="/oauth/oidc/login"
              className="text-zinc-600 underline hover:text-zinc-900 dark:text-zinc-300 dark:hover:text-zinc-100"
            >
              Sign in
            </a>
          </p>
        </div>
      )}

      {quota.tier === 'fallback' && (
        <div
          data-testid="fallback-banner"
          className="flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200"
        >
          <QuotaRing
            percent={tier2Pct}
            size={15}
            strokeWidth={2.25}
            tone="fallback"
            className="mt-0.5"
          />
          <span>
            Priority quota reached — continuing in fast mode ({fallbackModel.id}). Thinking, web
            search, and image upload are paused. {tier2Pct}% fast quota left.
          </span>
        </div>
      )}

      {quota.tier === 'standard' && tier1Pct <= 25 && (
        <p
          data-testid="low-quota-notice"
          className="flex items-center justify-center gap-1.5 text-center text-xs text-zinc-500 dark:text-zinc-400"
        >
          <QuotaRing percent={tier1Pct} size={14} strokeWidth={2.25} tone="primary" />
          <span>{tier1Pct}% priority quota left in this 3-hour window.</span>
        </p>
      )}
    </div>
  );
}

export function Composer({
  input,
  onInputChange,
  onSend,
  onStop,
  isStreaming,
  verified,
  quota,
  selectedModel,
  fallbackModel,
  webSearchEnabled,
  webSearchActive,
  onToggleWebSearch,
  imageUploadEnabled,
  attachedImagePreview,
  onAttachImage,
  onRemoveImage,
  imageGenEnabled,
  imageGenMode,
  onToggleImageGenMode,
  statusNotice,
}: ComposerProps) {
  const fileRef = useRef<HTMLInputElement>(null);

  const isExhausted = quota.tier === 'exhausted';
  const isFallback = quota.tier === 'fallback';
  const canUseStandardFeatures = quota.tier === 'standard';
  const supportsVision = selectedModel?.supports_vision ?? false;

  const resetHint = (() => {
    if (!quota.reset_at) {
      return '';
    }
    const d = new Date(quota.reset_at);
    return Number.isNaN(d.getTime())
      ? ''
      : ` (resets at ${d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })})`;
  })();

  const webSearchDisabledReason = !canUseStandardFeatures
    ? `Web search is paused in fast mode${resetHint}.`
    : quota.web_search_remaining <= 0
      ? `Web search guest limit reached for this 3-hour window${resetHint}.`
      : null;

  const uploadDisabledReason = !canUseStandardFeatures
    ? `Image upload is paused in fast mode${resetHint}.`
    : quota.image_upload_remaining <= 0
      ? `Image upload guest limit reached for this 3-hour window${resetHint}.`
      : null;

  const imageGenDisabledReason = !canUseStandardFeatures
    ? `Image generation is paused in fast mode${resetHint}.`
    : quota.image_gen_remaining <= 0
      ? `Image generation guest limit reached for this 3-hour window${resetHint}.`
      : null;

  const canSend = !isExhausted && verified && input.trim().length > 0;

  const handleFileChange = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.currentTarget.files?.[0];
    if (file) {
      onAttachImage(file);
    }
    e.currentTarget.value = '';
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey && canSend && !isStreaming) {
      e.preventDefault();
      onSend();
    }
  };

  const placeholder = isExhausted
    ? 'Usage limit reached for this 3-hour window'
    : !verified
      ? 'Complete the verification check above to start chatting'
      : imageGenMode && imageGenEnabled
        ? 'Describe the image to generate...'
        : isFallback
          ? `Continue in ${fallbackModel.id} (fast mode)...`
          : 'Message Atlas AI...';

  return (
    <div className="border-t border-zinc-200 bg-white/80 backdrop-blur dark:border-zinc-800 dark:bg-zinc-950/80">
      <div className="safe-bottom-bar mx-auto max-w-3xl space-y-2 pt-2.5 sm:pt-3">
        <Banners quota={quota} fallbackModel={fallbackModel} statusNotice={statusNotice} />

        <div className="rounded-2xl border border-zinc-200 bg-white shadow-sm transition focus-within:border-violet-400 focus-within:ring-2 focus-within:ring-violet-500/40 dark:border-zinc-800 dark:bg-zinc-900 dark:focus-within:border-violet-600">
          {attachedImagePreview !== null && (
            <div className="flex items-center gap-2 px-3 pt-3">
              <div className="relative">
                <img
                  src={attachedImagePreview}
                  alt="Attached preview"
                  className="h-16 w-16 rounded-lg border border-zinc-200 object-cover dark:border-zinc-700"
                />
                <button
                  type="button"
                  onClick={onRemoveImage}
                  aria-label="Remove attached image"
                  className="touch-hit-extend absolute -top-2 -right-2 flex h-6 w-6 items-center justify-center rounded-full bg-zinc-800 text-white shadow hover:bg-zinc-700"
                >
                  <X aria-hidden="true" className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          )}

          <textarea
            value={input}
            onChange={(e) => onInputChange(e.currentTarget.value)}
            onKeyDown={handleKeyDown}
            placeholder={placeholder}
            disabled={isExhausted || !verified}
            rows={input.length > 200 ? 4 : 2}
            className="max-h-40 w-full resize-none bg-transparent px-3.5 pt-3 pb-1 text-base text-zinc-900 placeholder:text-zinc-400 focus:outline-none disabled:cursor-not-allowed sm:px-4 sm:text-sm dark:text-zinc-100 dark:placeholder:text-zinc-500"
          />

          <div className="flex flex-wrap items-center justify-between gap-2 px-2 pb-2">
            <div className="flex flex-wrap items-center gap-1">
              {webSearchEnabled && (
                <button
                  type="button"
                  data-testid="web-search-toggle"
                  data-active={webSearchActive}
                  onClick={onToggleWebSearch}
                  disabled={webSearchDisabledReason !== null}
                  title={webSearchDisabledReason ?? 'Toggle web search'}
                  aria-label="Toggle web search"
                  aria-pressed={webSearchActive}
                  className="flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs text-zinc-600 transition-colors hover:bg-zinc-100 disabled:cursor-not-allowed disabled:opacity-40 data-[active=true]:bg-violet-100 data-[active=true]:text-violet-700 dark:text-zinc-300 dark:hover:bg-zinc-800 dark:data-[active=true]:bg-violet-900/40 dark:data-[active=true]:text-violet-300"
                >
                  <Globe aria-hidden="true" className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
                  <span className="hidden sm:inline">Web</span>
                </button>
              )}

              {imageUploadEnabled && supportsVision && (
                <button
                  type="button"
                  data-testid="image-upload-button"
                  onClick={() => fileRef.current?.click()}
                  disabled={uploadDisabledReason !== null}
                  title={
                    uploadDisabledReason ??
                    'Attach image (JPEG, PNG, WebP up to 20 MB, auto-resized)'
                  }
                  aria-label="Attach image"
                  className="flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs text-zinc-600 transition-colors hover:bg-zinc-100 disabled:cursor-not-allowed disabled:opacity-40 dark:text-zinc-300 dark:hover:bg-zinc-800"
                >
                  <ImagePlus aria-hidden="true" className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
                  <span className="hidden sm:inline">Image</span>
                </button>
              )}

              {imageGenEnabled && (
                <button
                  type="button"
                  data-testid="image-gen-toggle"
                  data-active={imageGenMode}
                  onClick={onToggleImageGenMode}
                  disabled={imageGenDisabledReason !== null}
                  title={imageGenDisabledReason ?? 'Generate image'}
                  aria-label="Toggle image generation"
                  aria-pressed={imageGenMode}
                  className="flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs text-zinc-600 transition-colors hover:bg-zinc-100 disabled:cursor-not-allowed disabled:opacity-40 data-[active=true]:bg-violet-100 data-[active=true]:text-violet-700 dark:text-zinc-300 dark:hover:bg-zinc-800 dark:data-[active=true]:bg-violet-900/40 dark:data-[active=true]:text-violet-300"
                >
                  <Wand2 aria-hidden="true" className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
                  <span className="hidden sm:inline">Generate</span>
                </button>
              )}
            </div>

            <div className="flex items-center gap-2">
              {isStreaming ? (
                <button
                  type="button"
                  onClick={onStop}
                  aria-label="Stop generating"
                  className="flex items-center gap-1.5 rounded-lg bg-zinc-900 px-3 py-1.5 text-sm text-white transition-opacity hover:opacity-90 dark:bg-zinc-100 dark:text-zinc-900"
                >
                  <Square aria-hidden="true" className="h-3.5 w-3.5 fill-current" />
                  <span>Stop</span>
                </button>
              ) : (
                <button
                  type="button"
                  onClick={onSend}
                  disabled={!canSend}
                  aria-label="Send message"
                  className="flex h-9 w-9 items-center justify-center rounded-lg bg-violet-600 text-white transition-colors hover:bg-violet-700 disabled:cursor-not-allowed disabled:bg-zinc-200 disabled:text-zinc-400 sm:h-8 sm:w-8 dark:bg-violet-500 dark:hover:bg-violet-400 dark:disabled:bg-zinc-800 dark:disabled:text-zinc-600"
                >
                  <Send aria-hidden="true" className="h-4 w-4" />
                </button>
              )}
            </div>
          </div>

          <input
            ref={fileRef}
            type="file"
            accept="image/jpeg,image/png,image/webp"
            className="hidden"
            onChange={handleFileChange}
          />
        </div>

        <footer className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
          <p className="min-w-0 flex-1 text-[11px] leading-snug text-zinc-400 dark:text-zinc-500">
            Built on{' '}
            <a
              href="https://nal.jaewook.dev"
              className="text-zinc-500 hover:text-zinc-700 hover:underline dark:text-zinc-400 dark:hover:text-zinc-300"
            >
              NAL
            </a>{' '}
            · Chats are not saved ·{' '}
            <a
              href="/oauth/oidc/login"
              data-testid="sign-in-link"
              className="text-zinc-400 underline decoration-zinc-300 underline-offset-2 hover:text-zinc-600 dark:text-zinc-500 dark:decoration-zinc-700 dark:hover:text-zinc-300"
            >
              Sign in
            </a>
          </p>
          <QuotaPill quota={quota} imageGenEnabled={imageGenEnabled} />
        </footer>
      </div>
    </div>
  );
}
