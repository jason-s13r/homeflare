import { useState, type FormEvent } from "react";
import { Banner, Button, ClipboardText, Input, SensitiveInput } from "@cloudflare/kumo";
import { api } from "../api";
import { AuthLayout } from "./auth-layout";

export function SetupPage({ onDone }: { onDone: () => void }) {
  const [setupToken, setSetupToken] = useState("");
  const [username, setUsername] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [adminToken, setAdminToken] = useState<string>();

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(undefined);
    if (password.length < 10) return setError("Use a password of at least 10 characters.");
    setBusy(true);
    try {
      const res = await api.setup({ setup_token: setupToken.trim(), username, email: email || undefined, password });
      setAdminToken(res.token.value);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  if (adminToken) {
    return (
      <AuthLayout title="You're set up" description="Homeflare created an admin API token for scripts and Wrangler.">
        <Banner variant="alert" className="mb-4">
          Copy it now: it won't be shown again. You can create more tokens later.
        </Banner>
        <ClipboardText text={adminToken} masked size="base" />
        <Button variant="primary" className="mt-6 w-full" onClick={onDone}>
          Go to the dashboard
        </Button>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title="Set up Homeflare"
      description={
        <>
          Create the first user. The one-time setup token is in the platform's log:{" "}
          <code className="font-mono text-xs">journalctl --user -u homeflare-platform | grep 'setup token'</code>
        </>
      }
    >
      <form onSubmit={submit} className="flex flex-col gap-4">
        {error && <Banner variant="error">{error}</Banner>}
        <SensitiveInput label="Setup token" value={setupToken} onChange={(e) => setSetupToken(e.target.value)} required />
        <Input label="Username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required />
        <Input label="Email (optional)" type="email" value={email} onChange={(e) => setEmail(e.target.value)} />
        <Input
          label="Password"
          type="password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          autoComplete="new-password"
          description="At least 10 characters."
          required
        />
        <Button type="submit" variant="primary" loading={busy}>
          Create user
        </Button>
      </form>
    </AuthLayout>
  );
}
