// The state both password confirmations of Access share (Remove person, Unlock sign-in): the plain error line and the lock countdown (X25.p22-1, p23-3).
import { useEffect, useState } from "preact/hooks";

export function useConfirmLock() {
  const [err, setErr] = useState("");
  const [lock, setLock] = useState(0); // after a lock the checks stop for a while; the time left ticks and the buttons come back by themselves
  useEffect(() => { if (lock <= 0) return; const t = setTimeout(() => setLock((n) => n - 1), 1000); return () => clearTimeout(t); }, [lock]);
  const fail = (e: unknown) => { const p = e as { text?: string; code?: string; wait?: number }; setErr(p.text ?? "That did not work. Try again."); if (p.code === "locked") setLock(p.wait && p.wait > 0 ? p.wait : 300); };
  return { err, setErr, lock, fail };
}
export const lockLeft = (s: number) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
