// Entry loaded by boot.js when /v1/boot answers 401: renders first-run setup or sign-in, then reloads into the app.
import "./kit/private"; // first: seals the shell's private Preact
import { h } from "preact";
import { createApi } from "./views/api";
import { LoginApp } from "./views/login";
import { mountView } from "./views/mountview";

const G = (window as unknown as { __NEBULA__: { base: string } }).__NEBULA__;
const root = document.getElementById("nb-root")!;
root.textContent = "";
const host = document.createElement("div");
root.append(host);
const shadow = host.attachShadow({ mode: "closed" });
let expired = false; let signedOut = false;
try { expired = sessionStorage.getItem("nebula.expired") === "1"; sessionStorage.removeItem("nebula.expired"); signedOut = sessionStorage.getItem("nebula.signedout") === "1"; sessionStorage.removeItem("nebula.signedout"); } catch { /* storage blocked */ }
const api = createApi({ base: G.base, headers: () => ({}) });
mountView(shadow, h(LoginApp, { api, base: G.base, expired, signedOut, done: () => location.reload() }));
document.documentElement.dataset.login = "1";
