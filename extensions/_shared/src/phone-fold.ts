import { useEffect, useRef, useState } from "preact/hooks";

/** X25.66 (P7-05): on a phone the query form is folded to a one-line summary once a Run has an answer, and the answer is scrolled into view.
 *  `arm()` is called when the person presses Run or Search; `answered` goes true when a result is there; `target` finds the element to scroll to. A wide screen never folds (the form and the result fit together). */
export function usePhoneFold(answered: boolean, target: () => Element | null | undefined): { folded: boolean; edit: () => void; arm: () => void } {
  const [folded, setFolded] = useState(false);
  const was = useRef(false);
  const armed = useRef(false); // set by the person pressing Run or Search: a result that arrives by itself (page load, a link) leaves the form open
  const narrow = () => { try { return matchMedia("(max-width: 640px)").matches; } catch { return false; } };
  useEffect(() => {
    if (answered && !was.current && armed.current && narrow()) {
      armed.current = false;
      setFolded(true);
      requestAnimationFrame(() => { try { target()?.scrollIntoView({ block: "start", behavior: "auto" }); } catch { /* no scrolling: the result is below the summary */ } });
    }
    was.current = answered;
  }, [answered]); // eslint-disable-line react-hooks/exhaustive-deps
  return { folded, edit: () => setFolded(false), arm: () => { armed.current = true; } };
}
