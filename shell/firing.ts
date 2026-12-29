// X25.p13-2: how many alerts are firing, for the Home line and the badge on the Alerting nav entry. Read-only calls as the signed-in person: a person who may not read alerts gets
// an error from the server and sees nothing (null), so this needs no permission of its own. At most RULES rules are asked, one instance list each.
const RULES = 40;
type Get = (path: string) => Promise<unknown>;
export async function firingCount(get: Get): Promise<number | null> {
  try {
    const rules = ((await get("/v1/alerting/rules")) as { items?: { id: string }[] } | undefined)?.items ?? [];
    const lists = await Promise.all(rules.slice(0, RULES).map((r) => get(`/v1/alerting/rules/${encodeURIComponent(r.id)}/instances`).then((x) => (x as { items?: { state: string }[] } | undefined)?.items ?? [], () => [])));
    return lists.reduce((n, l) => n + l.filter((i) => i.state === "firing").length, 0);
  } catch { return null; }
}
