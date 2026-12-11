package pool

// sendEmailModule is the send_email binding for pool Workers, an extension
// module of the base config that each binding wraps: Cloudflare's Email
// Sending API, `await env.EMAIL.send({ from, to, subject, html, text, ... })`
// -> `{ messageId }`. It checks the message and the binding's address
// restrictions, then posts the message in the REST API's shape to Homeflare's
// email relay with the app's token, as celld's binding does, so a Worker sees
// the same result and errors on either runtime.
const sendEmailModule = "homeflare-internal:send-email"

const sendEmailJS = `// Written by the Homeflare platform.
const CODES = {
  10001: "E_VALIDATION_ERROR", 10202: "E_VALIDATION_ERROR", 10200: "E_CONTENT_TOO_LARGE",
  10201: "E_VALIDATION_ERROR", 10004: "E_RATE_LIMIT_EXCEEDED", 10203: "E_EMAIL_SENDING_NOT_READY",
  10207: "E_ACCOUNT_SUSPENDED", 10105: "E_EMAIL_SENDING_NOT_READY", 10002: "E_INTERNAL_SERVER_ERROR",
};
const fail = (code, message) => Object.assign(new Error(message), { code });
const address = (binding, field, value) => {
  if (typeof value === "string" && value !== "") return value;
  if (value && typeof value === "object" && typeof value.email === "string" && typeof value.name === "string") {
    return { address: value.email, name: value.name };
  }
  throw new TypeError(binding + ".send(): " + field + " must be an address string or { email, name }");
};
const addresses = (binding, field, value) =>
  value === undefined ? [] : (Array.isArray(value) ? value : [value]).map((v) => address(binding, field, v));
const bare = (a) => (typeof a === "string" ? a : a.address).replace(/^.*<([^>]+)>\s*$/, "$1").trim().toLowerCase();
const base64 = (content) => {
  if (typeof content === "string") return content;
  const bytes = content instanceof ArrayBuffer ? new Uint8Array(content) : new Uint8Array(content.buffer, content.byteOffset, content.byteLength);
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
};
export default function makeBinding({ binding, config, relay, url, token }) {
  return {
    async send(message) {
      if (!message || typeof message !== "object" || "raw" in message) {
        throw new TypeError(binding + ".send() takes an Email Sending message ({ from, to, subject, ... }); Homeflare has no raw EmailMessage");
      }
      if (message.from === undefined) throw new TypeError(binding + ".send(): from is required");
      if (typeof message.subject !== "string") throw new TypeError(binding + ".send(): subject is required");
      const from = address(binding, "from", message.from);
      const to = addresses(binding, "to", message.to), cc = addresses(binding, "cc", message.cc), bcc = addresses(binding, "bcc", message.bcc);
      const recipients = [...to, ...cc, ...bcc];
      if (recipients.length === 0) throw new TypeError(binding + ".send(): give at least one of to, cc or bcc");
      if (recipients.length > 50) throw fail("E_TOO_MANY_RECIPIENTS", binding + ": at most 50 recipients");
      const attachments = message.attachments ?? [];
      if (!Array.isArray(attachments)) throw new TypeError(binding + ".send(): attachments must be an array");
      if (attachments.length > 32) throw fail("E_TOO_MANY_ATTACHMENTS", binding + ": at most 32 attachments");
      const senders = config.allowed_sender_addresses;
      if (Array.isArray(senders) && !senders.map((a) => a.toLowerCase()).includes(bare(from))) {
        throw fail("E_SENDER_NOT_VERIFIED", binding + ": " + bare(from) + " isn't one of this binding's allowed senders");
      }
      const allowed = config.destination_address != null ? [config.destination_address] : config.allowed_destination_addresses;
      if (Array.isArray(allowed)) {
        const list = allowed.map((a) => a.toLowerCase());
        const refused = recipients.map(bare).find((a) => !list.includes(a));
        if (refused) throw fail("E_RECIPIENT_NOT_ALLOWED", binding + ": " + refused + " isn't an allowed destination for this binding");
      }
      const body = { from, subject: message.subject };
      if (to.length) body.to = to;
      if (cc.length) body.cc = cc;
      if (bcc.length) body.bcc = bcc;
      if (message.replyTo !== undefined) body.reply_to = address(binding, "replyTo", message.replyTo);
      if (message.html !== undefined) body.html = String(message.html);
      if (message.text !== undefined) body.text = String(message.text);
      if (message.headers !== undefined) body.headers = message.headers;
      if (attachments.length) {
        body.attachments = attachments.map((a) => {
          const out = { content: base64(a.content), filename: a.filename, type: a.type, disposition: a.disposition ?? "attachment" };
          if (a.contentId !== undefined) out.content_id = a.contentId;
          return out;
        });
      }
      let response;
      try {
        response = await relay.fetch(url + "/send", {
          method: "POST",
          headers: { "content-type": "application/json", authorization: "Bearer " + token },
          body: JSON.stringify(body),
        });
      } catch (error) {
        throw fail("E_INTERNAL_SERVER_ERROR", binding + ": Homeflare's email relay can't be reached (" + (error?.message ?? error) + ")");
      }
      let answer = null;
      try { answer = await response.json(); } catch {}
      if (!response.ok || !answer?.success) {
        const first = answer?.errors?.[0];
        const code = (typeof first?.code === "string" && first.code.startsWith("E_") && first.code)
          || CODES[first?.code] || (response.status === 429 ? "E_RATE_LIMIT_EXCEEDED" : "E_DELIVERY_FAILED");
        throw fail(code, binding + ": " + (first?.message ?? "email relay answered " + response.status));
      }
      const result = answer.result ?? {};
      return { ...result, messageId: result.message_id };
    },
  };
}
`
