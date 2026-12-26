// First-run setup and sign-in. Rendered by shell/login.ts when /v1/boot says 401.
import { useState } from "preact/hooks";
import { BrandMark, Button, Icon, Input } from "@nebula/ui";
import { describeError, type Api } from "./api";
import { Alert, Loading, useAsync } from "./kit";

export interface AuthStatus { setupRequired: boolean; localLogin: boolean; oidc: boolean }
export const MIN_PASSWORD = 12; // mirrors the server's rule so the form can say so before a round trip

/** Client-side checks that save a round trip. The server stays the authority. */
export function validateSetup(f: { token: string; username: string; password: string; confirm: string }): Record<string, string> {
  const e: Record<string, string> = {};
  if (!f.token.trim()) e.token = "Enter the setup token printed by the server.";
  if (!f.username.trim()) e.username = "Choose a username.";
  if (f.password.length < MIN_PASSWORD) e.password = `Use at least ${MIN_PASSWORD} characters.`;
  if (f.confirm !== f.password) e.confirm = "The passwords do not match.";
  return e;
}

export function oidcUrl(base: string, returnTo: string): string {
  const safe = returnTo.startsWith("/") && !returnTo.startsWith("//") ? returnTo : base + "/";
  return `${base}/auth/oidc/login?return_to=${encodeURIComponent(safe)}`;
}

function Setup(p: { api: Api; onDone(): void }) {
  const [f, setF] = useState({ token: "", username: "", password: "", confirm: "" });
  const [errs, setErrs] = useState<Record<string, string>>({});
  const [err, setErr] = useState<string>();
  const [busy, setBusy] = useState(false);
  const on = (k: keyof typeof f) => (e: Event) => setF({ ...f, [k]: (e.target as HTMLInputElement).value });
  const submit = async (e: Event) => {
    e.preventDefault();
    const v = validateSetup(f);
    setErrs(v);
    if (Object.keys(v).length) return;
    setBusy(true); setErr(undefined);
    try {
      await p.api.request("POST", "/auth/setup", { body: { token: f.token.trim(), username: f.username.trim(), password: f.password } });
      await p.api.request("POST", "/auth/login", { body: { username: f.username.trim(), password: f.password } });
      p.onDone();
    } catch (x) { setErr(describeError(x)); setBusy(false); }
  };
  return (
    <form onSubmit={submit} aria-labelledby="nbv-t" noValidate>
      <Input label="Setup token" type="password" autocomplete="off" value={f.token} onInput={on("token")} error={errs.token} required />
      <Input label="Username" autocomplete="username" value={f.username} onInput={on("username")} error={errs.username} required />
      <Input label="Password" type="password" autocomplete="new-password" value={f.password} onInput={on("password")} error={errs.password} hint={`At least ${MIN_PASSWORD} characters.`} required />
      <Input label="Confirm password" type="password" autocomplete="new-password" value={f.confirm} onInput={on("confirm")} error={errs.confirm} required />
      {err && <Alert>{err}</Alert>}
      <Button type="submit" size="lg" block loading={busy}>{busy ? "Creating..." : "Create administrator"}</Button>
    </form>
  );
}

function SignIn(p: { api: Api; base: string; status: AuthStatus; expired: boolean; onDone(): void }) {
  const [f, setF] = useState({ username: "", password: "" });
  const [err, setErr] = useState<string>();
  const [busy, setBusy] = useState(false);
  const submit = async (e: Event) => {
    e.preventDefault();
    if (!f.username.trim() || !f.password) { setErr("Enter your username and password."); return; }
    setBusy(true); setErr(undefined);
    try { await p.api.request("POST", "/auth/login", { body: { username: f.username.trim(), password: f.password } }); p.onDone(); }
    catch (x) { setErr(describeError(x)); setBusy(false); }
  };
  return (
    <div style="display:grid;gap:14px">
      {p.expired && <Alert tone="info">Your session expired. Sign in again to continue.</Alert>}
      {p.status.localLogin && (
        <form onSubmit={submit} aria-labelledby="nbv-t" noValidate>
          <Input label="Username" autocomplete="username" autoFocus value={f.username} onInput={(e) => setF({ ...f, username: (e.target as HTMLInputElement).value })} required />
          <Input label="Password" type="password" autocomplete="current-password" value={f.password} onInput={(e) => setF({ ...f, password: (e.target as HTMLInputElement).value })} required />
          {err && <Alert>{err}</Alert>}
          <Button type="submit" size="lg" block loading={busy}>{busy ? "Signing in..." : "Sign in"}</Button>
        </form>
      )}
      {p.status.localLogin && p.status.oidc && <div class="nbv-divider" role="separator"><span>or</span></div>}
      {p.status.oidc && (
        <a class="nb-btn nb-btn-outline nb-btn-lg nb-btn-block" href={oidcUrl(p.base, location.pathname + location.search)}><Icon name="key" size={16} />Sign in with single sign-on</a>
      )}
      {!p.status.localLogin && !p.status.oidc && <Alert>No sign-in method is enabled. Ask your administrator.</Alert>}
    </div>
  );
}

export function LoginApp(p: { api: Api; base: string; expired: boolean; done(): void }) {
  const st = useAsync(() => p.api.get<AuthStatus>("/auth/status"), []);
  const [justSetup, setJustSetup] = useState(false);
  const status = st.data;
  const setup = !!status?.setupRequired && !justSetup;
  return (
    <main class="nbv-auth" data-view="login">
      <div class="nbv-auth-card">
        <div class="nbv-auth-brand">
          <BrandMark size={44} />
          <h1 id="nbv-t" class="nbv-auth-title">{setup ? "Set up Nebula" : "Sign in to Nebula"}</h1>
          <p class="nbv-auth-sub">{setup ? "No users exist yet. Create the first administrator with the one-time token printed on the server's standard output." : "Welcome back. Use your account to continue."}</p>
        </div>
        {st.loading && !status ? <Loading rows={3} />
          : st.error ? <Alert>Sign-in is not available here. {st.error}</Alert>
          : setup ? <Setup api={p.api} onDone={() => { setJustSetup(true); p.done(); }} />
          : <SignIn api={p.api} base={p.base} status={status!} expired={p.expired} onDone={p.done} />}
      </div>
    </main>
  );
}
