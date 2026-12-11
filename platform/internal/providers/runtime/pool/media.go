package pool

// mediaModule is the media binding for pool Workers, an extension module of
// the base config that each binding wraps: Cloudflare's Media
// Transformations, `env.MEDIA.input(stream).transform(t).output(o)`, done by
// Homeflare's media service (homeflare-media). As celld's binding does, it
// sends the input and both option objects in one POST to /transform; the
// service validates them, so its answers and error codes are the one source
// of truth. A result makes its request once, when first read.
const mediaModule = "homeflare-internal:media"

const mediaJS = `// Written by the Homeflare platform.
class MediaError extends Error {
  constructor(code, message) { super(message); this.name = "MediaError"; this.code = code; }
}
const inputBody = (binding, media) => {
  if (media instanceof ReadableStream || media instanceof ArrayBuffer || ArrayBuffer.isView(media) || media instanceof Blob) return media;
  throw new TypeError(binding + ".input() takes a ReadableStream of the media's bytes");
};
const result = (binding, service, body, transform, output) => {
  let answer = null;
  const request = () => answer ??= (async () => {
    // Read into bytes first: an R2 object's body belongs to the binding that
    // made it. Inputs are at most Cloudflare's 100 MB.
    const bytes = body instanceof ReadableStream ? await new Response(body).arrayBuffer() : body;
    let response;
    try {
      response = await service.fetch("http://media/transform", {
        method: "POST",
        headers: { "content-type": "application/octet-stream", "x-media-transform": JSON.stringify({ transform, output }) },
        body: bytes,
      });
    } catch (error) {
      throw new MediaError(9502, binding + ": Homeflare's media service can't be reached (" + (error?.message ?? error) + ")");
    }
    if (!response.ok) {
      let code = 9500, message = "media service answered " + response.status;
      try {
        const e = await response.json();
        if (Number.isInteger(e.code)) code = e.code;
        if (typeof e.message === "string") message = e.message;
      } catch {}
      throw new MediaError(code, binding + ": " + message);
    }
    return response;
  })();
  return {
    async media() { return (await request()).body; },
    async contentType() { return (await request()).headers.get("content-type") ?? "application/octet-stream"; },
    async response() {
      const r = await request();
      return new Response(r.body, { headers: { "content-type": r.headers.get("content-type") ?? "application/octet-stream" } });
    },
  };
};
export default function makeBinding({ binding, service }) {
  return {
    input(media) {
      const body = inputBody(binding, media);
      let used = false;
      const once = () => {
        if (used) throw new TypeError(binding + ": an input can be transformed once");
        used = true;
      };
      return {
        transform(transform = {}) {
          return { output(output = {}) { once(); return result(binding, service, body, transform, output); } };
        },
        output(output = {}) { once(); return result(binding, service, body, {}, output); },
      };
    },
  };
}
`
