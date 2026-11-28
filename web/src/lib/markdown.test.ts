import { describe, expect, it } from 'bun:test'
import { renderMarkdown } from './markdown'

describe('renderMarkdown', () => {
  it('renders GFM tables inside a scrollable wrapper', () => {
    const html = renderMarkdown('| Model | Speed |\n|---|---:|\n| Claude | 90 |\n| Gemini | 140 |')
    expect(html).toContain('<div class="pg-table-wrap"><table>')
    expect(html).toContain('<thead>')
    expect(html).toContain('<td>Claude</td>')
    expect(html).toContain('<td align="right">140</td>')
  })

  it('renders fenced code blocks with language badge and copy trigger', () => {
    const html = renderMarkdown('```go\nfmt.Println("hi")\n```')
    expect(html).toContain('pg-code-card')
    expect(html).toContain('pg-code-lang">go</span>')
    expect(html).toContain('data-pg-copy="1"')
    expect(html).toContain('fmt.Println(&quot;hi&quot;)')
  })

  it('escapes raw HTML and strips unsafe javascript: links', () => {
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

  it('preserves plain single-paragraph text verbatim inside <p>', () => {
    const html = renderMarkdown('Go coordinates goroutines with channels and happens-before edges.')
    expect(html.trim()).toBe('<p>Go coordinates goroutines with channels and happens-before edges.</p>')
  })
})
