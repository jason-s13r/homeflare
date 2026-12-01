// Smoke test for a Homeflare runtime: echoes what the Worker sees.
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    return Response.json({
      message: env.GREETING,
      host: url.host,
      protocol: url.protocol,
      path: url.pathname,
    });
  },
};
