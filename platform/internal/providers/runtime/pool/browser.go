package pool

// browserModule is the browser binding for pool Workers, an extension
// module of the base config that each binding wraps: Cloudflare's Browser
// Rendering, which @cloudflare/puppeteer and @cloudflare/playwright reach
// with `binding.fetch("https://fake.host/v1/...")`, WebSockets included. It
// passes each request to homeflare-browser, naming the Worker, so sessions
// belong to the Worker that opened them.
const browserModule = "homeflare-internal:browser"

const browserJS = `// Written by the Homeflare platform.
export default function makeBinding({ app, service }) {
  return {
    fetch(input, init) {
      const request = new Request(input, init);
      const url = new URL(request.url);
      const headers = new Headers(request.headers);
      headers.set("x-homeflare-app", app);
      return service.fetch("http://homeflare-browser" + url.pathname + url.search, {
        method: request.method,
        headers,
        body: request.body,
      });
    },
  };
}
`
