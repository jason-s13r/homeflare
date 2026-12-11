package pool

// secretsStoreModule is the Secrets Store binding for pool Workers, an
// extension module of the base config that each binding wraps:
// `await env.SECRET.get()` is the secret's value now, read from the
// platform (which holds it sealed) with the app's token, so a changed
// secret needs no redeploy, as on Cloudflare. The platform answers only a
// Worker that binds that store and secret.
const secretsStoreModule = "homeflare-internal:secrets-store"

const secretsStoreJS = `// Written by the Homeflare platform.
export default function makeBinding({ binding, platform, url, token }) {
  return {
    async get() {
      const response = await platform.fetch(url, { headers: { authorization: "Bearer " + token } });
      if (response.ok) return await response.text();
      const why = (await response.text()).trim();
      throw new Error(binding + ".get(): " + (why || "the Secrets Store answered " + response.status));
    },
  };
}
`

// SecretRef is a Secrets Store binding: a store's secret by name.
type SecretRef struct{ Binding, StoreID, Name string }
