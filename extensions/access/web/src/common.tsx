import { useEffect, useState } from "preact/hooks";
import { Alert, Icon } from "@nebula/ui";
import type { Plain, Warning } from "./model";
import type { Store, State } from "./store";

export function useStore(x: Store): State {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]);
  return x.get();
}

/** The server's refusal, in plain words, directly under the control it is about. */
export function FieldError({ err, at, id }: { err: { at: string; p: Plain } | null; at: string; id?: string }) {
  if (!err || err.at !== at) return null;
  return <p class="ac-err" role="alert" id={id} data-testid={`err-${at}`} data-code={err.p.code}><Icon name="alert-circle" size={14} /><span>{err.p.text}</span></p>;
}

export function Warnings({ list }: { list: Warning[] }) {
  if (!list.length) return null;
  return <div class="ac-warns" data-testid="warnings">{list.map((w, i) => <Alert key={i} tone={w.tone}>{w.text}</Alert>)}</div>;
}

export const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
