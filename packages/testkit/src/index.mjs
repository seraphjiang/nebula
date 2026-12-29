// @nebula/testkit: start a server, install and approve, log in per role, open an extension, drive it with a scripted
// model, and run the conformance checks. See docs/TESTING.md ("Extension test kit").
export { startServer, resolveBinary, repoRoot } from "./server.mjs";
export { loginAs, installAndApprove, ROLES } from "./auth.mjs";
export { openExtension, openPage, launchBrowser, captureRoots, axePath } from "./page.mjs";
export { describe, runCommand, listCommands, runAgent, script } from "./model.mjs";
export {
  checkManifest, checkPermissions, checkBundleBudget, checkCommands, checkNoSecretsAccepted, checkIsolation, checkA11y,
  checkUninstallCleanup, runConformance, assertConformance, formatResults, readManifest,
} from "./conformance.mjs";
export { conformScheduler, conformJob } from "./scheduler.mjs";
export { conformNotify, mockChannel, checkDeclaration as checkChannelDeclaration, hostProblem, mustNotContain, INJECTION_FIXTURES } from "./notify.mjs";
export { conformDetector, referenceDetector, checkScore, MAX_MODEL_BYTES } from "./detector.mjs";
