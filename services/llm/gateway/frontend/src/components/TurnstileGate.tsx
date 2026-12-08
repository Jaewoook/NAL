import { Turnstile, type TurnstileInstance } from '@marsidev/react-turnstile';
import { ShieldCheck } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

interface TurnstileGateProps {
  siteKey: string;
  bypassDev: boolean;
  onVerified: (token: string) => Promise<void> | void;
  errorMessage?: string | null;
}

export function TurnstileGate({
  siteKey,
  bypassDev,
  onVerified,
  errorMessage,
}: TurnstileGateProps) {
  const turnstileRef = useRef<TurnstileInstance | null>(null);
  const [widgetError, setWidgetError] = useState<string | null>(null);

  useEffect(() => {
    if (errorMessage) {
      turnstileRef.current?.reset();
    }
  }, [errorMessage]);

  const displayError = widgetError ?? errorMessage ?? null;

  return (
    <div
      data-testid="turnstile-gate"
      className="mx-3 my-3 flex max-w-md flex-col items-center gap-3 rounded-2xl border border-zinc-200 bg-white px-2.5 py-4 text-center shadow-sm sm:mx-auto sm:my-4 sm:p-5 dark:border-zinc-800 dark:bg-zinc-900"
    >
      <div className="flex items-center gap-2 text-sm font-medium text-zinc-800 dark:text-zinc-200">
        <ShieldCheck
          aria-hidden="true"
          className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400"
        />
        <span>Quick human check to start chatting</span>
      </div>
      {bypassDev ? (
        <button
          type="button"
          onClick={() => void onVerified('dev-bypass')}
          className="rounded-lg bg-zinc-900 px-4 py-2 text-sm font-medium text-white transition hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
        >
          Continue as Guest (Dev Mode)
        </button>
      ) : (
        <div className="flex w-full max-w-full justify-center overflow-x-auto">
          <Turnstile
            ref={turnstileRef}
            siteKey={siteKey}
            options={{ theme: 'auto' }}
            scriptOptions={{
              onError: () => setWidgetError('Failed to load verification script. Please reload.'),
            }}
            onSuccess={(token) => {
              setWidgetError(null);
              void onVerified(token);
            }}
            onExpire={() => {
              turnstileRef.current?.reset();
            }}
            onError={() => {
              setWidgetError('Verification challenge failed. Please retry.');
            }}
          />
        </div>
      )}
      {displayError ? (
        <p className="text-xs text-red-600 dark:text-red-400">{displayError}</p>
      ) : null}
    </div>
  );
}
