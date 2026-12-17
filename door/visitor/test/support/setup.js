// Loaded with --import before the tests: points `cloudflare:workers` at the stub.
import { registerHooks } from 'node:module';

const stub = new URL('./cloudflare-workers.js', import.meta.url).href;
registerHooks({
  resolve(specifier, context, next) {
    if (specifier === 'cloudflare:workers') return { url: stub, shortCircuit: true };
    return next(specifier, context);
  },
});
