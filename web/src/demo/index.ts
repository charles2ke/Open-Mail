// The demo runs the web interface without a server: requests to /api are
// answered in the browser from made-up sample data (see server.ts).

import { db, subscribe } from "./db";
import { HttpError } from "./http";
import { seed } from "./seed";
import { file, handle, upload } from "./server";

const isAPI = (url: URL) => url.origin === location.origin && url.pathname.startsWith("/api/");

function apiURL(input: string | URL | null | undefined): URL | null {
  if (input == null) return null;
  try {
    const url = new URL(String(input), location.origin);
    return isAPI(url) ? url : null;
  } catch {
    return null;
  }
}

/** The blob: URL of a file of the demo's API, or null when there is none. */
function fileURL(url: URL): { href: string; filename: string; download: boolean } | null {
  try {
    const f = file(url);
    if (!f) return null;
    const href = URL.createObjectURL(f.blob);
    // Long enough for a new tab or a download to load it.
    window.setTimeout(() => URL.revokeObjectURL(href), 60_000);
    return { href, filename: f.filename, download: f.download };
  } catch (err) {
    if (err instanceof HttpError) return null;
    throw err;
  }
}

function patchFetch() {
  const realFetch = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = apiURL(input instanceof Request ? input.url : input);
    if (!url) return realFetch(input, init);
    const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
    if (signal?.aborted) throw new DOMException("The operation was aborted.", "AbortError");
    const method = init?.method ?? (input instanceof Request ? input.method : "GET");
    const body = init?.body ?? (input instanceof Request && method !== "GET" ? await input.blob() : undefined);
    const res = await handle(method, url, body);
    if (signal?.aborted) throw new DOMException("The operation was aborted.", "AbortError");
    return res;
  };
}

/** Uploads use XMLHttpRequest for their progress; uploads to /api are stored in memory. */
function patchXHR() {
  const Real = window.XMLHttpRequest;
  class DemoXHR extends Real {
    #demo: URL | null = null;
    #aborted = false;

    open(method: string, url: string | URL, async = true, user?: string | null, password?: string | null) {
      this.#demo = apiURL(url);
      if (!this.#demo) super.open(method, url, async, user, password);
    }

    setRequestHeader(name: string, value: string) {
      if (!this.#demo) super.setRequestHeader(name, value);
    }

    send(body?: Document | XMLHttpRequestBodyInit | null) {
      if (!this.#demo) return super.send(body);
      const f = body instanceof FormData ? body.get("file") : null;
      const finish = (status: number, data: unknown) => {
        if (this.#aborted) return;
        Object.defineProperty(this, "status", { value: status, configurable: true });
        Object.defineProperty(this, "responseText", { value: JSON.stringify(data), configurable: true });
        Object.defineProperty(this, "readyState", { value: 4, configurable: true });
        this.dispatchEvent(new ProgressEvent("load"));
      };
      if (this.#demo.pathname !== "/api/uploads" || !(f instanceof File)) {
        window.setTimeout(() => finish(404, { error: "not found" }));
        return;
      }
      // Show the progress bar for a moment, as a real upload would.
      const total = f.size || 1;
      let step = 0;
      const tick = () => {
        if (this.#aborted) return;
        step++;
        this.upload.dispatchEvent(new ProgressEvent("progress", { lengthComputable: true, loaded: (total * step) / 4, total }));
        if (step < 4) {
          window.setTimeout(tick, 120);
          return;
        }
        if (!db.signedIn) return finish(401, { error: "not signed in" });
        try {
          finish(201, upload(f));
        } catch (err) {
          if (err instanceof HttpError) finish(err.status, { error: err.message });
          else throw err;
        }
      };
      window.setTimeout(tick, 120);
    }

    abort() {
      if (!this.#demo) return super.abort();
      if (this.#aborted) return;
      this.#aborted = true;
      this.dispatchEvent(new ProgressEvent("abort"));
    }
  }
  window.XMLHttpRequest = DemoXHR;
}

/** Live updates come from the in-memory data instead of the server's event stream. */
function patchEventSource() {
  const Real = window.EventSource;
  class DemoEventSource extends EventTarget {
    static readonly CONNECTING = 0;
    static readonly OPEN = 1;
    static readonly CLOSED = 2;
    readonly CONNECTING = 0;
    readonly OPEN = 1;
    readonly CLOSED = 2;
    readonly url: string;
    readonly withCredentials = false;
    readyState = 0;
    onopen: ((ev: Event) => unknown) | null = null;
    onmessage: ((ev: MessageEvent) => unknown) | null = null;
    onerror: ((ev: Event) => unknown) | null = null;
    #unsubscribe: () => void;

    constructor(url: string | URL) {
      super();
      this.url = String(url);
      this.#unsubscribe = subscribe((type, data) => {
        if (this.readyState !== 1) return;
        this.dispatchEvent(new MessageEvent(type, { data }));
      });
      window.setTimeout(() => {
        if (this.readyState !== 0) return;
        this.readyState = 1;
        const ev = new Event("open");
        this.onopen?.(ev);
        this.dispatchEvent(ev);
      });
    }

    close() {
      this.readyState = 2;
      this.#unsubscribe();
    }
  }
  window.EventSource = new Proxy(Real, {
    construct(target, args: [string | URL, EventSourceInit?]) {
      return apiURL(args[0]) ? new DemoEventSource(args[0]) : new target(...args);
    },
  });
}

/** Links to message sources, attachments and calendar exports open files made in the browser. */
function patchLinks() {
  const realOpen = window.open.bind(window);
  window.open = (url?: string | URL, target?: string, features?: string) => {
    const api = apiURL(url);
    if (!api) return realOpen(url, target, features);
    const f = fileURL(api);
    return f ? realOpen(f.href, target, features) : null;
  };

  const onClick = (e: MouseEvent) => {
    if (e.defaultPrevented || (e.type === "auxclick" && e.button !== 1)) return;
    const a = (e.target as Element | null)?.closest?.("a[href]");
    if (!(a instanceof HTMLAnchorElement)) return;
    const api = apiURL(a.getAttribute("href"));
    if (!api) return;
    e.preventDefault();
    const f = fileURL(api);
    if (!f) return;
    if (a.hasAttribute("download") || f.download) {
      const link = document.createElement("a");
      link.href = f.href;
      link.download = a.getAttribute("download") || f.filename;
      document.body.append(link);
      link.click();
      link.remove();
    } else {
      realOpen(f.href, "_blank");
    }
  };
  document.addEventListener("click", onClick, true);
  document.addEventListener("auxclick", onClick, true);

  // Pictures attached to messages show as previews.
  const images = new Map<string, string>();
  const fixImage = (img: HTMLImageElement) => {
    const src = img.getAttribute("src");
    const api = apiURL(src);
    if (!api || !src) return;
    let href = images.get(src);
    if (!href) {
      try {
        const f = file(api);
        if (!f) return;
        href = URL.createObjectURL(f.blob);
        images.set(src, href);
      } catch {
        return;
      }
    }
    img.src = href;
  };
  new MutationObserver((records) => {
    for (const r of records) {
      if (r.type === "attributes" && r.target instanceof HTMLImageElement) fixImage(r.target);
      r.addedNodes.forEach((n) => {
        if (n instanceof HTMLImageElement) fixImage(n);
        else if (n instanceof Element) n.querySelectorAll("img").forEach(fixImage);
      });
    }
  }).observe(document.documentElement, { subtree: true, childList: true, attributes: true, attributeFilter: ["src"] });
}

/** A note that this is a demo, with a link to the project page. */
function showBanner() {
  const key = "titomail-demo-banner-closed";
  if (sessionStorage.getItem(key)) return;
  const home = new URL("../", new URL(import.meta.env.BASE_URL, location.origin)).pathname;
  // A strip above the app rather than a floating note, so that it never
  // covers the composer, toasts or other things at the bottom of the page.
  const style = document.createElement("style");
  style.textContent =
    "body{display:flex;flex-direction:column}#root{flex:1;min-height:0;height:auto}#root .app{height:100%}" +
    ".demo-note{flex:none;display:flex;gap:8px;align-items:center;justify-content:center;padding:4px 8px 4px 16px;" +
    "background:#202124;color:#fff;font:13px/1.4 system-ui,-apple-system,'Segoe UI',Roboto,sans-serif}" +
    ".demo-note a{color:#8ab4f8;white-space:nowrap}" +
    ".demo-note button{border:0;background:transparent;color:#fff;font-size:20px;line-height:1;cursor:pointer;padding:2px 8px}";
  const el = document.createElement("div");
  el.className = "demo-note";
  el.setAttribute("role", "note");
  const text = document.createElement("span");
  text.innerHTML =
    "<b>TitoMail demo</b> · sample data, nothing is really sent, and changes are lost when you reload. ";
  const link = document.createElement("a");
  link.href = home;
  link.textContent = "About TitoMail";
  text.append(link);
  const close = document.createElement("button");
  close.type = "button";
  close.textContent = "×";
  close.title = "Hide";
  close.setAttribute("aria-label", "Hide this note");
  close.onclick = () => {
    sessionStorage.setItem(key, "1");
    el.remove();
    style.remove();
  };
  el.append(text, close);
  document.head.append(style);
  document.body.prepend(el);
}

/**
 * Replaces the server with the in-browser demo. Call before the app starts;
 * returns false when the address is outside the demo, as GitHub Pages shows
 * the demo's page for every missing page of the site.
 */
export function installDemo(): boolean {
  const base = import.meta.env.BASE_URL;
  if (!(location.pathname + "/").startsWith(base)) {
    const home = new URL("../", new URL(base, location.origin)).pathname;
    document.title = "Page not found";
    document.body.style.cssText = "font:16px/1.5 system-ui,sans-serif;margin:15vh auto;max-width:32em;padding:0 16px";
    document.body.innerHTML = '<h1>Page not found</h1><p>There is nothing at this address. <a href="">Go to the project page</a> or <a href="">try the demo</a>.</p>';
    const [a, b] = document.body.querySelectorAll("a");
    a.href = home;
    b.href = base;
    return false;
  }
  seed();
  patchFetch();
  patchXHR();
  patchEventSource();
  patchLinks();
  showBanner();
  return true;
}
