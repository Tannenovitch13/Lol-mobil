import { html, useEffect, useState } from "../vendor/preact-htm.js";
import { call, companionAtLeast, lcu, refresh, store, toast, useLcu, useStore } from "./api.js";

const READY = "/lol-matchmaking/v1/ready-check";
const TOTAL = 12; // seconds the client gives to accept

export function ReadyCheck() {
  const rc = useLcu(READY);
  const receivedAt = useStore((s) => s.lcuReceivedAt[READY]);
  const [now, setNow] = useState(Date.now());
  const [sending, setSending] = useState(null); // "accept" | "decline"

  useEffect(() => {
    if (navigator.vibrate) navigator.vibrate([300, 150, 300, 150, 300]);
    const t = setInterval(() => setNow(Date.now()), 200);
    return () => clearInterval(t);
  }, []);

  const response = rc ? rc.playerResponse : "None";
  const elapsed = rc ? (rc.timer || 0) + (now - (receivedAt || now)) / 1000 : 0;
  const left = Math.max(0, TOTAL - elapsed);

  // One tap = one answer. The client sometimes refuses an answer (HTTP 500)
  // and takes the next one: the PC checks and retries next to the client,
  // in one round trip for the phone. Never longer than the ready check.
  const answer = async (action) => {
    if (sending) return;
    setSending(action);
    try {
      if (companionAtLeast("0.6.0")) {
        const res = await call({ type: "ready-check", action }, 9000);
        if (res.error || res.status >= 300) throw new Error(res.error || `Erreur ${res.status}`);
      } else {
        await answerDirectly(action);
      }
      refresh(READY);
    } catch (e) {
      toast(e.message || String(e), "error", 5000);
    }
    setSending(null);
  };

  return html`<main class="ready-check">
    <div class="ready-ring" style=${`--p:${left / TOTAL}`}>
      <span>${Math.ceil(left)}</span>
    </div>
    <h1>Partie trouvée !</h1>
    ${response === "Accepted" && html`<p class="ok-text">Acceptée ✓ — en attente des autres joueurs…</p>`}
    ${response === "Declined" && html`<p class="error">Refusée</p>`}
    ${response === "None" &&
    html`<div class="ready-buttons">
      <button class="btn huge accept" disabled=${!!sending} onClick=${() => answer("accept")}>
        ${sending === "accept" ? "Acceptation…" : "Accepter"}
      </button>
      <button class="btn secondary decline" disabled=${!!sending} onClick=${() => answer("decline")}>
        Refuser
      </button>
    </div>`}
  </main>`;
}

// Older companions: the phone sends and checks itself.
async function answerDirectly(action) {
  const wanted = action === "accept" ? "Accepted" : "Declined";
  let last = null;
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      await lcu("POST", `${READY}/${action}`, undefined, 4000);
      return;
    } catch (e) {
      last = e;
      await new Promise((r) => setTimeout(r, 400));
      await refresh(READY);
      const now = store.lcu[READY];
      if (!now || now.state !== "InProgress" || now.playerResponse === wanted) return;
    }
  }
  throw last;
}
