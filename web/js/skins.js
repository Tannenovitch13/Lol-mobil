import { html, useEffect, useState } from "../vendor/preact-htm.js";
import { asset, observe, refresh, selectChroma, selectSkin, toast, useLcu, useStore } from "./api.js";

const SKINS = "/lol-champ-select/v1/skin-carousel-skins";
observe([SKINS]);

const norm = (s) => String(s || "").normalize("NFKC").toLowerCase().replace(/\s+/g, " ").trim();

const isOwned = (skin) => Boolean(skin.unlocked || (skin.ownership && skin.ownership.owned));

function chromaStyle(chroma) {
  const colors = (chroma.colors || []).filter(Boolean);
  if (colors.length >= 2) return `background: linear-gradient(135deg, ${colors[0]} 50%, ${colors[1]} 50%)`;
  if (colors.length === 1) return `background: ${colors[0]}`;
  if (chroma.chromaPreviewPath) return `background-image: url(${asset(chroma.chromaPreviewPath)}); background-size: cover`;
  return "background: #555";
}

// With Rose running on the PC every skin and chroma can be chosen: the
// companion tells Rose, which injects it when the game starts. Without Rose
// only owned ones can (selected in the client).
export function SkinsTab({ myCell }) {
  const all = useLcu(SKINS);
  const status = useStore((s) => s.status);
  const roseSkin = useStore((s) => s.rose["skin-state"]);
  const roseChroma = useStore((s) => s.rose["chroma-state"]);
  const roseFrozen = useStore((s) => s.rose["custom-mods-locked"]);
  const roseHistoric = useStore((s) => s.rose["historic-state"]);
  const carousel = useStore((s) => s.carousel);
  const [busy, setBusy] = useState(null);
  const [focusId, setFocusId] = useState(null);

  useEffect(() => {
    refresh(SKINS);
    setFocusId(null);
  }, [myCell.championId]);

  const skins = (all || []).filter((s) => !s.championId || s.championId === myCell.championId);
  if (all === undefined) return html`<div class="spinner"></div>`;
  if (!skins.length) return html`<p class="muted">Aucun skin disponible pour ce champion.</p>`;

  const rose = Boolean(status.rose);
  const roseFor =
    rose && roseSkin && roseSkin.skinId && (!roseSkin.championId || roseSkin.championId === myCell.championId)
      ? roseSkin
      : null;
  const findSkin = (id) => skins.find((s) => s.id === id || (s.childSkins || []).some((c) => c.id === id));
  // The client's own selection (carousel, or the session).
  const clientSkin =
    (carousel && skins.find((s) => norm(s.name) === norm(carousel))) || findSkin(myCell.selectedSkinId);
  // What the game will show: Rose's target when Rose runs.
  const targetSkin = (roseFor && findSkin(roseFor.skinId)) || clientSkin;
  const focused = skins.find((s) => s.id === focusId) || targetSkin;
  const roseChromaName = (() => {
    const id = rose && roseChroma ? roseChroma.selectedChromaId : null;
    const skin = targetSkin;
    const c = id && skin && (skin.childSkins || []).find((x) => x.id === id);
    return c ? c.name : "";
  })();
  const frozen = rose && roseFrozen && roseFrozen.locked;

  const refuse = () =>
    toast("Skin non possédé : lance Rose sur le PC pour utiliser tous les skins.", "error", 5000);

  const pick = async (skin, index) => {
    const owned = isOwned(skin);
    if (!owned && !rose) {
      refuse();
      return;
    }
    setFocusId(skin.id);
    setBusy(skin.id);
    try {
      const res = await selectSkin({
        skinId: skin.id,
        championId: myCell.championId,
        name: skin.name,
        tilePath: skin.tilePath,
        index,
        owned,
        hasChromas: Boolean(skin.childSkins && skin.childSkins.length),
      });
      if (res.error || res.status >= 300) throw new Error(res.error || `Erreur ${res.status}`);
      if (rose && res.body && res.body.rose && !res.body.confirmed) {
        toast("Envoyé à Rose (pas encore confirmé)", "info", 2500);
      }
    } catch (e) {
      toast(e.message, "error", 5000);
    }
    setBusy(null);
  };

  const pickChroma = async (skin, chroma) => {
    const owned = isOwned(chroma);
    if (!owned && !rose) {
      refuse();
      return;
    }
    setBusy(chroma.id);
    try {
      const res = await selectChroma({
        chromaId: chroma.id,
        name: chroma.name,
        skinName: skin.name,
        championId: myCell.championId,
        baseSkinId: skin.id,
        owned,
      });
      if (res.error || res.status >= 300) throw new Error(res.error || `Erreur ${res.status}`);
    } catch (e) {
      toast(e.message, "error", 5000);
    }
    setBusy(null);
  };

  // The chroma Rose will inject, or the one selected in the client.
  const roseChromaId = rose && roseChroma ? roseChroma.selectedChromaId : null;
  const activeChroma = (skin) => {
    const ids = (skin.childSkins || []).map((c) => c.id);
    if (roseChromaId && (ids.includes(roseChromaId) || roseChromaId === skin.id)) return roseChromaId;
    if (ids.includes(myCell.selectedSkinId)) return myCell.selectedSkinId;
    return skin.id;
  };

  return html`<div class="skins">
    <div class="skin-status">
      ${clientSkin
        ? html`<span>Dans le client : <b>${clientSkin.name}</b></span>`
        : html`<span class="muted">Choisis un skin</span>`}
      ${rose
        ? roseFor && roseFor.skinName
          ? html`<span class="rose-line"
              >🌹 Rose injectera : <b>${roseChromaName || roseFor.skinName}</b></span
            >`
          : html`<span class="rose-line muted">🌹 Rose connecté : tous les skins sont disponibles</span>`
        : html`<span class="muted small">Rose non détecté : seuls tes skins sont utilisables.</span>`}
      ${rose &&
      roseHistoric &&
      roseHistoric.active &&
      html`<span class="muted small">Mode historique de Rose : ${roseHistoric.historicSkinName || "skin précédent"} (un choix ici
        le remplace)</span>`}
      ${frozen && html`<span class="muted small">La partie démarre : Rose a figé son choix.</span>`}
    </div>
    ${focused &&
    focused.childSkins &&
    focused.childSkins.length > 0 &&
    html`<div class="chromas">
      <span class="small muted">Chromas de ${focused.name}</span>
      <div class="chroma-list">
        <button
          class="chroma default ${activeChroma(focused) === focused.id ? "active" : ""}"
          title="Défaut"
          disabled=${busy === focused.id || frozen}
          onClick=${() => pick(focused, skins.indexOf(focused))}
        >
          ✕
        </button>
        ${focused.childSkins.map(
          (c) => html`<button
            key=${c.id}
            class="chroma ${activeChroma(focused) === c.id ? "active" : ""} ${isOwned(c) || rose ? "" : "unowned"}"
            style=${chromaStyle(c)}
            title=${c.name}
            disabled=${busy === c.id || frozen}
            onClick=${() => pickChroma(focused, c)}
          ></button>`
        )}
      </div>
    </div>`}
    <div class="skin-grid">
      ${skins.map((skin, index) => {
        const owned = isOwned(skin);
        const shown = targetSkin && targetSkin.id === skin.id;
        const usable = owned || rose;
        return html`<button
          key=${skin.id}
          class="skin ${shown ? "shown" : ""} ${usable ? "" : "locked"} ${busy === skin.id ? "busy" : ""}"
          disabled=${frozen}
          onClick=${() => pick(skin, index)}
        >
          <img loading="lazy" src=${asset(skin.tilePath)} alt="" />
          <div class="skin-name">${skin.name}</div>
          <div class="skin-badges">
            ${owned
              ? html`<span class="tag owned">Possédé</span>`
              : html`<span class="tag ${rose ? "rose" : ""}">${rose ? "🌹 Rose" : "🔒"}</span>`}
            ${skin.childSkins && skin.childSkins.length > 0 && html`<span class="tag">${skin.childSkins.length} chromas</span>`}
          </div>
        </button>`;
      })}
    </div>
  </div>`;
}
