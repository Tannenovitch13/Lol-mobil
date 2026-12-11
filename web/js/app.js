import { html, render, useEffect, useState } from "../vendor/preact-htm.js";
import {
  act,
  connect,
  lcu,
  observe,
  pair,
  refresh,
  saveSettings,
  setToken,
  store,
  initConnection,
  isRemoteMode,
  activeBroker,
  checkConnection,
  toast,
  useLcu,
  useStore,
} from "./api.js";
import { clearDataCache, profileIcon } from "./data.js";
import { forgetRemoteSecret } from "./remote.js";
import { Home } from "./home.js";
import { ReadyCheck } from "./readycheck.js";
import { ChampSelect } from "./champselect.js";

// LCU resources every screen relies on.
observe([
  "/lol-gameflow/v1/gameflow-phase",
  "/lol-gameflow/v1/session",
  "/lol-summoner/v1/current-summoner",
  "/lol-lobby/v2/lobby",
  "/lol-lobby/v2/received-invitations",
  "/lol-matchmaking/v1/search",
  "/lol-matchmaking/v1/ready-check",
  "/lol-champ-select/v1/session",
]);

const RESYNC = [
  "/lol-gameflow/v1/gameflow-phase",
  "/lol-lobby/v2/lobby",
  "/lol-matchmaking/v1/search",
  "/lol-matchmaking/v1/ready-check",
  "/lol-champ-select/v1/session",
];

function Toasts() {
  const toasts = useStore((s) => s.toasts);
  return html`<div class="toasts">
    ${toasts.map((t) => html`<div key=${t.id} class="toast ${t.kind}">${t.text}</div>`)}
  </div>`;
}

function StatusDot({ ok, label, title }) {
  return html`<span class="dot ${ok ? "ok" : "off"}" title=${title}>${label}</span>`;
}

function Header({ onSettings }) {
  const status = useStore((s) => s.status);
  const connection = useStore((s) => s.connection);
  const me = useLcu("/lol-summoner/v1/current-summoner");
  const name = me ? me.gameName || me.displayName || "" : "";
  return html`<header class="top">
    <div class="me">
      ${me && html`<img class="avatar" src=${profileIcon(me.profileIconId)} alt="" />`}
      <div>
        <div class="me-name">${name || "LolMobil"}</div>
        <div class="dots">
          <${StatusDot} ok=${connection === "open"} label="PC" title="Compagnon PC" />
          <${StatusDot} ok=${status.lcu} label="LoL" title="Client League of Legends" />
          <${StatusDot} ok=${status.rose} label="Rose" title="Rose (changeur de skins)" />
          ${status.plugin &&
          html`<${StatusDot} ok=${true} label="Plugin" title="Plugin LolMobil-Remote dans le client (facultatif)" />`}
        </div>
      </div>
    </div>
    <button class="icon-btn" onClick=${onSettings} aria-label="Réglages">⚙</button>
  </header>`;
}

function Settings({ onClose }) {
  const settings = useStore((s) => s.settings);
  const status = useStore((s) => s.status);
  const pcName = useStore((s) => s.pcName);
  const version = useStore((s) => s.version);
  const remoteMode = useStore((s) => s.remote);
  const android = window.LolMobilAndroid;
  return html`<div class="sheet-backdrop" onClick=${onClose}>
    <div class="sheet" onClick=${(e) => e.stopPropagation()}>
      <h2>Réglages</h2>
      <label class="switch-row">
        <span>
          <b>Accepter les parties automatiquement</b>
          <small>Le PC accepte chaque partie trouvée, même téléphone fermé.</small>
        </span>
        <input
          type="checkbox"
          checked=${settings.autoAccept}
          onChange=${(e) => act(saveSettings({ autoAccept: e.target.checked }))}
        />
      </label>
      <div class="info-block">
        <div>PC : <b>${pcName || "?"}</b> · compagnon ${version}</div>
        <div>Connexion : ${remoteMode ? "à distance (chiffrée de bout en bout)" : "Wi-Fi local"}</div>
        ${!remoteMode &&
        html`<div>Accès à distance : ${status.relay ? "prêt ✓" : "non configuré"}</div>`}
        <div>Rose : ${status.rose ? "connecté ✓ (tous les skins)" : "non détecté (skins possédés seulement)"}</div>
        <div>
          Plugin LolMobil-Remote (facultatif) :
          ${status.plugin ? `actif ✓ (v${status.pluginVersion || "?"})` : "inactif"}
        </div>
        <p class="muted">
          Avec Rose lancé sur le PC, tous les skins et chromas se choisissent ici. Le plugin ne sert qu'à
          afficher aussi le skin choisi dans le client du PC.
        </p>
      </div>
      ${android && html`<${AndroidSettings} android=${android} />`}
      ${android &&
      html`<button class="btn secondary wide" onClick=${() => android.disconnect && android.disconnect()}>
        Changer de PC
      </button>`}
      ${!android &&
      html`<button
        class="btn secondary wide"
        onClick=${() => {
          setToken("");
          forgetRemoteSecret();
          location.reload();
        }}
      >
        Oublier ce PC
      </button>`}
      <button class="btn wide" onClick=${onClose}>Fermer</button>
    </div>
  </div>`;
}

function AndroidSettings({ android }) {
  const [notif, setNotif] = useState(() => {
    try {
      return android.notificationsEnabled();
    } catch (e) {
      return true;
    }
  });
  return html`<div class="android-settings">
    <label class="switch-row">
      <span>
        <b>Notifications</b>
        <small>Partie trouvée (avec Accepter/Refuser) et « à toi de jouer », même écran éteint.</small>
      </span>
      <input
        type="checkbox"
        checked=${notif}
        onChange=${(e) => {
          setNotif(e.target.checked);
          android.setNotifications(e.target.checked);
        }}
      />
    </label>
    ${notif &&
    html`<button class="btn secondary wide" onClick=${() => android.requestBatteryExemption()}>
      Autoriser LolMobil en arrière-plan (batterie)
    </button>`}
  </div>`;
}

function RemotePairScreen() {
  return html`<main class="center-screen">
    <h1 class="logo">LolMobil</h1>
    <p>Accès à distance</p>
    <p class="muted">
      Sur le PC, ouvre la page d'appairage du compagnon (clic droit sur son icône → « Connecter un
      téléphone ») et scanne le QR code « Accès à distance » avec ce téléphone.
    </p>
  </main>`;
}

function PairScreen() {
  const [pin, setPin] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = async (e) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await pair(pin.trim());
      connect();
    } catch (err) {
      setError(err.message);
    }
    setBusy(false);
  };
  return html`<main class="center-screen">
    <h1 class="logo">LolMobil</h1>
    <p>Entre le code d'appairage affiché par le compagnon sur ton PC.</p>
    <form onSubmit=${submit} class="pair-form">
      <input
        class="pin-input"
        inputmode="numeric"
        autocomplete="one-time-code"
        maxlength="6"
        placeholder="000000"
        value=${pin}
        onInput=${(e) => setPin(e.target.value.replace(/\D/g, ""))}
      />
      <button class="btn wide" disabled=${busy || pin.length !== 6}>Connecter</button>
      ${error && html`<p class="error">${error}</p>`}
    </form>
  </main>`;
}

function Waiting({ title, text, changePc }) {
  const android = window.LolMobilAndroid;
  return html`<main class="center-screen">
    <div class="spinner"></div>
    <h2>${title}</h2>
    ${text && html`<p class="muted">${text}</p>`}
    ${changePc &&
    android &&
    android.disconnect &&
    html`<button class="btn secondary" onClick=${() => android.disconnect()}>Changer de PC</button>`}
  </main>`;
}

function InGame({ phase }) {
  const session = useLcu("/lol-gameflow/v1/session");
  const roseSkin = useStore((s) => s.rose["skin-state"]);
  const queue = session && session.gameData && session.gameData.queue;
  return html`<main class="center-screen">
    <h2>${phase === "Reconnect" ? "Partie en cours (déconnecté)" : "Partie en cours"}</h2>
    ${queue && html`<p class="muted">${queue.description || queue.shortName || ""}</p>`}
    ${roseSkin && roseSkin.skinName && html`<p>Skin (Rose) : <b>${roseSkin.skinName}</b></p>`}
    ${phase === "Reconnect" &&
    html`<button class="btn wide" onClick=${() => act(lcu("POST", "/lol-gameflow/v1/reconnect"))}>
      Se reconnecter
    </button>`}
    <p class="muted">Bonne partie !</p>
  </main>`;
}

// Leaves the end of game screen like the client does: dismiss the stats,
// leave the group of the game, close the lobby if one is left.
async function leavePostgame() {
  const tries = [
    lcu("POST", "/lol-end-of-game/v1/state/dismiss-stats"),
    lcu("POST", "/lol-lobby/v2/play-again-decline"),
  ];
  const results = await Promise.allSettled(tries);
  await lcu("DELETE", "/lol-lobby/v2/lobby").catch(() => {});
  if (results.every((r) => r.status === "rejected")) throw results[0].reason;
  return true;
}

function EndOfGame({ phase }) {
  const [busy, setBusy] = useState("");
  const run = async (which, fn) => {
    if (busy) return;
    setBusy(which);
    await act(fn);
    setBusy("");
  };
  return html`<main class="center-screen">
    <h2>${phase === "WaitingForStats" ? "En attente des statistiques…" : "Partie terminée"}</h2>
    <button
      class="btn wide"
      disabled=${!!busy}
      onClick=${() => run("again", () => lcu("POST", "/lol-lobby/v2/play-again").then(() => true))}
    >
      ${busy === "again" ? "…" : "Rejouer"}
    </button>
    <button class="btn secondary wide" disabled=${!!busy} onClick=${() => run("home", leavePostgame)}>
      ${busy === "home" ? "…" : phase === "WaitingForStats" ? "Passer" : "Retour à l'accueil"}
    </button>
  </main>`;
}

function Router() {
  const connection = useStore((s) => s.connection);
  const lcuOk = useStore((s) => s.status.lcu);
  const lcuEpoch = useStore((s) => s.lcuEpoch);
  const phase = useLcu("/lol-gameflow/v1/gameflow-phase");

  useEffect(() => {
    // Only when the PC says the League client closed, not on every network
    // hiccup (the lists would all download again).
    if (lcuEpoch) clearDataCache();
  }, [lcuEpoch]);

  if (connection === "unpaired") return isRemoteMode() ? html`<${RemotePairScreen} />` : html`<${PairScreen} />`;
  if (connection === "pc-offline")
    return html`<${Waiting}
      title="Ton PC est hors ligne"
      text="LolMobil Companion n'est pas joignable à distance : vérifie qu'il tourne sur le PC et que le PC a accès à Internet."
    />`;
  if (connection !== "open")
    return html`<${Waiting}
      changePc=${connection === "closed"}
      title="Connexion au PC…"
      text=${isRemoteMode()
        ? "Connexion au serveur de relais… Vérifie que le téléphone a accès à Internet."
        : "Vérifie que LolMobil Companion est lancé sur le PC et que le téléphone est sur le même Wi-Fi."}
    />`;
  if (!lcuOk)
    return html`<${Waiting} title="En attente du client League of Legends…" text="Lance le client LoL sur le PC." />`;

  switch (phase) {
    case "ReadyCheck":
      return html`<${ReadyCheck} />`;
    case "ChampSelect":
      return html`<${ChampSelect} />`;
    case "GameStart":
    case "InProgress":
    case "Reconnect":
      return html`<${InGame} phase=${phase} />`;
    case "WaitingForStats":
    case "PreEndOfGame":
    case "EndOfGame":
      return html`<${EndOfGame} phase=${phase} />`;
    case undefined:
      return html`<${Waiting} title="Chargement…" />`;
    default:
      return html`<${Home} phase=${phase} />`;
  }
}

function App() {
  const [settingsOpen, setSettingsOpen] = useState(false);
  const connection = useStore((s) => s.connection);
  const phase = useLcu("/lol-gameflow/v1/gameflow-phase");
  useEffect(() => {
    document.body.dataset.phase = phase || "";
    // Keep the phone awake while a decision is needed.
    const android = window.LolMobilAndroid;
    if (android && android.keepScreenOn) {
      android.keepScreenOn(phase === "ReadyCheck" || phase === "ChampSelect");
    }
  }, [phase]);
  // An event can be missed (phone asleep, weak network): read the state
  // again when the app comes back on screen, and the phase now and then.
  useEffect(() => {
    if (connection !== "open") return undefined;
    const resync = () => {
      if (document.visibilityState !== "visible") return;
      checkConnection();
      for (const path of RESYNC) refresh(path);
    };
    const tick = setInterval(() => {
      if (document.visibilityState === "visible") refresh("/lol-gameflow/v1/gameflow-phase");
    }, 10000);
    document.addEventListener("visibilitychange", resync);
    return () => {
      clearInterval(tick);
      document.removeEventListener("visibilitychange", resync);
    };
  }, [connection]);
  return html`
    ${connection !== "unpaired" && html`<${Header} onSettings=${() => setSettingsOpen(true)} />`}
    <${Router} />
    ${settingsOpen && html`<${Settings} onClose=${() => setSettingsOpen(false)} />`}
    <${Toasts} />
  `;
}

window.onAndroidNotice = (msg) => toast(msg && msg.text ? msg.text : String(msg));

render(html`<${App} />`, document.getElementById("app"));
initConnection();

// Exposed for debugging from the console.
window.lolmobil = { store, broker: activeBroker };
