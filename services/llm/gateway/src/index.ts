import { SessionSigner } from './auth/session.js';
import { createBypassTurnstileVerifier, createTurnstileVerifier } from './auth/turnstile.js';
import { loadConfig } from './config/config.js';
import { createGatewayApp } from './proxy/router.js';
import { QuotaTracker } from './quota/tracker.js';
import { createSearXNGClient } from './search/searxng.js';

async function main(): Promise<void> {
  const configPath = process.env.GUEST_CONFIG_PATH ?? '/etc/llm-gateway/guest-config.yaml';
  const config = loadConfig(configPath);

  const signer = new SessionSigner(
    config.guestSessionSecret,
    config.policy.window_seconds,
    config.guestSessionTtlMinutes * 60
  );
  const turnstile = config.turnstileBypassDev
    ? createBypassTurnstileVerifier()
    : createTurnstileVerifier(config.turnstileSecretKey);
  const tracker = new QuotaTracker(config.policy);
  const searcher = createSearXNGClient(config.policy.web_search);

  const app = createGatewayApp({
    config,
    signer,
    turnstile,
    tracker,
    searcher,
  });

  const shutdown = async (): Promise<void> => {
    try {
      await app.close();
      process.exit(0);
    } catch (err) {
      app.log.error(err);
      process.exit(1);
    }
  };

  process.on('SIGINT', () => {
    void shutdown();
  });
  process.on('SIGTERM', () => {
    void shutdown();
  });

  try {
    await app.listen({ host: config.listenHost, port: config.listenPort });
  } catch (err) {
    app.log.error(err);
    process.exit(1);
  }
}

void main();
