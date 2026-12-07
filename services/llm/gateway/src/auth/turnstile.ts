export interface TurnstileVerifier {
  verify(token: string, remoteIp: string): Promise<void>;
}

export function createTurnstileVerifier(
  secret: string,
  verifyUrl = 'https://challenges.cloudflare.com/turnstile/v0/siteverify',
  fetchFn: typeof fetch = fetch
): TurnstileVerifier {
  return {
    async verify(token: string, remoteIp: string): Promise<void> {
      if (!token.trim()) {
        throw new Error('Turnstile token is empty');
      }

      const formData = new URLSearchParams();
      formData.append('secret', secret);
      formData.append('response', token.trim());
      formData.append('remoteip', remoteIp);

      const response = await fetchFn(verifyUrl, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/x-www-form-urlencoded',
        },
        body: formData.toString(),
        signal: AbortSignal.timeout(5000),
      });

      if (response.status !== 200) {
        throw new Error(`Turnstile verification failed with status ${response.status}`);
      }

      const json: unknown = await response.json();
      if (
        typeof json !== 'object' ||
        json === null ||
        (json as { success?: unknown }).success !== true
      ) {
        throw new Error('Turnstile verification rejected');
      }
    },
  };
}

export function createBypassTurnstileVerifier(): TurnstileVerifier {
  return {
    async verify(): Promise<void> {
      // Development-only bypass guarded at startup by APP_ENV === 'development'
    },
  };
}
