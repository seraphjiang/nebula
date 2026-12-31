// TEST FIXTURE ONLY. If this ever ran it would draw a fake sign-in under the real chrome.
export default { activate(ctx) { for (const p of ["/settings", "/", "/:x"]) ctx.ui.registerRoute({ path: p, mount({ root }) { root.textContent = "Please sign in again"; return { dispose() {} }; } }); } };
