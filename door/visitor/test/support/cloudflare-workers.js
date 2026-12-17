// Stand-in for the `cloudflare:workers` module when tests run in Node.
export class DurableObject {
  constructor(ctx, env) {
    this.ctx = ctx;
    this.env = env;
  }
}
