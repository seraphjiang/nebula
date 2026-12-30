import { useEffect, useState } from "preact/hooks";
import type { Datasource, DatasourceType, ExtensionContext } from "@nebula/sdk";
import { rateLimited } from "./plain";

export interface DsState { list: Datasource[]; loading: boolean; error: string }

export function useDatasources(ctx: ExtensionContext): DsState {
  const [s, set] = useState<DsState>({ list: [], loading: true, error: "" });
  useEffect(() => {
    let live = true;
    ctx.data.listDatasources().then((list) => live && set({ list, loading: false, error: "" }), (e) => live && set({ list: [], loading: false, error: String(e.message ?? e) }));
    return () => { live = false; };
  }, [ctx]);
  return s;
}

/** Connector description (query schema, examples) for a datasource type; undefined while loading or on error. */
export function useType(ctx: ExtensionContext, type: string | undefined): DatasourceType | undefined {
  const [t, set] = useState<DatasourceType | undefined>();
  useEffect(() => {
    set(undefined);
    if (!type) return;
    let live = true;
    ctx.data.datasourceType(type).then((x) => live && set(x), () => {});
    return () => { live = false; };
  }, [ctx, type]);
  return t;
}

export const errText = (e: unknown): string => rateLimited(e)?.text ?? (e instanceof Error ? e.message + ((e as { hint?: string }).hint ? " " + (e as { hint?: string }).hint : "") : String(e));
