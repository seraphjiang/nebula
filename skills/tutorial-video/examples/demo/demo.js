const tab = new URLSearchParams(location.search).get("tab") || "home";
document.getElementById(tab === "report" ? "report" : "home").hidden = false;
document.title = "Demo shop: " + tab;
const q = (id) => document.querySelector(`[data-testid=${id}]`);
q("load")?.addEventListener("click", () => {
  q("spinner").hidden = false; q("load").disabled = true;
  setTimeout(() => { q("spinner").hidden = true; q("table").hidden = false; }, 500); // data arrives after a short delay
});
q("search")?.addEventListener("input", (e) => { q("search-echo").hidden = !e.target.value; q("search-echo").textContent = "Searching for " + e.target.value; });
