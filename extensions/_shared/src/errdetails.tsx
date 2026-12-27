// A quiet "Details" disclosure for the developer text behind a plain error sentence.
export function ErrDetails({ detail, class: cls }: { detail: string; class?: string }) {
  if (!detail) return null;
  return <details class={"nb-errdetails " + (cls ?? "")}><summary>Details</summary><pre>{detail}</pre></details>;
}

import { ErrorState } from "@nebula/ui/data";
import type { ComponentProps } from "preact";
import { humanError } from "./plain";

/** The kit's ErrorState with a plain sentence as the message and the developer text behind "Details". `error` is the raw message or an Error. */
export function FriendlyError({ error, ...rest }: Omit<ComponentProps<typeof ErrorState>, "message"> & { error: unknown }) {
  const h = humanError(error);
  // ErrorState types `message` as a string but renders it as children; the disclosure rides along there.
  return <ErrorState {...rest} message={(<>{h.summary}<ErrDetails detail={h.detail} /></>) as never} />;
}

/** Inline error text: the plain sentence, developer text behind "Details". */
export function ErrText({ error }: { error: unknown }) {
  const h = humanError(error);
  return <>{h.summary}<ErrDetails detail={h.detail} /></>;
}
