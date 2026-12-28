import { useEffect, useState } from "preact/hooks";
import type { Api, Directory } from "./store";

/** The directory for names, loaded once; null until it answers (then "you" and names appear, never raw ids). */
export function useDirectory(api: Api): Directory | null {
  const [d, setD] = useState<Directory | null>(null);
  useEffect(() => { let live = true; void api.directory().then((x) => { if (live) setD(x); }); return () => { live = false; }; }, [api]);
  return d;
}
