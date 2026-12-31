// Wire shapes used by the views (a subset of api/openapi.yaml).
export type Policy = "blocked" | "opt-in" | "default-on" | "required";
export const POLICIES: Policy[] = ["blocked", "opt-in", "default-on", "required"];
/** Static security scan result stored with a version (SecurityScan in api/openapi.yaml). */
export interface SecurityScan { status: "pass" | "warn" | "fail" | "skipped"; counts?: Record<string, number>; findings?: { rule: string; severity: string; file: string; message: string }[] }
export interface Ext {
  vizOnly?: boolean; id: string; name?: string; version: string; state: "installed" | "approved" | "enabled" | "disabled" | "revoked"; policy: Policy;
  publisher?: string; verified?: boolean; grantedPermissions?: string[]; requestedPermissions?: string[]; pendingPermissions?: string[];
  manifest?: { description?: string; contributes?: { nav?: unknown[]; settings?: unknown; agent?: { safeActions?: unknown } } }; security?: SecurityScan;
}
export interface StoreEntry {
  id: string; name?: string; description?: string; latestVersion: string; publisher: string; verified?: boolean;
  categories?: string[]; requestedPermissions?: string[]; installed?: boolean;
}
export interface VersionInfo { version: string; status: "active" | "pending" | "previous"; permissions: string[]; newPermissions: string[]; signed: boolean; signer?: string; trustsKey?: string; revoked: boolean; registry?: string; security?: SecurityScan }
export interface ExtVersions { id: string; active: VersionInfo | null; pending: VersionInfo | null; previous: VersionInfo | null; rollbackAvailable: boolean }
export interface Revocation { registry: string; id: string; version: string; reason?: string; seenAt?: string }
export interface TrustedKey { keyId: string; publicKey: string; label?: string; addedBy?: string; addedAt?: string; namespaces?: string[]; scope?: string }
export interface StorePolicy { allowUnsigned: boolean; blockedByOperator?: boolean; scanMode?: "enforce" | "warn" | "off"; trustedKeys: TrustedKey[] }
export interface AuditEvent { seq: number; time: string; actor: string; action: string; target: string; outcome: "ok" | "denied" | "failed"; detail: Record<string, unknown> }
export interface Me { id: string; name?: string; tenant?: string; roles: string[]; scopes: string[] }
export interface Page<T> { items: T[]; nextCursor?: string | null }
export interface Registry { name: string; type: string; scope: "platform" | "tenant"; default: boolean; settings?: Record<string, unknown>; createdBy?: string; createdAt?: string }
export interface RegistryOffer { id: string; name?: string; publisher?: string; versions: { version: string; revoked?: boolean }[] }
/** What the one install dialog shows for a version of a center subscription (GET /v1/store/registries/{name}/extensions/{id}/review). */
export interface RegistryReview { id: string; version: string; digest: string; publisher?: string; verified?: boolean; permissions: string[]; permissionWords: string[]; signerFingerprint: string; signerTrusted: boolean; attested: boolean; scan?: SecurityScan; dependencies: { id: string; range: string; optional?: boolean }[]; safeActions?: string[] }
/** The center offering an extension, from the registries the tenant subscribed to. */
export interface CenterOffer { registry: string; version: string }
