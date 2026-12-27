// Contract version constants that the host code reads. A leaf module on purpose: importing them from ./index would pull every re-export of the SDK
// (visualization registry, semver) into the shell's first load, because index.ts re-exports them.
/** Version of the agent extension points. */
export const AGENT_API_VERSION = 1;
