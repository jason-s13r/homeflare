package pool

// aiModule is the ai binding for pool Workers, an extension module of the
// base config that each binding wraps: Workers AI's
// `await env.AI.run(model, inputs, options)`, run by the platform's AI
// gateway (package aigw) with the app's token. The gateway picks the
// provider and translates; results keep Workers AI's shapes: an object, a
// ReadableStream of server-sent events (stream: true) or of bytes (images).
const aiModule = "homeflare-internal:ai"

const aiJS = `// Written by the Homeflare platform.
class InferenceUpstreamError extends Error {
  constructor(message, code) { super(message); this.name = "InferenceUpstreamError"; if (code) this.code = code; }
}
// Bytes go as arrays of numbers, as Workers AI's schemas take them.
const replacer = (key, value) => {
  if (value instanceof ArrayBuffer) return Array.from(new Uint8Array(value));
  if (ArrayBuffer.isView(value)) return Array.from(new Uint8Array(value.buffer, value.byteOffset, value.byteLength));
  return value;
};
const failure = async (binding, response) => {
  let message = "Homeflare's AI gateway answered " + response.status, code;
  try {
    const text = await response.text();
    try {
      const e = JSON.parse(text);
      if (typeof e.message === "string") message = e.message;
      code = e.code;
    } catch { if (text.trim()) message = text.trim(); }
  } catch {}
  return new InferenceUpstreamError(binding + ": " + message, code);
};
export default function makeBinding({ binding, platform, url, token }) {
  const headers = { authorization: "Bearer " + token };
  return {
    async run(model, inputs = {}, options = {}) {
      if (typeof model !== "string" || model === "") throw new TypeError(binding + ".run(): the model must be a name");
      const response = await platform.fetch(url + "/run", {
        method: "POST",
        headers: { ...headers, "content-type": "application/json" },
        body: JSON.stringify({ model, inputs, options: { ...options, gateway: undefined } }, replacer),
      });
      if (options?.returnRawResponse) return response;
      if (!response.ok) throw await failure(binding, response);
      if ((response.headers.get("content-type") ?? "").startsWith("application/json")) return await response.json();
      return response.body;
    },
    async models() {
      const response = await platform.fetch(url + "/models", { headers });
      if (!response.ok) throw await failure(binding, response);
      return await response.json();
    },
    gateway(id) {
      const none = () => { throw new Error(binding + ".gateway(" + JSON.stringify(id) + "): AI Gateway isn't on Homeflare; the binding already runs through Homeflare's own gateway"); };
      return { getLog: none, getUrl: none, patchLog: none, run: none };
    },
  };
}
`
