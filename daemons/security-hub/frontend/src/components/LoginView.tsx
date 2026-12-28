import type React from 'react';
import { Button, KeyIcon, LockIcon } from './ui';

interface LoginViewProps {
  onPasskeyLogin: () => void;
}

/**
 * Renders the offline-resilient OIDC and Passkey authentication view.
 */
export const LoginView: React.FC<LoginViewProps> = ({ onPasskeyLogin }) => {
  return (
    <div
      id="view-login"
      className="bg-slate-800 border border-slate-700 rounded-xl p-5 max-w-[460px] mx-auto my-12 text-center"
    >
      <div className="inline-block mb-3 bg-gradient-to-br from-sky-400 to-indigo-400 text-surface-header px-2 py-1 rounded-md text-xs font-extrabold">
        NAL SECURITY
      </div>
      <h3 className="text-lg font-bold">NAL Security Hub</h3>
      <p className="text-slate-400 text-[13px] mb-5">Administrators only</p>

      <a
        href="/api/auth/oidc/login"
        className="btn btn-primary inline-flex items-center justify-center gap-2 w-full py-2.75 no-underline mb-3"
      >
        <LockIcon size={15} />
        <span>Sign in with NAL</span>
      </a>

      <div className="my-3.5 text-slate-400 text-xs">— OR EMERGENCY / OFFLINE ACCESS —</div>

      <Button
        variant="ghost"
        className="w-full py-2.75 text-slate-50 inline-flex items-center justify-center gap-2"
        onClick={onPasskeyLogin}
      >
        <KeyIcon size={15} />
        <span>Sign in with passkey</span>
      </Button>

      <p className="text-xs text-slate-400 mt-4 bg-slate-900 p-2.5 rounded-lg">
        Passkeys work even when SSO is unavailable.
      </p>
    </div>
  );
};
