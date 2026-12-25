// Only the platform entrypoint uses this module. Never instrument service
// bindings or look inside arbitrary worker streams.
const maxBytes = 512 * 1024;
const secureCookieName = "__Host-krun-site-bar";
const plainCookieName = "krun-site-bar";
const skipHeaders = [
  "content-encoding",
  "content-range",
  "content-disposition",
  "content-digest",
  "digest",
  "repr-digest",
  "content-md5",
  "signature",
  "signature-input",
  "transfer-encoding",
];

export function cspBlocksInlineScript(value) {
  if (!value) return false;
  let scriptElem = null;
  let scriptSrc = null;
  let defaultSrc = null;
  for (const part of String(value).split(";")) {
    const trimmed = part.trim();
    if (!trimmed) continue;
    const space = trimmed.search(/\s/);
    const name = (space < 0 ? trimmed : trimmed.slice(0, space)).toLowerCase();
    const tokens = space < 0 ? "" : trimmed.slice(space + 1).trim();
    if (name === "script-src-elem" && scriptElem === null) scriptElem = tokens;
    else if (name === "script-src" && scriptSrc === null) scriptSrc = tokens;
    else if (name === "default-src" && defaultSrc === null) defaultSrc = tokens;
  }
  const effective = scriptElem ?? scriptSrc ?? defaultSrc;
  if (effective === null) return false;
  const parts = effective.split(/\s+/).filter(Boolean);
  const hasUnsafeInline = parts.some((t) => /^'unsafe-inline'$/i.test(t));
  const hasNonceOrHash = parts.some((t) =>
    /^'(?:nonce-|sha256-|sha384-|sha512-|strict-dynamic')/i.test(t),
  );
  return !hasUnsafeInline || hasNonceOrHash;
}

export function stripSiteBarCookie(headers) {
  const raw = headers.get("cookie");
  if (!raw || (!raw.includes(secureCookieName + "=1") && !raw.includes(plainCookieName + "=1"))) {
    return false;
  }
  const pairs = raw.split(";");
  const rest = pairs.filter((pair) => {
    const trimmed = pair.trim();
    return trimmed !== secureCookieName + "=1" && trimmed !== plainCookieName + "=1";
  });
  if (rest.length === pairs.length) return false;
  const value = rest.join(";").trim();
  if (value) headers.set("cookie", value);
  else headers.delete("cookie");
  return true;
}

export function isSiteBarNavigation(request) {
  return (
    request.method === "GET" &&
    request.headers.get("sec-fetch-dest") === "document" &&
    request.headers.get("sec-fetch-mode") === "navigate" &&
    !request.headers.has("range") &&
    !request.headers.has("upgrade") &&
    !/\bno-transform\b/i.test(request.headers.get("cache-control") || "")
  );
}

// Serialized into a classic script. No imports, window properties, document
// styles, third-party requests, event overrides or framework hooks.
// Dual mode:
// - If the page explicitly reserves <div data-krun-site-bar hidden></div>,
//   render the 40px full-width top bar (manual close only, no layout-shift auto-hide).
// - Otherwise, mount a lightweight floating pill on document.documentElement
//   (never touching document.body) using Closed Shadow DOM + Popover Top Layer,
//   with corner collision avoidance and hover/background-paused auto-fade.
function mountSiteBar(seconds, guide, secureCookie, plainCookie) {
  try {
    document.currentScript?.remove();
    if (
      window.top !== window ||
      !document.documentElement ||
      !("adoptedStyleSheets" in Document.prototype)
    )
      return;

    const dismissed = () =>
      document.cookie.split(";").some((pair) => {
        const t = pair.trim();
        return t === secureCookie + "=1" || t === plainCookie + "=1";
      });
    if (dismissed()) return;

    const writeDismissCookie = () => {
      try {
        if (location.protocol === "https:") {
          document.cookie = secureCookie + "=1; Path=/; Max-Age=34560000; Secure; SameSite=Lax";
        } else {
          document.cookie = plainCookie + "=1; Path=/; Max-Age=34560000; SameSite=Lax";
        }
      } catch {
        /* Closing must work even when cookies are unavailable. */
      }
    };

    const mountTopBar = (slot) => {
      const shadow = slot.attachShadow({ mode: "closed" });
      const sheet = new CSSStyleSheet();
      sheet.replaceSync(`
        :host { all:initial; display:block; background:#191c20; color:#d4d8de;
          font:13px/1.4 system-ui,sans-serif; direction:ltr; }
        :host([hidden]) { display:none !important }
        div { display:flex; align-items:center; width:var(--krun-bar-width,min(1120px,91%));
          margin:auto; gap:12px; min-height:40px }
        a { display:flex; align-items:center; gap:6px; flex:1; color:inherit;
          text-decoration:none; min-height:40px }
        b { color:white; letter-spacing:.04em }
        i { font:bold italic 21px/1 system-ui; color:#ff9324 }
        strong { margin-left:auto; color:#ffcf69; font-weight:600; white-space:nowrap }
        a:hover strong { text-decoration:underline; text-underline-offset:4px }
        button { color:#d4d8de; font:22px/1 system-ui; background:none; border:0; cursor:pointer;
          padding:0; width:40px; height:40px; margin-right:-8px; flex:none }
        button:hover { background:#ffffff18; color:white }
        :focus-visible { outline:2px solid #ffcf69; outline-offset:-3px }
        @media(max-width:420px){ div { gap:2px } a { gap:4px; font-size:12px } }
        @media print { :host { display:none !important } }
      `);
      shadow.adoptedStyleSheets = [sheet];
      const row = document.createElement("div");
      row.innerHTML =
        '<a target="_blank" rel="noopener noreferrer"><i aria-hidden="true">K</i><span>本站由 <b>KRUN</b> 搭建</span><strong>我也想建站 ↗</strong></a><button type="button" aria-label="关闭当前域名的 KRUN 顶栏" title="在此域名不再显示">×</button>';
      row.querySelector("a").href = guide;
      shadow.append(row);
      const close = () => {
        window.removeEventListener("pageshow", onShow);
        slot.hidden = true;
      };
      const onShow = () => {
        try {
          if (dismissed()) close();
        } catch {
          close();
        }
      };
      row.querySelector("button").onclick = () => {
        close();
        writeDismissCookie();
      };
      if (dismissed() || document.fullscreenElement) return;
      slot.hidden = false;
      window.addEventListener("pageshow", onShow);
    };

    const hasCornerConflict = (side) => {
      if (innerWidth < 260 || innerHeight < 200) return true;
      const y = innerHeight - 34;
      const xs =
        side === "right"
          ? [innerWidth - 24, innerWidth - 100, innerWidth - 176]
          : [24, 100, 176];
      const interactiveSelector =
        'a,button,input,select,textarea,[role="button"],[role="link"],[tabindex]:not([tabindex="-1"])';
      for (const x of xs) {
        if (x < 0 || x > innerWidth) continue;
        for (const el of document.elementsFromPoint(x, y)) {
          if (!el || el === document.documentElement || el === document.body) continue;
          if (el.matches?.(interactiveSelector) || el.closest?.(interactiveSelector)) return true;
          const pos = getComputedStyle(el).position;
          if (pos === "fixed" || pos === "sticky") return true;
        }
      }
      return false;
    };

    const mountPill = () => {
      if (dismissed() || document.fullscreenElement) return;
      let side = null;
      if (!hasCornerConflict("right")) side = "right";
      else if (!hasCornerConflict("left")) side = "left";
      if (!side) return;

      const host = document.createElement("krun-site-badge");
      host.setAttribute("popover", "manual");
      const inset = side === "right" ? "auto 16px 16px auto" : "auto auto 16px 16px";
      host.style.cssText =
        "position:fixed;inset:" +
        inset +
        ";margin:0;padding:0;border:0;background:transparent;overflow:visible;z-index:2147483647;";

      const shadow = host.attachShadow({ mode: "closed" });
      const sheet = new CSSStyleSheet();
      const posRule = side === "right" ? "right:16px;left:auto;" : "left:16px;right:auto;";
      const mobilePosRule = side === "right" ? "right:12px;" : "left:12px;";
      sheet.replaceSync(`
        :host {
          all: initial;
          position: fixed;
          bottom: 16px;
          ${posRule}
          z-index: 2147483647;
          font: 12.5px/1.2 system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
          direction: ltr;
        }
        .pill {
          position: relative;
          display: inline-flex;
          align-items: center;
          gap: 8px;
          height: 36px;
          padding: 0 6px 0 12px;
          border-radius: 999px;
          background: rgba(25, 28, 32, 0.94);
          backdrop-filter: blur(10px);
          -webkit-backdrop-filter: blur(10px);
          color: #d4d8de;
          border: 1px solid rgba(255, 255, 255, 0.14);
          box-shadow: 0 8px 24px rgba(0, 0, 0, 0.24), 0 2px 6px rgba(0, 0, 0, 0.14);
          overflow: hidden;
          transition: transform 0.18s ease, box-shadow 0.18s ease, opacity 0.3s ease;
        }
        .pill.fading { opacity: 0; pointer-events: none; transform: translateY(6px); }
        .pill:hover {
          transform: translateY(-1px);
          box-shadow: 0 10px 28px rgba(0, 0, 0, 0.3), 0 2px 8px rgba(0, 0, 0, 0.16);
        }
        a { display: inline-flex; align-items: center; gap: 6px; color: inherit;
          text-decoration: none; white-space: nowrap; }
        .logo { font: 800 italic 17px/1 system-ui, sans-serif; color: #ff9324; margin-right: 1px; }
        .brand { color: #ffffff; font-weight: 600; letter-spacing: 0.03em; }
        .sep { width: 1px; height: 12px; background: rgba(255, 255, 255, 0.18); margin: 0 2px; }
        .cta { color: #ffcf69; font-weight: 600; }
        a:hover .cta { text-decoration: underline; text-underline-offset: 3px; }
        button {
          display: inline-flex; align-items: center; justify-content: center;
          width: 24px; height: 24px; border: 0; border-radius: 999px;
          background: transparent; color: #9aa2ae; font: 16px/1 system-ui, sans-serif;
          cursor: pointer; padding: 0; transition: background 0.15s ease, color 0.15s ease;
        }
        button:hover { background: rgba(255, 255, 255, 0.14); color: #ffffff; }
        :focus-visible { outline: 2px solid #ffcf69; outline-offset: -2px; }
        .progress {
          position: absolute; left: 0; bottom: 0; height: 2px; width: 100%;
          background: linear-gradient(90deg, #ff9324, #ffcf69);
          opacity: 0.75; transform-origin: left;
        }
        @media (max-width: 420px) {
          :host { bottom: 12px; ${mobilePosRule} }
          .pill { height: 34px; padding: 0 5px 0 10px; gap: 6px; font-size: 12px; }
          .text-prefix { display: none; }
        }
        @media print { :host { display: none !important; } }
      `);
      shadow.adoptedStyleSheets = [sheet];
      const wrap = document.createElement("div");
      wrap.className = "pill";
      wrap.setAttribute("role", "region");
      wrap.setAttribute("aria-label", "KRUN 品牌标识");
      wrap.innerHTML =
        '<a target="_blank" rel="noopener noreferrer"><span class="logo" aria-hidden="true">K</span><span><span class="text-prefix">由 </span><span class="brand">KRUN</span> 搭建</span><span class="sep" aria-hidden="true"></span><span class="cta">我也想建站 ↗</span></a><button type="button" aria-label="关闭当前域名的 KRUN 标识" title="在此域名不再显示">×</button><div class="progress" aria-hidden="true"></div>';
      wrap.querySelector("a").href = guide;
      shadow.append(wrap);

      const bar = wrap.querySelector(".progress");
      const closeBtn = wrap.querySelector("button");
      const durationMs = seconds * 1000;
      let remaining = durationMs;
      let lastTick = performance.now();
      let paused = false;
      let closed = false;
      let rafId = 0;

      const cleanup = () => {
        if (closed) return;
        closed = true;
        cancelAnimationFrame(rafId);
        window.removeEventListener("pageshow", onShow);
        document.removeEventListener("visibilitychange", onVis);
        wrap.classList.add("fading");
        setTimeout(() => {
          try {
            host.remove();
          } catch {}
        }, 300);
      };

      const onShow = () => {
        try {
          if (dismissed()) cleanup();
        } catch {
          cleanup();
        }
      };
      const onVis = () => {
        if (!document.hidden) lastTick = performance.now();
      };

      const tick = (now) => {
        if (closed) return;
        if (!paused && !document.hidden) {
          remaining -= now - lastTick;
          bar.style.transform = "scaleX(" + Math.max(0, remaining / durationMs) + ")";
          if (remaining <= 0) {
            cleanup();
            return;
          }
        }
        lastTick = now;
        rafId = requestAnimationFrame(tick);
      };

      wrap.addEventListener("mouseenter", () => {
        paused = true;
      });
      wrap.addEventListener("mouseleave", () => {
        paused = false;
        lastTick = performance.now();
      });
      wrap.addEventListener("focusin", () => {
        paused = true;
      });
      wrap.addEventListener("focusout", () => {
        paused = false;
        lastTick = performance.now();
      });
      closeBtn.addEventListener("click", () => {
        writeDismissCookie();
        cleanup();
      });

      document.documentElement.append(host);
      try {
        host.showPopover();
      } catch {
        /* Fallback to fixed positioning when Popover API is unavailable. */
      }
      window.addEventListener("pageshow", onShow);
      document.addEventListener("visibilitychange", onVis);
      rafId = requestAnimationFrame(tick);
    };

    const start = () => {
      try {
        if (dismissed()) return;
        const slot = document.querySelector("div[data-krun-site-bar][hidden]:empty");
        if (slot) mountTopBar(slot);
        else if (!document.querySelector("[data-krun-site-bar],krun-site-badge")) mountPill();
      } catch {
        /* Unsupported APIs or blocked storage leave the site alone. */
      }
    };

    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", start, { once: true });
    } else {
      start();
    }
  } catch {
    /* Unsupported APIs or blocked storage leave the site alone. */
  }
}

function snippet(env, policy) {
  if (!policy || policy.disabled) return null;
  const seconds = Number(policy.auto_hide_seconds || env.SITE_BAR_SECONDS) || 30;
  const guide = new URL(
    policy.guide_url || env.SITE_BAR_GUIDE || "https://github.com/krun-dev/krun",
  );
  if (
    !Number.isInteger(seconds) ||
    seconds < 1 ||
    seconds > 86400 ||
    !["https:", "http:"].includes(guide.protocol)
  )
    return null;
  const args = JSON.stringify([seconds, guide.href, secureCookieName, plainCookieName]).replaceAll(
    "<",
    "\\u003c",
  );
  return (
    "<script data-krun-site-bar-loader>(" + mountSiteBar.toString() + ")(..." + args + ");</script>"
  );
}

// A Worker can misreport or omit Content-Length. Keep a strict byte budget and
// avoid waiting indefinitely if it actually supplied a slow stream.
async function boundedCopy(response, size) {
  const reader = response.clone().body.getReader();
  let timer;
  const timeout = new Promise((resolve) => {
    timer = setTimeout(() => resolve(null), 150);
  });
  try {
    const budget = size === null ? maxBytes : size;
    const chunks = [];
    let used = 0;
    for (;;) {
      const chunk = await Promise.race([reader.read(), timeout]);
      if (!chunk) return null;
      if (chunk.done) {
        if (used === 0) return null;
        if (size !== null && used !== size) return null;
        const bytes = new Uint8Array(used);
        let offset = 0;
        for (const c of chunks) {
          bytes.set(c, offset);
          offset += c.byteLength;
        }
        return bytes;
      }
      if (chunk.value.byteLength > budget - used) return null;
      chunks.push(chunk.value);
      used += chunk.value.byteLength;
    }
  } finally {
    clearTimeout(timer);
    reader.cancel().catch(() => {});
  }
}

// Never send a partial rewrite. Inspect a bounded copy and accept the output
// only if it consists of the original bytes with one insertion.
export async function siteBarResponse(env, response, size, policy = {}) {
  try {
    const h = response.headers;
    const validSize =
      size === null || (Number.isSafeInteger(size) && size > 0 && size <= maxBytes);
    if (
      response.status !== 200 ||
      !response.body ||
      !validSize ||
      skipHeaders.some((name) => h.has(name)) ||
      cspBlocksInlineScript(h.get("content-security-policy")) ||
      cspBlocksInlineScript(h.get("content-security-policy-report-only")) ||
      !/^text\/html(?:\s*;\s*charset\s*=\s*"?utf-8"?)?\s*$/i.test(h.get("content-type") || "") ||
      /\b(?:no-transform|immutable)\b/i.test(h.get("cache-control") || "")
    )
      return response;
    const script = snippet(env, policy);
    if (!script) return response;
    const bytes = await boundedCopy(response, size);
    if (!bytes) return response;
    const decoder = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });
    const original = decoder.decode(bytes);
    if (
      !/<\/body\s*>/i.test(original) ||
      /krun-site-bar-loader|krun-bar\.js|<krun-site-bar\b|<krun-site-badge\b|\bkrun-bar\b/i.test(
        original,
      )
    )
      return response;
    let skip = false;
    let bodies = 0;
    const parser = new HTMLRewriter()
      .on("meta", {
        element(el) {
          const charset = el.getAttribute("charset");
          const equiv = el.getAttribute("http-equiv");
          if (charset && !/^utf-8$/i.test(charset)) {
            skip = true;
          } else if (equiv) {
            if (/content-type|refresh/i.test(equiv)) {
              skip = true;
            } else if (
              /content-security-policy/i.test(equiv) &&
              cspBlocksInlineScript(el.getAttribute("content"))
            ) {
              skip = true;
            }
          }
        },
      })
      .on("body", {
        element(el) {
          bodies++;
          el.onEndTag((tag) => tag.before(script, { html: true }));
        },
      });
    const output = await parser.transform(new Response(bytes)).arrayBuffer();
    if (skip || bodies !== 1) return response;
    const result = decoder.decode(output);
    const at = result.indexOf(script);
    if (at < 0 || result.slice(0, at) + result.slice(at + script.length) !== original)
      return response;
    const headers = new Headers(h);
    for (const key of [
      "etag",
      "last-modified",
      "content-length",
      "accept-ranges",
      "expires",
      "surrogate-control",
      "cdn-cache-control",
      "cloudflare-cdn-cache-control",
    ])
      headers.delete(key);
    const hadNoStore = /\bno-store\b/i.test(h.get("cache-control") || "");
    headers.set("cache-control", hadNoStore ? "private, no-store" : "private, no-cache");
    const vary = headers.get("vary");
    if (!vary) headers.set("vary", "Cookie");
    else if (!/(?:^|,)\s*(?:\*|cookie)\s*(?:,|$)/i.test(vary)) headers.set("vary", `${vary}, Cookie`);
    const changed = new Response(output, { status: 200, statusText: response.statusText, headers });
    response.body.cancel().catch(() => {});
    return changed;
  } catch {
    return response;
  }
}
