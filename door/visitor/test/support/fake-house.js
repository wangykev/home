// A Durable Object namespace binding backed by the real House class and an
// in-memory storage that copies values in and out, like the real one does.
import { House } from '../../src/house.js';

export function makeHouseNamespace(env) {
  const data = new Map();
  let alarm = null;
  const storage = {
    data,
    async get(k) {
      return data.has(k) ? structuredClone(data.get(k)) : undefined;
    },
    async put(k, v) {
      data.set(k, structuredClone(v));
    },
    async delete(k) {
      for (const key of [].concat(k)) data.delete(key);
    },
    async list({ prefix = '' } = {}) {
      return new Map([...data].filter(([k]) => k.startsWith(prefix)).map(([k, v]) => [k, structuredClone(v)]));
    },
    async getAlarm() {
      return alarm;
    },
    async setAlarm(t) {
      alarm = t;
    },
  };
  const instance = new House({ storage }, env);

  // Cloudflare's input gates mean a call that only awaits its own storage
  // runs start to finish without another call interleaving. Emulate that by
  // running calls one at a time -- except the long-poll wait, which really
  // does let other calls in while it sleeps.
  let queue = Promise.resolve();
  const stub = new Proxy(instance, {
    get(target, prop) {
      const fn = target[prop];
      if (typeof fn !== 'function' || prop === 'waitForApproval') return fn?.bind?.(target) ?? fn;
      return (...args) => {
        const run = queue.then(() => fn.apply(target, args));
        queue = run.catch(() => {});
        return run;
      };
    },
  });
  return { instance, storage, idFromName: (n) => n, get: () => stub };
}
