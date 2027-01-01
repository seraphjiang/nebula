// Typed objects of an extension (G10.1, G10.2): ctx.objects is a thin wrapper over the /v1/ext-objects and ext-storage operations. The server checks
// every write against the kind's schema and limits and decides who may read or change each object; this file only builds the requests.

export type ObjectScope = "user" | "tenant";

/** The format name of an export bundle; an import of any other value is refused. */
export const OBJECT_BUNDLE_FORMAT = "nebula.objects/1";
/** The most objects, and the most bytes of values, one bundle holds (the API body limit is 1 MiB, so an export always fits back in). */
export const OBJECT_BUNDLE_MAX_ITEMS = 500;
export const OBJECT_BUNDLE_MAX_BYTES = 768 << 10;
/** An object id: 1 to 80 letters, digits, dots, dashes, tildes or underscores, starting with a letter or digit. */
export const OBJECT_ID = /^[A-Za-z0-9][A-Za-z0-9._~-]{0,79}$/;
/** A kind id: the extension id, a dot and a name. */
export const OBJECT_KIND_ID = /^[a-z0-9]+(\.[a-z0-9-]+)+$/;

/** The extension a kind belongs to: the kind id up to its last dot. */
export const kindOwner = (kind: string): string => kind.slice(0, kind.lastIndexOf("."));

export interface ObjectKindInfo { id: string; ext: string; version: number; title: string; description?: string; maxBytes: number; maxObjects: number; schema: Record<string, unknown> }
export interface ObjectEntry<T = unknown> { id: string; scope: ObjectScope; value: T; updatedAt: string; kindVersion: number; /** Written under an older version of the kind than the installed one. */ stale?: boolean; /** `nebula provision` manages it; an ordinary change is refused with 409. */ provisioned?: boolean }

/** Objects of one kind as one JSON bundle: ids and values only (no owner, sharing, grant or time, no reference to another object). */
export interface ObjectBundle<T = unknown> {
  format: typeof OBJECT_BUNDLE_FORMAT;
  kind: { id: string; version: number };
  exportedAt?: string;
  /** There are more objects than this page holds; `next` says how to get them. */
  truncated?: boolean;
  /** The token of the next page of an export (pass it as `after`); absent on the last page. An import ignores it (G10.3). */
  next?: string;
  items: { id: string; value: T }[];
}

export interface ObjectImportReport {
  dryRun: boolean;
  /** True when the objects were written (never with dryRun). */
  applied: boolean;
  created: number; /** The size of the values of the objects that would be or were created; carry it into the dry run of the next page of a paged import. */ createdBytes: number; updated: number; skipped: number; invalid: number;
  items: { id: string; status: "create" | "update" | "skip" | "invalid"; problems?: string[] }[];
}

export interface ObjectsApi {
  /** The kinds this extension declares (contributes.objects). Needs the permission `kv`. */
  kinds(): Promise<ObjectKindInfo[]>;
  /** The objects of a kind the person may read: their own (scope user), those shared with them or the workspace's (tenant), or both. A kind of another extension needs `kv:read:<its id>`. */
  list<T = unknown>(kind: string, opts?: { scope?: ObjectScope; limit?: number }): Promise<ObjectEntry<T>[]>;
  /** One object, or undefined when there is none the person may read. Own kinds only. */
  get<T = unknown>(kind: string, id: string, scope: ObjectScope): Promise<T | undefined>;
  /** Create or replace an object; the server refuses a value that does not fit the kind and says which field. Scope tenant needs an administrator. Own kinds only. */
  set(kind: string, id: string, scope: ObjectScope, value: unknown, opts?: { shared?: boolean }): Promise<void>;
  delete(kind: string, id: string, scope: ObjectScope): Promise<void>;
  /** One page of the objects of a kind the person may read as a bundle (at most 500 objects and 768 KiB; `limit` makes it smaller). When `next` is set, ask again with `after: next`; every page is a new access decision. */
  export<T = unknown>(kind: string, opts?: { scope?: ObjectScope; after?: string; limit?: number }): Promise<ObjectBundle<T>>;
  /** Import a bundle into an own kind. Every object is checked as a put would be and the bundle as a whole against the room of the kind; one invalid object refuses the import and nothing is written (the rejection names the objects). `dryRun` answers the same report and writes nothing. A bundle too large for one request is imported in pages: each page is checked and applied as its own all-or-nothing import; in the dry run of the later pages pass `carry` (the `created` and `createdBytes` of the earlier pages added up) so the room of the kind is checked for all of them. An existing id is skipped unless `replace`. Scope user (default) imports as the person's own private objects; tenant needs an administrator. */
  import(kind: string, bundle: ObjectBundle, opts?: { scope?: ObjectScope; replace?: boolean; dryRun?: boolean; carry?: { objects: number; bytes: number } }): Promise<ObjectImportReport>;
}
