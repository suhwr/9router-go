import { describe, expect, test } from 'bun:test'

import { escapeHtml, renderMarkdown, safeUrl } from './markdown'

describe('escapeHtml', () => {
  test('escapes the characters that would otherwise open a tag or attribute', () => {
    expect(escapeHtml('<a href="x">&\'</a>')).toBe('&lt;a href=&quot;x&quot;&gt;&amp;&#39;&lt;/a&gt;')
  })
})

describe('safeUrl', () => {
  test('keeps the schemes a link is allowed to carry', () => {
    expect(safeUrl('https://example.com/a')).toBe('https://example.com/a')
    expect(safeUrl('http://example.com/a')).toBe('http://example.com/a')
    expect(safeUrl('mailto:someone@example.com')).toBe('mailto:someone@example.com')
  })

  test('keeps a relative path, a rooted path and a fragment', () => {
    expect(safeUrl('docs/page.md')).toBe('docs/page.md')
    expect(safeUrl('./docs/page.md')).toBe('./docs/page.md')
    expect(safeUrl('/dashboard/playground')).toBe('/dashboard/playground')
    expect(safeUrl('#section')).toBe('#section')
  })

  test('drops a URL whose scheme is not http, https or mailto', () => {
    expect(safeUrl('javascript:alert(1)')).toBeNull()
    expect(safeUrl('JaVaScRiPt:alert(1)')).toBeNull()
    expect(safeUrl('data:text/html,<script>alert(1)</script>')).toBeNull()
    expect(safeUrl('vbscript:msgbox(1)')).toBeNull()
  })

  test('drops a script URL whose scheme is broken by a control character', () => {
    // A browser ignores the tab, so `java\tscript:` is a script URL.
    expect(safeUrl('java\tscript:alert(1)')).toBeNull()
    expect(safeUrl('java\nscript:alert(1)')).toBeNull()
  })

  test('drops a protocol-relative URL, which names another origin', () => {
    expect(safeUrl('//evil.example.com/x')).toBeNull()
  })

  test('drops an empty URL', () => {
    expect(safeUrl('')).toBeNull()
    expect(safeUrl('   ')).toBeNull()
  })
})

describe('renderMarkdown', () => {
  test('renders bold, italic and inline code as markup', () => {
    const html = renderMarkdown('**bold** and *italic* and `code`')
    expect(html).toContain('<strong>bold</strong>')
    expect(html).toContain('<em>italic</em>')
    expect(html).toContain('<code>code</code>')
  })

  test('renders a list and a heading', () => {
    const html = renderMarkdown('## Title\n\n- one\n- two')
    expect(html).toContain('<h2>Title</h2>')
    expect(html).toContain('<li>one</li>')
  })

  test('escapes raw HTML instead of running it', () => {
    const html = renderMarkdown('<img src=x onerror="alert(1)">')
    expect(html).not.toContain('<img')
    expect(html).toContain('&lt;img')
  })

  test('escapes an inline script tag', () => {
    const html = renderMarkdown('before <script>alert(1)</script> after')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  test('drops a javascript: link but keeps its text', () => {
    const html = renderMarkdown('[click me](javascript:alert(1))')
    expect(html).not.toContain('javascript:')
    expect(html).toContain('click me')
  })

  test('keeps an ordinary link and marks it as an external target', () => {
    const html = renderMarkdown('[docs](https://example.com/docs)')
    expect(html).toContain('href="https://example.com/docs"')
    expect(html).toContain('rel="noopener noreferrer"')
  })

  test('does not embed a data: image', () => {
    const html = renderMarkdown('![alt](data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=)')
    expect(html).not.toContain('<img')
    expect(html).toContain('alt')
  })

  test('embeds an http image', () => {
    const html = renderMarkdown('![alt](https://example.com/a.png)')
    expect(html).toContain('<img src="https://example.com/a.png"')
    expect(html).toContain('alt="alt"')
  })

  test('leaves plain text alone', () => {
    const html = renderMarkdown('just words')
    expect(html).toContain('just words')
  })

  test('hardens a changelog-shaped input carrying raw HTML and a script link', () => {
    const html = renderMarkdown('<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))')
    expect(html).not.toContain('<img')
    expect(html).not.toContain('javascript:')
    expect(html).not.toContain('<a')
    expect(html).toContain('&lt;img')
    expect(html).toContain('<p>x</p>')
  })
})

describe('renderMarkdown (playground cards)', () => {
  test('renders GFM tables inside a scrollable wrapper', () => {
    const html = renderMarkdown('| Model | Speed |\n|---|---:|\n| Claude | 90 |\n| Gemini | 140 |')
    expect(html).toContain('<div class="pg-table-wrap"><table>')
    expect(html).toContain('<thead>')
    expect(html).toContain('<td>Claude</td>')
    expect(html).toContain('<td align="right">140</td>')
  })

  test('renders fenced code blocks with language badge and copy trigger', () => {
    const html = renderMarkdown('```go\nfmt.Println("hi")\n```')
    expect(html).toContain('pg-code-card')
    expect(html).toContain('pg-code-lang">go</span>')
    expect(html).toContain('data-pg-copy="1"')
    expect(html).toContain('fmt.Println(&quot;hi&quot;)')
  })

  test('escapes raw HTML and strips unsafe javascript: links', () => {
    const htmlScript = renderMarkdown('<script>alert(1)</script>')
    expect(htmlScript).not.toContain('<script>')
    expect(htmlScript).toContain('&lt;script&gt;')

    const htmlLink = renderMarkdown('Click [here](javascript:alert(2)) safely')
    expect(htmlLink).not.toContain('javascript:')
    expect(htmlLink).not.toContain('<a ')
    expect(htmlLink).toContain('here')

    const safeLink = renderMarkdown('Visit [docs](https://example.com)')
    expect(safeLink).toContain('href="https://example.com"')
    expect(safeLink).toContain('rel="noopener noreferrer"')
  })

  test('preserves plain single-paragraph text verbatim inside <p>', () => {
    const html = renderMarkdown('Go coordinates goroutines with channels and happens-before edges.')
    expect(html.trim()).toBe('<p>Go coordinates goroutines with channels and happens-before edges.</p>')
  })
})

describe('renderMarkdown images', () => {
  test('embeds a base64 raster data: image (inline generated images)', () => {
    const html = renderMarkdown('![gen](data:image/png;base64,iVBORw0KGgo=)')
    expect(html).toContain('<img src="data:image/png;base64,iVBORw0KGgo="')
  })
})
