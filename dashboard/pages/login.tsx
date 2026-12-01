import { useState, type FormEvent } from "react";
import { Banner, Button, Input } from "@cloudflare/kumo";
import { api } from "../api";
import { AuthLayout } from "./auth-layout";

export function LoginPage({ onDone }: { onDone: () => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(undefined);
    setBusy(true);
    try {
      await api.login(username, password);
      onDone();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthLayout title="Sign in" description="Sign in to manage this Homeflare.">
      <form onSubmit={submit} className="flex flex-col gap-4">
        {error && <Banner variant="error">{error}</Banner>}
        <Input label="Username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required />
        <Input
          label="Password"
          type="password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          autoComplete="current-password"
          required
        />
        <Button type="submit" variant="primary" loading={busy}>
          Sign in
        </Button>
      </form>
    </AuthLayout>
  );
}
