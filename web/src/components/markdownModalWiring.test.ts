/**
 * Components that render markdown into {@html} must go through lib/markdown
 * (escapes raw HTML, drops script URLs) and must never touch the global marked
 * instance; the hardening contract itself is unit-tested in
 * web/src/lib/markdown.test.ts.
 */

import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, test } from 'bun:test'

function walkSvelte(dir: string): string[] {
  const out: string[] = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      out.push(...walkSvelte(full))
    } else if (entry.endsWith('.svelte')) {
      out.push(full)
    }
  }
  return out
}

for (const file of ['ChangelogModal.svelte', 'UpdateModal.svelte', 'JailbreakView.svelte']) {
  describe(`${file} markdown wiring`, () => {
    const source = readFileSync(join(import.meta.dirname, file), 'utf8')

    test('renders through lib/markdown, not the global marked instance', () => {
      expect(source).toContain("from '../lib/markdown'")
      expect(source).toContain('renderMarkdown(')
      expect(source).not.toContain('marked.parse')
      expect(source).not.toContain('marked.setOptions')
      expect(source).not.toContain("from 'marked'")
    })
  })
}

describe('no raw marked usage in any Svelte component', () => {
  const files = walkSvelte(import.meta.dirname)
  test('every .svelte file avoids marked.parse / marked.setOptions', () => {
    const offenders: string[] = []
    for (const full of files) {
      const source = readFileSync(full, 'utf8')
      if (source.includes('marked.parse') || source.includes('marked.setOptions') || source.includes("from 'marked'")) {
        offenders.push(full)
      }
    }
    expect(offenders).toEqual([])
  })
})
