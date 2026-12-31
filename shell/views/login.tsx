// First-run setup and sign-in. Rendered by shell/login.ts when /v1/boot says 401.
import { useEffect, useRef, useState } from "preact/hooks";
import { BrandMark, Button, Icon, Input } from "@nebula/ui";
import { ApiError, describeError, type Api } from "./api";
import { heldBackText } from "../../extensions/_shared/src/plain";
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

/** A server refusal as a sentence: capital letter and a full stop ("invalid username or password" becomes "Invalid username or password."). */
/** The text under a failed sign-in (or setup): a held back attempt is one shared sentence with the time to wait (X25.p22-2), anything else the server's own words as a sentence. */
export function signInError(x: unknown, username = ""): string {
  if (x instanceof ApiError && x.status === 429 && (x.code === "locked" || x.code === "rate_limited")) {
    // the time is said once (X25.p23-6): the server's hint repeats it and prints a placeholder, so the way out is written here with the name from the form
    return heldBackText(x.code === "locked" ? "locked" : "rate", x.wait) + (x.code === "locked" ? " If you cannot wait, ask an administrator to unlock the account." + (/^[\w.@-]{1,64}$/.test(username) ? ` If you are the only administrator, run "nebula auth unlock ${username}" on the server.` : "") : "");
  }
  return sentence(describeError(x));
}
export function sentence(t: string): string {
  const s = t.trim();
  return s ? s[0].toUpperCase() + s.slice(1) + (/[.!?]$/.test(s) ? "" : ".") : s;
}

export function oidcUrl(base: string, returnTo: string): string {
  const safe = returnTo.startsWith("/") && !returnTo.startsWith("//") ? returnTo : base + "/";
  return `${base}/auth/oidc/login?return_to=${encodeURIComponent(safe)}`;
}

/** A password field with a show/hide toggle (a button, not a checkbox, so it reads as "reveal" and keeps focus in the field). */
function PasswordField(p: { label: string; value: string; onInput(e: Event): void; error?: string; hint?: string; autocomplete: string; autoFocus?: boolean; inputRef?: { current: HTMLInputElement | null } }) {
  const [show, setShow] = useState(false);
  return (
    <div class="nbv-pw">
      <Input label={p.label} type={show ? "text" : "password"} autocomplete={p.autocomplete} autoFocus={p.autoFocus} value={p.value} onInput={p.onInput} error={p.error} hint={p.hint} required spellcheck={false} autocapitalize="off" />
      <button type="button" class="nbv-pw-toggle" aria-pressed={show} aria-label={show ? "Hide characters" : "Show characters"} title={show ? "Hide characters" : "Show characters"} onClick={() => setShow(!show)}><svg class="nb-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">{show ? <path d="M3 3l18 18M10.6 6.2A9.9 9.9 0 0 1 12 6c5 0 8.5 3.5 10 6-.6 1-1.5 2.2-2.8 3.3M6.7 7.7C4.6 9 3.1 10.8 2 12c1.5 2.5 5 6 10 6 1.6 0 3-.4 4.3-1M9.9 9.9a3 3 0 0 0 4.2 4.2" /> : <><path d="M2 12c1.5-2.5 5-6 10-6s8.5 3.5 10 6c-1.5 2.5-5 6-10 6S3.5 14.5 2 12z" /><circle cx="12" cy="12" r="3" /></>}</svg></button>
    </div>
  );
}
const focusFirstInvalid = (form: HTMLFormElement | null) => queueMicrotask(() => form?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus());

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
    if (Object.keys(v).length) { focusFirstInvalid((e.currentTarget as HTMLFormElement)); return; }
    setBusy(true); setErr(undefined);
    try {
      await p.api.request("POST", "/auth/setup", { body: { token: f.token.trim(), username: f.username.trim(), password: f.password } });
      await p.api.request("POST", "/auth/login", { body: { username: f.username.trim(), password: f.password } });
      p.onDone();
    } catch (x) { setErr(signInError(x)); setBusy(false); }
  };
  return (
    <form onSubmit={submit} aria-labelledby="nbv-t" noValidate>
      <Input label="Setup token" autoFocus type="password" autocomplete="off" spellcheck={false} value={f.token} onInput={on("token")} error={errs.token} required />
      <Input label="Username" autocomplete="username" value={f.username} onInput={on("username")} error={errs.username} required />
      <PasswordField label="Password" autocomplete="new-password" value={f.password} onInput={on("password")} error={errs.password} hint={`At least ${MIN_PASSWORD} characters.`} />
      <PasswordField label="Confirm password" autocomplete="new-password" value={f.confirm} onInput={on("confirm")} error={errs.confirm} />
      {err && <Alert>{err}</Alert>}
      <Button type="submit" size="lg" block loading={busy}>{busy ? "Creating..." : "Create administrator"}</Button>
    </form>
  );
}

function SignIn(p: { api: Api; base: string; status: AuthStatus; expired: boolean; signedOut?: boolean; onDone(): void }) {
  const [f, setF] = useState({ username: "", password: "" });
  const [fe, setFe] = useState<{ username?: string; password?: string }>({});
  const [err, setErr] = useState<string>();
  const [busy, setBusy] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const [retry, setRetry] = useState(0);
  // after a failed attempt the cursor goes back into the emptied password field; done after the render so the field is the live one (P10-17)
  useEffect(() => { if (retry) form.current?.querySelector<HTMLElement>("input[autocomplete=current-password]")?.focus(); }, [retry]);
  const submit = async (e: Event) => {
    e.preventDefault();
    const v = { username: f.username.trim() ? undefined : "Enter your username.", password: f.password ? undefined : "Enter your password." };
    setFe(v);
    if (v.username || v.password) { setErr(undefined); focusFirstInvalid(e.currentTarget as HTMLFormElement); return; }
    setBusy(true); setErr(undefined);
    try { await p.api.request("POST", "/auth/login", { body: { username: f.username.trim(), password: f.password } }); p.onDone(); }
    catch (x) { setErr(signInError(x, f.username.trim())); setBusy(false); setF((c) => ({ ...c, password: "" })); setRetry((n) => n + 1); } // a failed attempt clears the password and puts the cursor back in it
  };
  return (
    <div class="nbv-auth-body">
      {p.signedOut && !p.expired && <Alert tone="info"><span data-testid="signed-out">You have been signed out.</span></Alert>}
      {p.expired && <Alert tone="info">Your session expired. Sign in again to continue.</Alert>}
      {p.status.localLogin && (
        <form ref={form} onSubmit={submit} aria-labelledby="nbv-t" noValidate>
          <Input label="Username" autocomplete="username" autoFocus spellcheck={false} autocapitalize="off" value={f.username} error={fe.username} onInput={(e) => { setF({ ...f, username: (e.target as HTMLInputElement).value }); if (fe.username) setFe({ ...fe, username: undefined }); }} required />
          <PasswordField label="Password" autocomplete="current-password" value={f.password} error={fe.password} onInput={(e) => { setF({ ...f, password: (e.target as HTMLInputElement).value }); if (fe.password) setFe({ ...fe, password: undefined }); }} />
          {err && <Alert>{err}</Alert>}
          <Button type="submit" size="lg" block loading={busy}>{busy ? "Signing in..." : "Sign in"}</Button>
        </form>
      )}
      {p.status.localLogin && p.status.oidc && <div class="nbv-divider" role="separator"><span>or</span></div>}
      {p.status.oidc && (
        <a class="nb-btn nb-btn-outline nb-btn-lg nb-btn-block" href={oidcUrl(p.base, location.pathname + location.search)}>Continue with single sign-on</a>
      )}
      {!p.status.localLogin && !p.status.oidc && <Alert>No sign-in method is enabled. Ask your administrator.</Alert>}
    </div>
  );
}

export function LoginApp(p: { api: Api; base: string; expired: boolean; signedOut?: boolean; done(): void }) {
  const st = useAsync(() => p.api.get<AuthStatus>("/auth/status"), []);
  const [justSetup, setJustSetup] = useState(false);
  const status = st.data;
  const ver = useAsync(() => p.api.get<{ version?: string }>("/healthz").catch(() => ({} as { version?: string })), []);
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
          : st.error ? <Alert>Sign-in is not available on this server. Contact your administrator.<details class="nb-errdetails"><summary style="min-height:40px;display:flex;align-items:center;cursor:pointer">Details</summary><pre>{String(st.error)}</pre></details></Alert>
          : setup ? <Setup api={p.api} onDone={() => { setJustSetup(true); p.done(); }} />
          : <SignIn api={p.api} base={p.base} status={status!} expired={p.expired} signedOut={p.signedOut} onDone={p.done} />}
      </div>
      <footer class="nbv-auth-foot"><a class="nb-link-quiet" href={`${p.base}/openapi.json`} target="_blank" rel="noopener">Nebula{ver.data?.version ? ` v${ver.data.version.replace(/^v/, "")}` : ""}</a><span aria-hidden="true">·</span><a class="nb-link-quiet" href={`${p.base}/llms.txt`} target="_blank" rel="noopener">API docs</a></footer>
    </main>
  );
}
