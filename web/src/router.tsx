import { useSyncExternalStore, type AnchorHTMLAttributes, type MouseEvent } from "react";

// A tiny router on top of the History API. Routes are paths like
// /mail/inbox; builds served below a base path (such as the demo on GitHub
// Pages) keep that path in front of them in the address bar.

const base = import.meta.env.BASE_URL.replace(/\/$/, "");

/** The address in the address bar for a route path. */
export function withBase(to: string): string {
  return base + to;
}

/** The route path of the address bar, without the base path. */
export function currentPath(): string {
  const p = location.pathname;
  if (!base) return p;
  return p === base || p.startsWith(base + "/") ? p.slice(base.length) || "/" : p;
}

const listeners = new Set<() => void>();

function notify() {
  for (const l of listeners) l();
}

window.addEventListener("popstate", notify);

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  if (to === currentPath() + location.search) return;
  if (opts.replace) history.replaceState(null, "", withBase(to));
  else history.pushState(null, "", withBase(to));
  notify();
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

const snapshot = () => currentPath() + location.search;

export interface Location {
  path: string;
  segments: string[];
  query: URLSearchParams;
  href: string;
}

let cachedHref = "";
let cachedLocation: Location | null = null;

export function useLocation(): Location {
  const href = useSyncExternalStore(subscribe, snapshot);
  if (href !== cachedHref || !cachedLocation) {
    const url = new URL(href, location.origin);
    cachedHref = href;
    cachedLocation = {
      path: url.pathname,
      segments: url.pathname.split("/").filter(Boolean).map(decodeURIComponent),
      query: url.searchParams,
      href,
    };
  }
  return cachedLocation;
}

type LinkProps = AnchorHTMLAttributes<HTMLAnchorElement> & { to: string; replace?: boolean };

export function Link({ to, replace, onClick, ...rest }: LinkProps) {
  const handle = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e);
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    navigate(to, { replace });
  };
  return <a href={withBase(to)} onClick={handle} {...rest} />;
}
