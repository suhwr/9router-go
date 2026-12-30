/**
 * Markdown rendering for the dashboard, with the parts a model reply needs
 * and the parts an untrusted reply must not have.
 *
 * The text rendered here comes from a language model through an upstream
 * provider. It is untrusted input on the dashboard's own origin, where the
 * session cookie lives, so two things are not optional:
 *
 *   1. Raw HTML in the source is escaped and shown as text. A model that
 *      answers with `<img src=x onerror=...>` must not be able to run script
 *      in the operator's dashboard.
 *   2. A URL whose scheme is not http(s), mailto or a relative path is
 *      dropped. `[x](javascript:alert(1))` becomes the link text without a
 *      target, so a click cannot execute anything.
 *
 * `marked` itself does neither: it passes HTML through untouched and keeps
 * `javascript:` URLs. Both are handled by the renderer below.
 *
 * Fenced code renders as a card with a language badge and a copy trigger, and
 * tables are wrapped so a wide one scrolls instead of breaking the transcript.
 *
 * The instance is private to this module. The shared `marked` export is
 * configured globally by other components (the changelog and update modals),
 * and changing its options from here would change their output too.
 */

import { Marked, Renderer, type Tokens } from 'marked'

/** HTML-escapes a string for use in element content and quoted attributes. */
export function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

/**
 * A relative URL: a fragment, a rooted path, or a path with a `./`/`../`
 * prefix. Protocol-relative URLs (`//host/path`) are not relative — they
 * name another origin — so they are excluded.
 */
const RELATIVE_URL = /^(#|\/(?!\/)|\.\/|\.\.\/)/

/**
 * Control characters, which browsers ignore inside a URL: `java\tscript:x`
 * is a script URL to the browser even though it does not look like one.
 *
 * The characters are matched by code point rather than by a regular
 * expression, because a pattern that spells out control characters trips the
 * `no-control-regex` lint rule and reads as a mistake.
 */
function stripControlChars(text: string): string {
  let out = ''
  for (const char of text) {
    const code = char.codePointAt(0) ?? 0
    if (code < 0x20 || code === 0x7f) continue
    out += char
  }
  return out
}

/**
 * Returns the URL to use, or null when the URL must not be followed.
 */
export function safeUrl(raw: string): string | null {
  const url = stripControlChars(raw).trim()
  if (!url) return null
  if (RELATIVE_URL.test(url)) return url
  // Protocol-relative: `//host/path` names another origin, so it is not a
  // relative URL either.
  if (url.startsWith('//')) return null
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(url)
  // No scheme at all: an ordinary relative path such as `docs/page.md`.
  if (!scheme) return url
  const protocol = scheme[1].toLowerCase()
  if (protocol === 'http' || protocol === 'https' || protocol === 'mailto') return url
  return null
}

/**
 * An image source that is safe to embed: an http(s) URL, or a base64 raster
 * `data:` image (generated images arrive inline). SVG is never embedded from
 * a `data:` URL, since it can carry script.
 */
function isSafeImageUrl(href: string): boolean {
  const trimmed = stripControlChars(href).trim()
  if (/^data:image\/(png|jpeg|jpg|webp|gif);base64,/i.test(trimmed)) return true
  const safe = safeUrl(trimmed)
  return !!safe && /^https?:\/\//i.test(safe)
}

const baseRenderer = new Renderer()
const parser = new Marked({ gfm: true, breaks: true })

parser.use({
  renderer: {
    html({ text }: Tokens.HTML | Tokens.Tag): string {
      return escapeHtml(text)
    },
    code({ text, lang }: Tokens.Code): string {
      const cleanLang = (lang || '').trim().split(/\s+/)[0].replace(/[^a-zA-Z0-9_+#.-]/g, '')
      const label = cleanLang || 'text'
      const langClass = cleanLang ? ` class="language-${escapeHtml(cleanLang)}"` : ''
      return (
        `<div class="pg-code-card">` +
        `<div class="pg-code-head">` +
        `<span class="pg-code-lang">${escapeHtml(label)}</span>` +
        `<button type="button" class="pg-code-copy" data-pg-copy="1">Copy</button>` +
        `</div>` +
        `<pre class="pg-code-pre"><code${langClass}>${escapeHtml(text)}</code></pre>` +
        `</div>`
      )
    },
    table(this: Renderer, token: Tokens.Table): string {
      baseRenderer.parser = this.parser
      return `<div class="pg-table-wrap">${baseRenderer.table(token)}</div>`
    },
    link(this: Renderer, { href, title, tokens }: Tokens.Link): string {
      const body = this.parser.parseInline(tokens)
      const safe = href ? safeUrl(href) : null
      if (!safe) {
        return body
      }
      const titleAttr = title ? ` title="${escapeHtml(title)}"` : ''
      return `<a href="${escapeHtml(safe)}" target="_blank" rel="noopener noreferrer"${titleAttr}>${body}</a>`
    },
    image({ href, title, text }: Tokens.Image): string {
      if (!href || !isSafeImageUrl(href)) {
        return escapeHtml(text || '')
      }
      href = stripControlChars(href).trim()
      const altAttr = escapeHtml(text || 'image')
      const titleAttr = title ? ` title="${escapeHtml(title)}"` : ''
      return `<img src="${escapeHtml(href)}" alt="${altAttr}"${titleAttr} class="pg-md-img" loading="lazy" referrerpolicy="no-referrer" />`
    },
  },
})

/**
 * Renders GFM Markdown (headings, tables, lists, task lists, blockquotes,
 * links, inline code, and fenced code blocks) into XSS-safe HTML for the
 * Playground transcript.
 */
export function renderMarkdown(source: string): string {
  if (!source) return ''
  const out = parser.parse(source)
  return typeof out === 'string' ? out : ''
}
