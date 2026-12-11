// Picking up a new TainerHub version in pages that are already open.
//
// Each build of the web UI loads one script whose file name carries a hash
// of its contents (/assets/index-<hash>.js), and the hub serves index.html
// uncached. So a page knows the hub has a newer UI when the script named in
// a fresh index.html isn't the one it loaded. A page that was in the
// background (a phone's home-screen app, another tab) reloads as soon as it
// comes back, unless something unsaved could be lost; then, and in a page
// someone is looking at, a banner offers Reload instead. Kept free of React
// so `npm test` can check it.

/** The entry script an index.html loads, e.g. "/assets/index-D8YF7Qnq.js". */
export function bundleOf(html: string): string | undefined {
  for (const m of html.matchAll(/<script\b[^>]*>/gi)) {
    const tag = m[0]
    if (!/\btype=["']?module\b/i.test(tag)) continue
    const src = /\bsrc=["']([^"']+)["']/i.exec(tag)?.[1]
    if (src) return src
  }
  return undefined
}

/** The script this page was loaded with, as written in its index.html. */
export function loadedBundle(doc: Pick<Document, 'querySelector'>): string | undefined {
  return doc.querySelector('script[type="module"][src]')?.getAttribute('src') ?? undefined
}

export type Plan = 'none' | 'reload' | 'banner'

/**
 * What to do after checking. returning: the page just came back from the
 * background. busy: reloading could lose something (see isBusy).
 * reloadedFor: the bundle this tab already reloaded to get, so a proxy or
 * browser still serving the old script can't cause a reload loop.
 */
export function plan(o: { loaded?: string; latest?: string; returning: boolean; busy: boolean; reloadedFor?: string | null }): Plan {
  if (!o.loaded || !o.latest || o.loaded === o.latest) return 'none'
  if (o.reloadedFor === o.latest) return 'banner'
  return o.returning && !o.busy ? 'reload' : 'banner'
}

/** Pages whose forms don't say whether they've been changed: treat them as unsaved. */
const FORM_PAGES = ['/containers/new', '/stacks/new']

/**
 * Whether reloading now could lose work: a page with registered unsaved
 * edits (the stack editor), a form page, someone typing, or a dialog with a
 * text field.
 */
export function isBusy(o: { path: string; unsaved: number; typing: boolean; dialogText: boolean }): boolean {
  return o.unsaved > 0 || FORM_PAGES.includes(o.path.replace(/\/+$/, '')) || o.typing || o.dialogText
}

/** Text-like fields: what someone may have typed into and not saved. */
export const TEXT_FIELDS = 'textarea, input:not([type]), input[type="text"], input[type="password"], input[type="number"], input[type="email"], input[type="url"], input[type="search"], input[type="tel"], [contenteditable="true"]'
