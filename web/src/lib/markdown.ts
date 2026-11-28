import { Marked, Renderer, type Tokens } from 'marked'

function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function isSafeLinkUrl(href: string): boolean {
  const trimmed = href.trim()
  if (!trimmed) return false
  if (trimmed.startsWith('#') || trimmed.startsWith('/')) return true
  try {
    const parsed = new URL(trimmed)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' || parsed.protocol === 'mailto:'
  } catch {
    return false
  }
}

function isSafeImageUrl(href: string): boolean {
  const trimmed = href.trim()
  if (!trimmed) return false
  if (/^data:image\/(png|jpeg|jpg|webp|gif);base64,/i.test(trimmed)) return true
  try {
    const parsed = new URL(trimmed)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:'
  } catch {
    return false
  }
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
      if (!href || !isSafeLinkUrl(href)) {
        return body
      }
      const titleAttr = title ? ` title="${escapeHtml(title)}"` : ''
      return `<a href="${escapeHtml(href)}" target="_blank" rel="noopener noreferrer"${titleAttr}>${body}</a>`
    },
    image({ href, title, text }: Tokens.Image): string {
      if (!href || !isSafeImageUrl(href)) {
        return escapeHtml(text || '')
      }
      const altAttr = escapeHtml(text || 'image')
      const titleAttr = title ? ` title="${escapeHtml(title)}"` : ''
      return `<img src="${escapeHtml(href)}" alt="${altAttr}"${titleAttr} class="pg-md-img" loading="lazy" />`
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
