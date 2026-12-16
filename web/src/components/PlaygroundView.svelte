<script lang="ts">
  import { fade, fly, slide } from 'svelte/transition'
  import {
    AlertCircle,
    ArrowDown,
    Brain,
    Check,
    ChevronDown,
    Copy,
    Cpu,
    FileText,
    Image as ImageIcon,
    Key,
    Layers,
    Mic,
    Paperclip,
    Plus,
    RotateCcw,
    Search,
    Send,
    SlidersHorizontal,
    Square,
    Trash2,
    Upload,
    Video as VideoIcon,
    X,
  } from 'lucide-svelte'
  import { api, type APIKey, type Combo, type ProviderConnection, type ProviderNode } from '../api/client'
  import { copyToClipboard } from '../lib/clipboard'
  import { renderMarkdown } from '../lib/markdown'
  import { getModelModalities } from '../lib/modelModalities'
  import { matchesPrecomputedSearch, parseSearchQuery } from '../lib/modelSearchFilter'
  import { PROVIDER_CATALOG } from '../lib/providers'
  import ProviderArtwork from './providers/ProviderArtwork.svelte'
  import ModelModalityIcons from './shared/ModelModalityIcons.svelte'

  /**
   * The Playground: a full multimodal conversation workspace routed through
   * the gateway's production dispatch path (/api/playground/chat).
   *
   * Nothing is persisted to localStorage or sessionStorage: reloading starts
   * fresh, and the only server write is the usage row attributed to the chosen
   * API key (or global scope when none is selected).
   */

  interface Props {
    classes?: string
    connections?: ProviderConnection[]
    providerNodes?: ProviderNode[]
  }

  type MediaAttachmentKind = 'image' | 'pdf' | 'text' | 'audio' | 'video'

  interface MediaAttachment {
    id: string
    kind: MediaAttachmentKind
    name: string
    mimeType: string
    size: number
    /** Data URL for preview & wire encoding (image/pdf/audio/video). */
    dataUrl?: string
    /** Raw base64 payload for input_audio. */
    base64?: string
    /** Audio container format (mp3, wav, ogg, flac, m4a, webm). */
    audioFormat?: string
    /** Plain UTF-8 text content for code/text documents. */
    textContent?: string
  }

  interface Turn {
    id: number
    role: 'user' | 'assistant'
    content: string
    attachments?: MediaAttachment[]
    reasoning?: string
    pending?: boolean
    note?: string
    ms?: number
    model?: string
    tokens?: number | null
    finish?: string
  }

  interface CatalogEntry {
    id: string
    label: string
    providerKey: string
    providerName: string
    isCombo: boolean
    connected: boolean
    searchText: string
  }

  type ModalityFilter = 'all' | 'reasoning' | 'image' | 'doc' | 'audio' | 'video'

  let { classes = '', connections = [], providerNodes = [] }: Props = $props()

  // Model & session settings
  let modelId = $state('')
  let keyId = $state('')
  let systemPrompt = $state('')
  let temperature = $state<number | null>(null)
  let maxTokens = $state('')
  let reasoningEffort = $state('')
  let showSettings = $state(false)

  // Conversation state
  let prompt = $state('')
  let attachments = $state<MediaAttachment[]>([])
  let turns = $state<Turn[]>([])
  let nextTurnId = 1
  let streaming = $state(false)
  let error = $state('')
  let controller: AbortController | null = null
  let logEl: HTMLDivElement | null = $state(null)
  let composerEl: HTMLTextAreaElement | null = $state(null)
  let fileInputEl: HTMLInputElement | null = $state(null)
  let fileAccept = $state('image/*,application/pdf,audio/*,video/*,.txt,.md,.json,.csv,.yaml,.yml,.xml,.html,.css,.js,.ts,.py,.go,.rs,.sql,.sh,.log')

  // Scroll & media UI state
  let userScrolledUp = $state(false)
  let isDraggingFile = $state(false)
  let dragDepth = 0
  let attachMenuOpen = $state(false)
  let attachWrap: HTMLDivElement | null = $state(null)
  let lightboxImage = $state<{ src: string; alt: string } | null>(null)

  // Catalog & Model Browser state
  let keys = $state<APIKey[]>([])
  let combos = $state<Combo[]>([])
  let catalog = $state<string[]>([])
  let catalogLoaded = $state(false)
  let modelBrowserOpen = $state(false)
  let modelBrowserWrap: HTMLDivElement | null = $state(null)
  let browserSearchInput = $state('')
  let browserSearch = $state('')
  let browserSearchEl: HTMLInputElement | null = $state(null)
  let browserListEl: HTMLDivElement | null = $state(null)
  let browserScrollTop = $state(0)
  let browserProvider = $state<string>('__all__')
  let browserModality = $state<ModalityFilter>('all')
  let browserShowAllProviders = $state(false)

  const BROWSER_ROW_HEIGHT = 44
  const BROWSER_VIEWPORT_HEIGHT = 340
  const BROWSER_OVERSCAN = 5

  // Light debounce keeps typing completely fluid on low-end devices while
  // clearing immediately when the field is emptied.
  $effect(() => {
    const q = browserSearchInput
    if (!q.trim()) {
      browserSearch = ''
      return
    }
    const timer = setTimeout(() => {
      browserSearch = q
    }, 90)
    return () => clearTimeout(timer)
  })

  // Reset virtual scroll position when filters change or browser re-opens.
  $effect(() => {
    void browserSearch
    void browserProvider
    void browserModality
    if (modelBrowserOpen) {
      browserScrollTop = 0
      if (browserListEl) browserListEl.scrollTop = 0
    }
  })

  // Copy feedback
  let copiedKey = $state<string | null>(null)

  const MAX_ATTACHMENT_BYTES = 20 * 1024 * 1024 // 20 MB per file

  const SYSTEM_PRESETS = [
    { label: 'Concise', text: 'Be concise, clear, and direct. Use bullet points or tables when comparing options.' },
    { label: 'Code Reviewer', text: 'Act as a senior software engineer. Spot bugs, edge cases, and suggest clean, idiomatic fixes with code examples.' },
    { label: 'Table & Structured', text: 'Organize explanations clearly with headings, markdown tables, and concise takeaways.' },
    { label: 'Indonesian', text: 'Jawab dalam Bahasa Indonesia yang jelas, natural, dan terstruktur rapi.' },
  ]

  const STARTER_PROMPTS = [
    {
      title: 'Compare in a table',
      subtitle: 'Test rich markdown tables & formatting',
      body: 'Create a concise markdown comparison table of SQLite, PostgreSQL, and Redis covering use cases, strengths, and trade-offs.',
    },
    {
      title: 'Code & explanation',
      subtitle: 'Test syntax code blocks & reasoning',
      body: 'Write a clean Go function that implements a rate-limited worker pool with context cancellation, then briefly explain how it avoids goroutine leaks.',
    },
    {
      title: 'Summarize & structure',
      subtitle: 'Test headings, lists & clarity',
      body: 'Explain the key differences between streaming SSE, WebSockets, and gRPC in 3 structured sections with practical recommendations.',
    },
    {
      title: 'Inspect media or docs',
      subtitle: 'Attach an image, PDF, audio, or file below',
      body: 'Analyze the attached file carefully and summarize the key details in a structured list.',
    },
  ]

  const MODALITY_FILTERS: Array<{ id: ModalityFilter; label: string }> = [
    { id: 'all', label: 'All' },
    { id: 'reasoning', label: 'Reasoning' },
    { id: 'image', label: 'Image In' },
    { id: 'doc', label: 'Doc / PDF' },
    { id: 'audio', label: 'Audio' },
    { id: 'video', label: 'Video' },
  ]

  $effect(() => {
    if (keys.length > 0) return
    api.getApiKeys().then(
      (list) => (keys = Array.isArray(list) ? list : []),
      () => (keys = []),
    )
  })

  $effect(() => {
    if (catalogLoaded) return
    catalogLoaded = true
    api.getJailbreakModelCatalog().then(
      (res) => (catalog = Array.isArray(res.models) ? res.models : []),
      () => (catalog = []),
    )
    api.getCombos().then(
      (list) => (combos = Array.isArray(list) ? list.filter((c) => !c.kind || c.kind === 'llm') : []),
      () => (combos = []),
    )
  })

  // Close popovers on outside click / Escape
  $effect(() => {
    if (!modelBrowserOpen && !attachMenuOpen && !lightboxImage) return
    function onDocClick(e: MouseEvent) {
      const target = e.target as Node | null
      if (modelBrowserOpen && modelBrowserWrap && target && !modelBrowserWrap.contains(target)) {
        modelBrowserOpen = false
      }
      if (attachMenuOpen && attachWrap && target && !attachWrap.contains(target)) {
        attachMenuOpen = false
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        if (lightboxImage) lightboxImage = null
        else if (attachMenuOpen) attachMenuOpen = false
        else if (modelBrowserOpen) modelBrowserOpen = false
      }
    }
    document.addEventListener('click', onDocClick)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('click', onDocClick)
      document.removeEventListener('keydown', onKey)
    }
  })

  // Smart auto-scroll while streaming unless the user scrolled up
  $effect(() => {
    void turns.length
    void turns[turns.length - 1]?.content
    void turns[turns.length - 1]?.reasoning
    if (!userScrolledUp && logEl) {
      logEl.scrollTop = logEl.scrollHeight
    }
  })

  // Resolve provider prefix / id to friendly name and connection state via O(1) lookup map.
  let providerInfoIndex = $derived.by(() => {
    const connectedSet = new Set<string>()
    const catalogById = new Map<string, (typeof PROVIDER_CATALOG)[number]>()
    const nodeById = new Map<string, ProviderNode>()
    for (const p of PROVIDER_CATALOG) {
      catalogById.set(p.id, p)
    }
    for (const n of providerNodes) {
      if (n.id) nodeById.set(n.id, n)
    }

    for (const c of connections) {
      if (c.isActive !== 1) continue
      connectedSet.add(c.provider)
      const cat = catalogById.get(c.provider)
      if (cat?.alias) connectedSet.add(cat.alias)
      if (cat?.modelPrefix) connectedSet.add(cat.modelPrefix)
      const node = nodeById.get(c.provider)
      if (node?.prefix) connectedSet.add(node.prefix)
    }
    for (const p of PROVIDER_CATALOG) {
      if (p.noAuth) {
        connectedSet.add(p.id)
        if (p.alias) connectedSet.add(p.alias)
        if (p.modelPrefix) connectedSet.add(p.modelPrefix)
      }
    }

    const byPrefix = new Map<string, { key: string; name: string; connected: boolean }>()
    for (const p of PROVIDER_CATALOG) {
      const info = {
        key: p.id,
        name: p.name,
        connected:
          connectedSet.has(p.id) ||
          Boolean(p.alias && connectedSet.has(p.alias)) ||
          Boolean(p.noAuth),
      }
      byPrefix.set(p.id, info)
      if (p.alias) byPrefix.set(p.alias, info)
      if (p.modelPrefix) byPrefix.set(p.modelPrefix, info)
    }
    // Custom provider nodes take precedence over catalog entries on prefix match.
    for (const n of providerNodes) {
      if (!n.id) continue
      const info = {
        key: n.id,
        name: n.name || n.prefix || n.id,
        connected: connectedSet.has(n.id) || Boolean(n.prefix && connectedSet.has(n.prefix)),
      }
      byPrefix.set(n.id, info)
      if (n.prefix) byPrefix.set(n.prefix, info)
    }
    return { byPrefix, connectedSet }
  })

  function resolveProviderInfo(prefix: string): { key: string; name: string; connected: boolean } {
    if (!prefix) return { key: 'other', name: 'Other', connected: false }
    const hit = providerInfoIndex.byPrefix.get(prefix)
    if (hit) return hit
    return {
      key: prefix,
      name: prefix,
      connected: providerInfoIndex.connectedSet.has(prefix),
    }
  }

  let catalogEntries = $derived.by((): CatalogEntry[] => {
    const out: CatalogEntry[] = []
    const comboNames = new Set<string>()
    for (const c of combos) {
      if (!c.name) continue
      comboNames.add(c.name)
      out.push({
        id: c.name,
        label: c.name,
        providerKey: '__combos__',
        providerName: 'Combos',
        isCombo: true,
        connected: true,
        searchText: `${c.name}\0combos`.toLowerCase(),
      })
    }
    for (const m of catalog) {
      if (!m || comboNames.has(m)) continue
      const slash = m.indexOf('/')
      const prefix = slash > 0 ? m.slice(0, slash) : ''
      const bare = slash > 0 ? m.slice(slash + 1) : m
      const info = resolveProviderInfo(prefix)
      out.push({
        id: m,
        label: bare,
        providerKey: info.key,
        providerName: info.name,
        isCombo: false,
        connected: info.connected,
        searchText: `${m}\0${info.name}`.toLowerCase(),
      })
    }
    return out
  })

  let browserProviders = $derived.by(() => {
    if (!modelBrowserOpen) return []
    const map = new Map<string, { key: string; name: string; count: number; connected: boolean }>()
    for (const entry of catalogEntries) {
      if (entry.isCombo) continue
      const cur = map.get(entry.providerKey)
      if (cur) {
        cur.count += 1
      } else {
        map.set(entry.providerKey, {
          key: entry.providerKey,
          name: entry.providerName,
          count: 1,
          connected: entry.connected,
        })
      }
    }
    return [...map.values()].sort(
      (a, b) =>
        (b.connected ? 1 : 0) - (a.connected ? 1 : 0) ||
        a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }),
    )
  })
  // Mount only the connected providers by default: the catalog can span 150+
  // providers, and building a ProviderArtwork + button for every one of them
  // was the whole cost of opening the browser.
  let browserRailProviders = $derived.by(() => {
    if (browserShowAllProviders) return browserProviders
    const connected = browserProviders.filter((p) => p.connected)
    return connected.length > 0 ? connected : browserProviders.slice(0, 12)
  })

  let comboEntriesCount = $derived(catalogEntries.filter((e) => e.isCombo).length)

  let filteredBrowserEntries = $derived.by(() => {
    if (!modelBrowserOpen) return []
    const parsed = parseSearchQuery(browserSearch)
    const out: CatalogEntry[] = []
    for (let i = 0; i < catalogEntries.length; i++) {
      const entry = catalogEntries[i]
      if (browserProvider === '__combos__' && !entry.isCombo) continue
      if (
        browserProvider !== '__all__' &&
        browserProvider !== '__combos__' &&
        entry.providerKey !== browserProvider
      ) {
        continue
      }
      if (!parsed.isEmpty && !matchesPrecomputedSearch(entry.searchText, parsed)) {
        continue
      }
      if (browserModality !== 'all') {
        if (entry.isCombo) continue
        const mod = getModelModalities(entry.id)
        if (browserModality === 'reasoning' && !mod.reasoning) continue
        if (browserModality === 'image' && !mod.input.image) continue
        if (browserModality === 'doc' && !mod.input.doc) continue
        if (browserModality === 'audio' && !mod.input.audio) continue
        if (browserModality === 'video' && !mod.input.video) continue
      }
      out.push(entry)
    }
    return out
  })

  // Virtualized slice: at most ~18 rows live in the DOM regardless of catalog size.
  let virtualStart = $derived(
    Math.max(0, Math.floor(browserScrollTop / BROWSER_ROW_HEIGHT) - BROWSER_OVERSCAN),
  )
  let virtualEnd = $derived(
    Math.min(
      filteredBrowserEntries.length,
      Math.ceil((browserScrollTop + BROWSER_VIEWPORT_HEIGHT) / BROWSER_ROW_HEIGHT) + BROWSER_OVERSCAN,
    ),
  )
  let visibleBrowserEntries = $derived(filteredBrowserEntries.slice(virtualStart, virtualEnd))
  let virtualTotalHeight = $derived(filteredBrowserEntries.length * BROWSER_ROW_HEIGHT)
  let virtualOffsetY = $derived(virtualStart * BROWSER_ROW_HEIGHT)

  let browserScrollRaf: number | null = null
  function handleBrowserScroll(e: Event) {
    const target = e.currentTarget as HTMLDivElement
    const nextTop = target.scrollTop
    if (browserScrollRaf !== null) return
    browserScrollRaf = requestAnimationFrame(() => {
      browserScrollRaf = null
      browserScrollTop = nextTop
    })
  }

  // Quick-pick suggestions on empty state
  let quickPickModels = $derived.by(() => {
    const comboList = catalogEntries.filter((e) => e.isCombo).slice(0, 3)
    const connectedModels = catalogEntries
      .filter((e) => !e.isCombo && e.connected)
      .slice(0, Math.max(0, 6 - comboList.length))
    const fallback =
      comboList.length + connectedModels.length < 6
        ? catalogEntries
            .filter((e) => !e.isCombo && !e.connected)
            .slice(0, 6 - comboList.length - connectedModels.length)
        : []
    return [...comboList, ...connectedModels, ...fallback]
  })

  let activeModelModality = $derived(modelId.trim() ? getModelModalities(modelId.trim()) : null)
  let activeModelIsCombo = $derived(combos.some((c) => c.name === modelId.trim()))
  let activeModelProvider = $derived.by(() => {
    const trimmed = modelId.trim()
    if (!trimmed || activeModelIsCombo) return null
    const slash = trimmed.indexOf('/')
    if (slash <= 0) return null
    return resolveProviderInfo(trimmed.slice(0, slash))
  })

  let attachmentWarnings = $derived.by(() => {
    if (!activeModelModality || activeModelIsCombo || attachments.length === 0) return []
    const warns: string[] = []
    if (attachments.some((a) => a.kind === 'image') && !activeModelModality.input.image) {
      warns.push('image')
    }
    if (attachments.some((a) => a.kind === 'pdf') && !activeModelModality.input.doc) {
      warns.push('PDF')
    }
    if (attachments.some((a) => a.kind === 'audio') && !activeModelModality.input.audio) {
      warns.push('audio')
    }
    if (attachments.some((a) => a.kind === 'video') && !activeModelModality.input.video) {
      warns.push('video')
    }
    return warns
  })

  let hasCustomSettings = $derived(
    Boolean(
      keyId ||
        systemPrompt.trim() ||
        temperature !== null ||
        maxTokens.trim() ||
        reasoningEffort,
    ),
  )

  let selectedKeyLabel = $derived(
    keys.find((k) => k.id === keyId)?.name ||
      keys.find((k) => k.id === keyId)?.keyDisplay ||
      '',
  )

  function providerOfModel(id?: string): string {
    if (!id) return ''
    const idx = id.indexOf('/')
    if (idx <= 0) return ''
    const prefix = id.slice(0, idx)
    return resolveProviderInfo(prefix).key
  }

  function formatBytes(bytes: number): string {
    if (bytes < 1024) return `${bytes} B`
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  }

  function detectAudioFormat(file: File): string {
    const ext = file.name.split('.').pop()?.toLowerCase() || ''
    if (['mp3', 'wav', 'ogg', 'flac', 'm4a', 'webm', 'aac'].includes(ext)) return ext
    if (file.type.includes('mpeg') || file.type.includes('mp3')) return 'mp3'
    if (file.type.includes('wav')) return 'wav'
    if (file.type.includes('ogg')) return 'ogg'
    if (file.type.includes('flac')) return 'flac'
    if (file.type.includes('webm')) return 'webm'
    return 'mp3'
  }

  function isPlainTextFile(file: File): boolean {
    if (file.type.startsWith('text/')) return true
    if (
      file.type === 'application/json' ||
      file.type === 'application/xml' ||
      file.type === 'application/javascript'
    ) {
      return true
    }
    return /\.(txt|md|markdown|json|csv|tsv|yaml|yml|xml|html|css|js|ts|tsx|jsx|svelte|go|py|rs|java|c|cpp|h|sql|sh|bash|toml|ini|env|log)$/i.test(
      file.name,
    )
  }

  function readFileAsDataURL(file: File): Promise<string> {
    return new Promise((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result || ''))
      reader.onerror = () => reject(new Error(`Failed to read ${file.name}`))
      reader.readAsDataURL(file)
    })
  }

  function readFileAsText(file: File): Promise<string> {
    return new Promise((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result || ''))
      reader.onerror = () => reject(new Error(`Failed to read ${file.name}`))
      reader.readAsText(file)
    })
  }

  async function addFiles(fileList: FileList | File[]): Promise<void> {
    const list = Array.from(fileList)
    if (list.length === 0) return
    error = ''
    const added: MediaAttachment[] = []
    for (const file of list) {
      if (file.size > MAX_ATTACHMENT_BYTES) {
        error = `"${file.name}" exceeds the 20 MB per-file limit (${formatBytes(file.size)}).`
        continue
      }
      const id = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
      try {
        if (file.type.startsWith('image/')) {
          const dataUrl = await readFileAsDataURL(file)
          added.push({
            id,
            kind: 'image',
            name: file.name || 'image.png',
            mimeType: file.type || 'image/png',
            size: file.size,
            dataUrl,
          })
        } else if (file.type === 'application/pdf' || /\.pdf$/i.test(file.name)) {
          const dataUrl = await readFileAsDataURL(file)
          added.push({
            id,
            kind: 'pdf',
            name: file.name || 'document.pdf',
            mimeType: 'application/pdf',
            size: file.size,
            dataUrl,
          })
        } else if (file.type.startsWith('audio/')) {
          const dataUrl = await readFileAsDataURL(file)
          const comma = dataUrl.indexOf(',')
          added.push({
            id,
            kind: 'audio',
            name: file.name || 'audio.mp3',
            mimeType: file.type || 'audio/mpeg',
            size: file.size,
            dataUrl,
            base64: comma >= 0 ? dataUrl.slice(comma + 1) : '',
            audioFormat: detectAudioFormat(file),
          })
        } else if (file.type.startsWith('video/')) {
          const dataUrl = await readFileAsDataURL(file)
          added.push({
            id,
            kind: 'video',
            name: file.name || 'video.mp4',
            mimeType: file.type || 'video/mp4',
            size: file.size,
            dataUrl,
          })
        } else if (isPlainTextFile(file)) {
          const textContent = await readFileAsText(file)
          added.push({
            id,
            kind: 'text',
            name: file.name || 'file.txt',
            mimeType: file.type || 'text/plain',
            size: file.size,
            textContent: textContent.slice(0, 200_000),
          })
        } else {
          error = `Unsupported file type: "${file.name}" (${file.type || 'unknown'}). Supported: image, PDF, text/code, audio, video.`
        }
      } catch (err) {
        error = message(err)
      }
    }
    if (added.length > 0) {
      attachments = [...attachments, ...added]
    }
  }

  function removeAttachment(id: string): void {
    attachments = attachments.filter((a) => a.id !== id)
  }

  function triggerFilePicker(accept: string): void {
    fileAccept = accept
    attachMenuOpen = false
    requestAnimationFrame(() => {
      if (fileInputEl) {
        fileInputEl.value = ''
        fileInputEl.click()
      }
    })
  }

  function handleFileInputChange(e: Event): void {
    const input = e.currentTarget as HTMLInputElement
    if (input.files && input.files.length > 0) {
      void addFiles(input.files)
    }
  }

  function handlePaste(e: ClipboardEvent): void {
    const items = e.clipboardData?.items
    if (!items) return
    const files: File[] = []
    for (const item of items) {
      if (item.kind === 'file') {
        const f = item.getAsFile()
        if (f) files.push(f)
      }
    }
    if (files.length > 0) {
      e.preventDefault()
      void addFiles(files)
    }
  }

  function handleDragEnter(e: DragEvent): void {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    dragDepth += 1
    isDraggingFile = true
  }

  function handleDragOver(e: DragEvent): void {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
  }

  function handleDragLeave(e: DragEvent): void {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    dragDepth = Math.max(0, dragDepth - 1)
    if (dragDepth === 0) isDraggingFile = false
  }

  function handleDrop(e: DragEvent): void {
    e.preventDefault()
    dragDepth = 0
    isDraggingFile = false
    if (e.dataTransfer?.files && e.dataTransfer.files.length > 0) {
      void addFiles(e.dataTransfer.files)
    }
  }

  function buildWireContent(text: string, media?: MediaAttachment[]): string | unknown[] {
    if (!media || media.length === 0) return text
    const parts: unknown[] = []
    if (text.trim()) {
      parts.push({ type: 'text', text })
    }
    for (const att of media) {
      if (att.kind === 'image' && att.dataUrl) {
        parts.push({ type: 'image_url', image_url: { url: att.dataUrl } })
      } else if (att.kind === 'video' && att.dataUrl) {
        parts.push({ type: 'video_url', video_url: { url: att.dataUrl } })
      } else if (att.kind === 'audio' && att.base64) {
        parts.push({
          type: 'input_audio',
          input_audio: { data: att.base64, format: att.audioFormat || 'mp3' },
        })
      } else if (att.kind === 'pdf' && att.dataUrl) {
        parts.push({
          type: 'file',
          file: { filename: att.name, file_data: att.dataUrl },
        })
      } else if (att.kind === 'text' && att.textContent !== undefined) {
        parts.push({
          type: 'text',
          text: `Attached file (${att.name}):\n\`\`\`\n${att.textContent}\n\`\`\``,
        })
      }
    }
    return parts.length > 0 ? parts : text
  }

  function handleTranscriptClick(e: MouseEvent): void {
    const target = e.target as HTMLElement | null
    if (!target) return
    const copyBtn = target.closest<HTMLButtonElement>('button[data-pg-copy]')
    if (copyBtn) {
      const card = copyBtn.closest('.pg-code-card')
      const codeEl = card?.querySelector('pre code')
      const text = codeEl?.textContent ?? ''
      if (text) {
        copyToClipboard(text)
        const prev = copyBtn.textContent
        copyBtn.textContent = 'Copied'
        copyBtn.classList.add('pg-copied')
        setTimeout(() => {
          copyBtn.textContent = prev || 'Copy'
          copyBtn.classList.remove('pg-copied')
        }, 1600)
      }
      return
    }
    const imgEl = target.closest<HTMLImageElement>('img.pg-md-img')
    if (imgEl && imgEl.src) {
      lightboxImage = { src: imgEl.src, alt: imgEl.alt || 'Generated image' }
    }
  }

  function handleTranscriptScroll(): void {
    if (!logEl) return
    const gap = logEl.scrollHeight - logEl.scrollTop - logEl.clientHeight
    userScrolledUp = gap > 80
  }

  function scrollToBottom(): void {
    if (!logEl) return
    userScrolledUp = false
    logEl.scrollTo({ top: logEl.scrollHeight, behavior: 'smooth' })
  }

  function handleCopy(text: string, key: string): void {
    copyToClipboard(text)
    copiedKey = key
    setTimeout(() => {
      if (copiedKey === key) copiedKey = null
    }, 1800)
  }

  function message(e: unknown): string {
    return e instanceof Error ? e.message : String(e)
  }

  function stop(): void {
    controller?.abort()
    controller = null
  }

  function reset(): void {
    if (streaming) stop()
    turns = []
    attachments = []
    error = ''
    userScrolledUp = false
  }

  function autoResizeComposer(): void {
    if (!composerEl) return
    composerEl.style.height = 'auto'
    composerEl.style.height = `${Math.min(composerEl.scrollHeight, 180)}px`
  }

  async function runCompletion(
    historyMessages: { role: string; content: string | unknown[] }[],
    userText: string,
    userAttachments: MediaAttachment[],
  ): Promise<void> {
    error = ''
    userScrolledUp = false
    const userTurn: Turn = {
      id: nextTurnId++,
      role: 'user',
      content: userText,
      attachments: userAttachments.length > 0 ? [...userAttachments] : undefined,
    }
    const replyTurn: Turn = {
      id: nextTurnId++,
      role: 'assistant',
      content: '',
      pending: true,
      model: modelId.trim(),
    }
    turns = [...turns, userTurn, replyTurn]
    streaming = true
    const started = performance.now()

    const ac = new AbortController()
    controller = ac

    const wireMessages: { role: string; content: string | unknown[] }[] = []
    if (systemPrompt.trim()) {
      wireMessages.push({ role: 'system', content: systemPrompt.trim() })
    }
    wireMessages.push(...historyMessages, {
      role: 'user',
      content: buildWireContent(userText, userAttachments),
    })

    const parsedMaxTok = maxTokens.trim() !== '' ? Number(maxTokens.trim()) : NaN

    let pendingContent = ''
    let pendingReasoning = ''
    let deltaRaf: number | null = null
    const flushDeltas = () => {
      deltaRaf = null
      const last = turns[turns.length - 1]
      if (!last || !last.pending) {
        pendingContent = ''
        pendingReasoning = ''
        return
      }
      if (pendingContent) {
        last.content += pendingContent
        pendingContent = ''
      }
      if (pendingReasoning) {
        last.reasoning = (last.reasoning || '') + pendingReasoning
        pendingReasoning = ''
      }
    }

    try {
      const result = await api.playgroundChatStream(
        {
          model: modelId.trim(),
          messages: wireMessages,
          ...(keyId ? { keyId } : {}),
          ...(temperature !== null ? { temperature } : {}),
          ...(Number.isFinite(parsedMaxTok) && parsedMaxTok > 0
            ? { maxTokens: Math.floor(parsedMaxTok) }
            : {}),
          ...(reasoningEffort ? { reasoningEffort } : {}),
        },
        {
          signal: ac.signal,
          onDelta: (kind, chunk) => {
            if (kind === 'content') pendingContent += chunk
            else pendingReasoning += chunk
            if (deltaRaf === null) {
              deltaRaf = requestAnimationFrame(flushDeltas)
            }
          },
        },
      )
      if (deltaRaf !== null) {
        cancelAnimationFrame(deltaRaf)
        flushDeltas()
      }
      const last = turns[turns.length - 1]
      if (last) {
        last.pending = false
        last.model = result.model || modelId.trim()
        last.tokens = result.tokens
        last.finish = result.finish || (ac.signal.aborted ? 'stopped' : '')
        last.ms = Math.round((performance.now() - started) / 100) / 10
        if (ac.signal.aborted) {
          last.note = 'Stopped'
        } else if (result.finish === 'network_error') {
          last.note = 'Stream disconnected before completion; the response above may be truncated.'
        } else if (result.finish === 'length') {
          last.note =
            !result.text && result.reasoning
              ? 'Reached max output tokens during reasoning before emitting a final answer. Increase Max Output Tokens in Settings and retry.'
              : 'Reached max output tokens limit (response truncated). Increase Max Output Tokens in Settings or ask to continue.'
        } else if (!result.text && !result.reasoning && !last.note) {
          last.note = 'The model returned no text.'
        }
      }
    } catch (e) {
      const last = turns[turns.length - 1]
      if (ac.signal.aborted) {
        if (last) {
          last.pending = false
          last.finish = 'stopped'
          last.note = 'Stopped'
          last.ms = Math.round((performance.now() - started) / 100) / 10
        }
      } else {
        const meta = (
          e as {
            streamMeta?: { model: string; tokens: number | null; finish: string; text: string; reasoning: string }
          }
        )?.streamMeta
        const baseErr = message(e)
        let detail = baseErr
        if (meta?.finish === 'length') {
          detail =
            !meta.text && meta.reasoning
              ? `${baseErr} (Hit max_tokens during reasoning — increase Max Output Tokens in Settings, e.g. 4096 or 8192.)`
              : `${baseErr} (Hit max_tokens limit — increase Max Output Tokens in Settings.)`
        }
        error = detail
        if (last) {
          last.pending = false
          last.ms = Math.round((performance.now() - started) / 100) / 10
          if (meta?.model) last.model = meta.model
          if (meta?.tokens != null) last.tokens = meta.tokens
          if (meta?.finish) last.finish = meta.finish
          last.note = detail
        }
      }
    } finally {
      if (controller === ac) controller = null
      streaming = false
    }
  }

  async function send(): Promise<void> {
    const text = prompt.trim()
    const currentMedia = [...attachments]
    if ((!text && currentMedia.length === 0) || !modelId.trim() || streaming) return

    const history = turns
      .filter((t) => t.content.trim() || (t.attachments && t.attachments.length > 0))
      .map((t) => ({ role: t.role, content: buildWireContent(t.content, t.attachments) }))

    prompt = ''
    attachments = []
    if (composerEl) composerEl.style.height = 'auto'
    await runCompletion(history, text, currentMedia)
  }

  async function regenerateLast(): Promise<void> {
    if (streaming || turns.length < 2 || !modelId.trim()) return
    let lastUserIdx = -1
    for (let i = turns.length - 1; i >= 0; i--) {
      if (turns[i].role === 'user') {
        lastUserIdx = i
        break
      }
    }
    if (lastUserIdx < 0) return
    const userText = turns[lastUserIdx].content
    const userMedia = turns[lastUserIdx].attachments ?? []
    const prior = turns.slice(0, lastUserIdx)
    const history = prior
      .filter((t) => t.content.trim() || (t.attachments && t.attachments.length > 0))
      .map((t) => ({ role: t.role, content: buildWireContent(t.content, t.attachments) }))
    turns = prior
    await runCompletion(history, userText, userMedia)
  }

  function applyStarter(body: string): void {
    prompt = body
    requestAnimationFrame(() => {
      autoResizeComposer()
      composerEl?.focus()
    })
  }

  function selectModel(value: string): void {
    modelId = value
    modelBrowserOpen = false
    requestAnimationFrame(() => composerEl?.focus())
  }

  function openModelBrowser(): void {
    browserSearchInput = ''
    browserSearch = ''
    modelBrowserOpen = !modelBrowserOpen
    if (modelBrowserOpen) {
      browserShowAllProviders = false
      requestAnimationFrame(() => browserSearchEl?.focus())
    }
  }

  function onKeydown(e: KeyboardEvent): void {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      void send()
    }
  }
</script>

<!-- Hidden reusable file input -->
<input
  bind:this={fileInputEl}
  type="file"
  multiple
  accept={fileAccept}
  onchange={handleFileInputChange}
  class="hidden"
  aria-hidden="true"
/>

<div
  class="relative flex flex-col overflow-hidden rounded-2xl border border-border bg-surface shadow-[var(--shadow-soft)] h-[calc(100vh-10.5rem)] min-h-[560px] max-h-[920px] {classes}"
  ondragenter={handleDragEnter}
  ondragover={handleDragOver}
  ondragleave={handleDragLeave}
  ondrop={handleDrop}
  role="region"
  aria-label="Chat Playground"
>
  <!-- Drag-and-drop media overlay -->
  {#if isDraggingFile}
    <div
      transition:fade={{ duration: 140 }}
      class="pointer-events-none absolute inset-0 z-50 flex flex-col items-center justify-center gap-2 rounded-2xl border-2 border-dashed border-brand-500 bg-surface/95"
    >
      <div class="flex size-12 items-center justify-center rounded-2xl bg-brand-500/15 text-brand-500">
        <Upload class="size-6" />
      </div>
      <p class="text-sm font-semibold text-text-main">Drop files to attach</p>
      <p class="text-xs text-text-muted">Images, PDF, text/code documents, audio, or video (max 20 MB)</p>
    </div>
  {/if}

  <!-- Top Header Bar: Clear Model Selector + Session Controls -->
  <header class="relative z-30 shrink-0 border-b border-border bg-surface-2/60 px-3.5 py-2.5 sm:px-4">
    <div class="flex flex-wrap items-center gap-2">
      <!-- Model Selector + 2-Column Provider/Model Explorer Popover -->
      <div bind:this={modelBrowserWrap} class="relative min-w-[230px] flex-1 max-w-xl">
        <div
          class="flex items-center gap-2 rounded-xl border border-border bg-surface px-2.5 py-1.5 shadow-2xs transition-all focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/15"
        >
          {#if activeModelIsCombo}
            <Layers class="size-4 shrink-0 text-brand-500" />
          {:else if activeModelProvider}
            <ProviderArtwork
              id={activeModelProvider.key}
              alt={activeModelProvider.name}
              class="size-4 shrink-0 rounded object-contain"
            />
          {:else}
            <Cpu class="size-4 shrink-0 text-text-muted" />
          {/if}

          <input
            type="text"
            bind:value={modelId}
            onfocus={() => {
              if (!modelId.trim()) modelBrowserOpen = true
            }}
            placeholder="Choose a model or type provider/model..."
            aria-label="Model to chat with"
            autocomplete="off"
            class="min-w-0 flex-1 bg-transparent font-mono text-xs font-medium text-text-main placeholder:font-sans placeholder:font-normal placeholder:text-text-subtle focus:outline-none"
          />

          {#if modelId.trim() && !activeModelIsCombo}
            <span class="hidden md:inline-flex shrink-0 items-center rounded-md bg-surface-2 px-1.5 py-0.5 border border-border/50">
              <ModelModalityIcons modelId={modelId.trim()} size="xs" showExtras={false} />
            </span>
          {/if}

          {#if modelId.trim()}
            <button
              type="button"
              onclick={() => {
                modelId = ''
                modelBrowserOpen = true
              }}
              class="rounded-md p-0.5 text-text-muted transition-colors hover:bg-surface-2 hover:text-text-main cursor-pointer"
              title="Clear model"
              aria-label="Clear model"
            >
              <X class="size-3.5" />
            </button>
          {/if}

          <button
            type="button"
            onclick={openModelBrowser}
            class="inline-flex h-6 shrink-0 items-center gap-1 rounded-lg border px-2 text-[11px] font-semibold transition-colors cursor-pointer {modelBrowserOpen
              ? 'border-brand-500/40 bg-brand-500/10 text-brand-500'
              : 'border-border bg-surface-2 text-text-main hover:bg-surface-3'}"
            aria-expanded={modelBrowserOpen}
            aria-label="Browse models"
          >
            <span>Browse</span>
            <ChevronDown class="size-3 transition-transform duration-150 {modelBrowserOpen ? 'rotate-180' : ''}" />
          </button>
        </div>

        <!-- 2-Column Provider & Model Browser Popover (virtualized right pane for instant open & search) -->
        {#if modelBrowserOpen}
          <div
            class="absolute left-0 top-full z-40 mt-2 w-[min(92vw,680px)] overflow-hidden rounded-2xl border border-border bg-surface shadow-[var(--shadow-elev)]"
          >
            <!-- Search + Modality Filters Header -->
            <div class="border-b border-border bg-surface-2/60 p-2.5 space-y-2">
              <div class="relative">
                <Search class="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-text-muted" />
                <input
                  bind:this={browserSearchEl}
                  type="text"
                  bind:value={browserSearchInput}
                  placeholder="Search models, providers, or combos (e.g. claude -haiku)..."
                  aria-label="Filter models in browser"
                  class="h-8 w-full rounded-lg border border-border bg-surface pl-8 pr-16 text-xs text-text-main placeholder:text-text-subtle focus:border-brand-500 focus:outline-none"
                />
                <div class="absolute right-2 top-1/2 -translate-y-1/2 flex items-center gap-1">
                  <span class="font-mono text-[10px] text-text-subtle tabular-nums">{filteredBrowserEntries.length}</span>
                  {#if browserSearchInput}
                    <button
                      type="button"
                      onclick={() => {
                        browserSearchInput = ''
                        browserSearch = ''
                        browserSearchEl?.focus()
                      }}
                      class="rounded p-0.5 text-text-muted hover:text-text-main cursor-pointer"
                      aria-label="Clear search"
                    >
                      <X class="size-3.5" />
                    </button>
                  {/if}
                </div>
              </div>

              <div class="flex flex-wrap items-center gap-1">
                {#each MODALITY_FILTERS as mf (mf.id)}
                  <button
                    type="button"
                    onclick={() => (browserModality = mf.id)}
                    class="rounded-full border px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer {browserModality === mf.id
                      ? 'border-brand-500/40 bg-brand-500/15 text-brand-600 dark:text-brand-400'
                      : 'border-border bg-surface text-text-muted hover:text-text-main hover:bg-surface-2'}"
                  >
                    {mf.label}
                  </button>
                {/each}
              </div>
            </div>

            <!-- 2-Column Body: Left Provider Rail + Virtualized Right Model List -->
            <div class="flex flex-col sm:flex-row h-[340px]">
              <!-- Left Rail: Providers & Combos -->
              <div class="flex sm:flex-col gap-1 overflow-x-auto sm:overflow-y-auto border-b sm:border-b-0 sm:border-r border-border bg-surface-2/30 p-2 sm:w-48 shrink-0 custom-scrollbar">
                <button
                  type="button"
                  onclick={() => (browserProvider = '__all__')}
                  class="flex shrink-0 items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium transition-colors cursor-pointer {browserProvider === '__all__'
                    ? 'bg-brand-500/12 text-brand-600 dark:text-brand-400 font-semibold'
                    : 'text-text-muted hover:bg-surface-2 hover:text-text-main'}"
                >
                  <span class="truncate">All Models</span>
                  <span class="font-mono text-[10px] opacity-70">{catalogEntries.length}</span>
                </button>

                {#if comboEntriesCount > 0}
                  <button
                    type="button"
                    onclick={() => (browserProvider = '__combos__')}
                    class="flex shrink-0 items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium transition-colors cursor-pointer {browserProvider === '__combos__'
                      ? 'bg-brand-500/12 text-brand-600 dark:text-brand-400 font-semibold'
                      : 'text-text-muted hover:bg-surface-2 hover:text-text-main'}"
                  >
                    <span class="flex min-w-0 items-center gap-1.5">
                      <Layers class="size-3.5 shrink-0 text-brand-500" />
                      <span class="truncate">Combos</span>
                    </span>
                    <span class="font-mono text-[10px] opacity-70">{comboEntriesCount}</span>
                  </button>
                {/if}

                <div class="hidden sm:block my-1 border-t border-border/60"></div>

                {#each browserRailProviders as prov (prov.key)}
                  <button
                    type="button"
                    onclick={() => (browserProvider = prov.key)}
                    class="flex shrink-0 items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors cursor-pointer {browserProvider === prov.key
                      ? 'bg-brand-500/12 text-brand-600 dark:text-brand-400 font-semibold'
                      : 'text-text-muted hover:bg-surface-2 hover:text-text-main'}"
                  >
                    <span class="flex min-w-0 items-center gap-1.5">
                      <ProviderArtwork id={prov.key} alt={prov.name} class="size-3.5 shrink-0 rounded object-contain" />
                      <span class="truncate">{prov.name}</span>
                      {#if prov.connected}
                        <span class="size-1.5 shrink-0 rounded-full bg-emerald-500" title="Connected"></span>
                      {/if}
                    </span>
                    <span class="font-mono text-[10px] opacity-70">{prov.count}</span>
                  </button>
                {/each}
                {#if browserProviders.length > browserRailProviders.length || browserShowAllProviders}
                  <button
                    type="button"
                    onclick={() => (browserShowAllProviders = !browserShowAllProviders)}
                    class="shrink-0 rounded-lg px-2.5 py-1.5 text-left text-[11px] font-medium text-brand-500 hover:bg-surface-2 cursor-pointer"
                  >
                    {browserShowAllProviders
                      ? 'Connected providers only'
                      : `Show all ${browserProviders.length} providers`}
                  </button>
                {/if}
              </div>

              <!-- Right Pane: Virtualized Matching Models -->
              <div
                bind:this={browserListEl}
                onscroll={handleBrowserScroll}
                class="min-h-0 flex-1 overflow-y-auto px-2 py-1 custom-scrollbar"
              >
                {#if filteredBrowserEntries.length === 0}
                  <div class="flex h-full flex-col items-center justify-center gap-1.5 text-center text-xs text-text-muted py-10">
                    <Search class="size-5 opacity-40" />
                    <p>No models match your filter.</p>
                    {#if browserSearchInput || browserModality !== 'all' || browserProvider !== '__all__'}
                      <button
                        type="button"
                        onclick={() => {
                          browserSearchInput = ''
                          browserSearch = ''
                          browserModality = 'all'
                          browserProvider = '__all__'
                        }}
                        class="text-[11px] font-medium text-brand-500 hover:underline cursor-pointer"
                      >
                        Reset filters
                      </button>
                    {/if}
                  </div>
                {:else}
                  <div style="height: {virtualTotalHeight}px; position: relative;">
                    <div style="transform: translateY({virtualOffsetY}px); will-change: transform;">
                      {#each visibleBrowserEntries as entry (entry.id)}
                        {@const isSelected = modelId.trim() === entry.id}
                        <button
                          type="button"
                          onclick={() => selectModel(entry.id)}
                          style="height: {BROWSER_ROW_HEIGHT}px;"
                          class="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 text-left transition-colors cursor-pointer {isSelected
                            ? 'bg-brand-500/12 text-brand-600 dark:text-brand-400'
                            : 'text-text-main hover:bg-surface-2'}"
                        >
                          <div class="flex min-w-0 flex-1 items-center gap-2">
                            {#if entry.isCombo}
                              <Layers class="size-3.5 shrink-0 text-brand-500" />
                            {:else}
                              <ProviderArtwork id={entry.providerKey} alt={entry.providerName} class="size-3.5 shrink-0 rounded object-contain" />
                            {/if}
                            <div class="min-w-0 flex-1">
                              <div class="truncate font-mono text-xs font-medium leading-tight">{entry.label}</div>
                              {#if browserProvider === '__all__' || browserProvider === '__combos__'}
                                <div class="truncate text-[10px] text-text-muted leading-tight mt-0.5">
                                  {entry.isCombo ? 'Combo routing' : `${entry.providerName} · ${entry.id}`}
                                </div>
                              {/if}
                            </div>
                          </div>

                          <div class="flex shrink-0 items-center gap-1.5">
                            {#if !entry.isCombo}
                              <ModelModalityIcons modelId={entry.id} size="xs" showExtras={false} />
                            {:else}
                              <span class="rounded bg-brand-500/10 px-1.5 py-0.5 text-[10px] font-semibold text-brand-500">
                                combo
                              </span>
                            {/if}
                            {#if isSelected}
                              <Check class="size-3.5 shrink-0 text-brand-500" />
                            {/if}
                          </div>
                        </button>
                      {/each}
                    </div>
                  </div>
                {/if}
              </div>
            </div>
          </div>
        {/if}
      </div>

      <!-- Right Controls: Active Key indicator + Settings Toggle + New Chat -->
      <div class="ml-auto flex items-center gap-1.5">
        {#if selectedKeyLabel}
          <button
            type="button"
            onclick={() => (showSettings = true)}
            class="hidden md:inline-flex h-8 items-center gap-1.5 rounded-xl border border-border bg-surface px-2.5 text-[11px] font-medium text-text-muted hover:text-text-main cursor-pointer"
            title="Active API key billing scope"
          >
            <Key class="size-3 text-brand-500" />
            <span class="max-w-[110px] truncate">{selectedKeyLabel}</span>
          </button>
        {/if}

        <button
          type="button"
          onclick={() => (showSettings = !showSettings)}
          class="relative inline-flex h-8 items-center gap-1.5 rounded-xl border px-2.5 text-xs font-medium transition-colors cursor-pointer {showSettings || hasCustomSettings
            ? 'border-brand-500/40 bg-brand-500/10 text-brand-600 dark:text-brand-400'
            : 'border-border bg-surface text-text-muted hover:bg-surface-2 hover:text-text-main'}"
          title="API key scope, system prompt, and generation parameters"
        >
          <SlidersHorizontal class="size-3.5" />
          <span class="hidden sm:inline">Settings</span>
          {#if hasCustomSettings}
            <span class="size-1.5 rounded-full bg-brand-500"></span>
          {/if}
        </button>

        {#if turns.length > 0}
          <button
            type="button"
            onclick={reset}
            class="inline-flex h-8 items-center gap-1.5 rounded-xl border border-border bg-surface px-2.5 text-xs font-medium text-text-muted transition-colors hover:border-rose-500/30 hover:bg-rose-500/10 hover:text-rose-500 cursor-pointer"
            title="Start a new conversation"
          >
            <Trash2 class="size-3.5" />
            <span class="hidden sm:inline">New Chat</span>
          </button>
        {/if}
      </div>
    </div>
  </header>

  <!-- Main Workspace Body: Conversation Column + Optional Right Settings Drawer -->
  <div class="relative flex min-h-0 flex-1 flex-col lg:flex-row">
    <!-- Conversation + Composer Column -->
    <div class="relative flex min-h-0 min-w-0 flex-1 flex-col">
      <!-- Scrollable Transcript -->
      <!-- svelte-ignore a11y_click_events_have_key_events a11y_no_noninteractive_element_interactions -->
      <div
        bind:this={logEl}
        onscroll={handleTranscriptScroll}
        onclick={handleTranscriptClick}
        class="flex-1 overflow-y-auto px-4 py-5 sm:px-6 scroll-smooth"
        aria-label="Conversation"
        role="log"
      >
        {#if turns.length === 0}
          <div class="mx-auto flex min-h-full max-w-2xl flex-col items-center justify-center py-4 text-center">
            <div class="mb-3 flex size-11 items-center justify-center rounded-2xl border border-border bg-surface-2 text-brand-500 shadow-xs">
              <Cpu class="size-5" />
            </div>
            <h2 class="text-base font-semibold text-text-main">Gateway Playground</h2>
            <p class="mt-1 max-w-md text-xs leading-relaxed text-text-muted">
              Chat directly through your router with rich markdown, tables, reasoning trace, and
              multimodal attachments (images, PDF, documents, audio, video).
            </p>

            <!-- Quick-pick connected models when none selected yet -->
            {#if !modelId.trim() && quickPickModels.length > 0}
              <div class="mt-5 w-full">
                <p class="mb-2 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Quick Pick Model
                </p>
                <div class="flex flex-wrap items-center justify-center gap-1.5">
                  {#each quickPickModels as entry (entry.id)}
                    <button
                      type="button"
                      onclick={() => selectModel(entry.id)}
                      class="inline-flex items-center gap-1.5 rounded-xl border border-border bg-surface-2/60 px-2.5 py-1.5 text-xs text-text-main transition-all hover:border-brand-500/50 hover:bg-brand-500/10 cursor-pointer"
                    >
                      {#if entry.isCombo}
                        <Layers class="size-3.5 text-brand-500" />
                      {:else}
                        <ProviderArtwork id={entry.providerKey} alt={entry.providerName} class="size-3.5 rounded object-contain" />
                      {/if}
                      <span class="max-w-[180px] truncate font-mono text-[11px]">{entry.label}</span>
                      {#if !entry.isCombo}
                        <ModelModalityIcons modelId={entry.id} size="xs" showExtras={false} />
                      {/if}
                    </button>
                  {/each}
                </div>
              </div>
            {/if}

            <!-- Starter prompt cards -->
            <div class="mt-6 grid w-full grid-cols-1 gap-2.5 sm:grid-cols-2 text-left">
              {#each STARTER_PROMPTS as starter}
                <button
                  type="button"
                  onclick={() => applyStarter(starter.body)}
                  class="group flex flex-col gap-1 rounded-xl border border-border bg-surface-2/35 p-3 text-left transition-all hover:-translate-y-0.5 hover:border-brand-500/40 hover:bg-surface-2/70 hover:shadow-xs cursor-pointer"
                >
                  <span class="text-xs font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                    {starter.title}
                  </span>
                  <span class="text-[11px] text-text-muted">{starter.subtitle}</span>
                </button>
              {/each}
            </div>
          </div>
        {:else}
          <div class="mx-auto flex max-w-3xl flex-col gap-5 pb-2">
            {#each turns as turn, idx (turn.id)}
              {#if turn.role === 'user'}
                <div class="pg-msg-enter flex justify-end">
                  <div class="group relative max-w-[88%] sm:max-w-[78%] space-y-2 rounded-2xl rounded-tr-sm border border-brand-500/25 bg-brand-500/10 px-4 py-2.5 text-sm text-text-main">
                    <!-- Attached media inside user turn -->
                    {#if turn.attachments && turn.attachments.length > 0}
                      <div class="flex flex-wrap gap-2">
                        {#each turn.attachments as att (att.id)}
                          {#if att.kind === 'image' && att.dataUrl}
                            <button
                              type="button"
                              onclick={() => (lightboxImage = { src: att.dataUrl!, alt: att.name })}
                              class="group/img relative overflow-hidden rounded-lg border border-border/60 bg-surface cursor-zoom-in"
                              title={att.name}
                            >
                              <img
                                src={att.dataUrl}
                                alt={att.name}
                                class="max-h-36 max-w-[200px] object-cover transition-transform duration-200 group-hover/img:scale-[1.02]"
                              />
                            </button>
                          {:else if att.kind === 'audio' && att.dataUrl}
                            <div class="flex flex-col gap-1 rounded-lg border border-border bg-surface px-2.5 py-1.5 text-[11px]">
                              <div class="flex items-center gap-1.5 text-text-main font-medium">
                                <Mic class="size-3.5 text-teal-500 shrink-0" />
                                <span class="max-w-[180px] truncate">{att.name}</span>
                              </div>
                              <audio controls src={att.dataUrl} class="h-7 w-48"></audio>
                            </div>
                          {:else}
                            <div class="inline-flex items-center gap-1.5 rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-text-main">
                              {#if att.kind === 'video'}
                                <VideoIcon class="size-3.5 shrink-0 text-purple-500" />
                              {:else}
                                <FileText class="size-3.5 shrink-0 text-sky-500" />
                              {/if}
                              <span class="max-w-[160px] truncate font-medium">{att.name}</span>
                              <span class="text-[10px] text-text-muted">{formatBytes(att.size)}</span>
                            </div>
                          {/if}
                        {/each}
                      </div>
                    {/if}

                    {#if turn.content}
                      <p class="whitespace-pre-wrap break-words leading-relaxed">{turn.content}</p>
                    {/if}

                    {#if turn.content}
                      <button
                        type="button"
                        onclick={() => handleCopy(turn.content, `turn-${turn.id}`)}
                        class="absolute -left-8 top-1.5 rounded-md p-1 text-text-muted opacity-0 transition-opacity hover:bg-surface-2 hover:text-text-main group-hover:opacity-100 cursor-pointer"
                        title="Copy message"
                      >
                        {#if copiedKey === `turn-${turn.id}`}
                          <Check class="size-3.5 text-emerald-500" />
                        {:else}
                          <Copy class="size-3.5" />
                        {/if}
                      </button>
                    {/if}
                  </div>
                </div>
              {:else}
                {@const prov = providerOfModel(turn.model)}
                <div class="pg-msg-enter flex items-start gap-3">
                  <div class="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg border border-border bg-surface-2 shadow-2xs">
                    {#if prov}
                      <ProviderArtwork id={prov} alt={prov} class="size-4 rounded object-contain" />
                    {:else}
                      <Cpu class="size-3.5 text-brand-500" />
                    {/if}
                  </div>

                  <div class="min-w-0 flex-1 space-y-2">
                    <!-- Assistant Turn Header -->
                    <div class="flex flex-wrap items-center gap-2 text-[11px] text-text-muted">
                      <span class="font-mono font-semibold text-text-main">
                        {turn.model || modelId || 'Assistant'}
                      </span>
                      {#if turn.pending}
                        <span class="inline-flex items-center gap-1.5 rounded-full bg-brand-500/10 px-2 py-0.5 text-[10px] font-medium text-brand-500">
                          <span class="size-1.5 rounded-full bg-brand-500 animate-pulse"></span>
                          {turn.reasoning && !turn.content ? 'Thinking' : 'Streaming'}
                        </span>
                      {/if}
                    </div>

                    <!-- Collapsible Reasoning Trace (auto-expanded while thinking before answer arrives) -->
                    {#if turn.reasoning}
                      <details
                        open={Boolean(turn.pending && !turn.content)}
                        class="group/think rounded-xl border border-amber-500/25 bg-amber-500/[0.04] px-3 py-2 text-xs transition-colors"
                      >
                        <summary class="flex cursor-pointer select-none items-center gap-1.5 font-medium text-amber-600 dark:text-amber-400">
                          <Brain class="size-3.5 shrink-0 {turn.pending && !turn.content ? 'animate-pulse' : ''}" />
                          <span>Reasoning</span>
                          <span class="ml-auto font-mono text-[10px] opacity-70">
                            {turn.reasoning.length.toLocaleString()} chars
                          </span>
                        </summary>
                        <div class="pg-prose pg-prose-muted mt-2 border-t border-amber-500/15 pt-2 text-xs leading-relaxed">
                          {@html renderMarkdown(turn.reasoning)}
                        </div>
                      </details>
                    {/if}

                    <!-- Rich Markdown Assistant Response -->
                    {#if turn.content}
                      <div class="pg-prose text-sm text-text-main {turn.pending ? 'pg-streaming' : ''}">
                        {@html renderMarkdown(turn.content)}
                      </div>
                    {:else if turn.pending && !turn.reasoning}
                      <div class="flex items-center gap-1.5 py-2">
                        <span class="pg-dot"></span>
                        <span class="pg-dot" style="animation-delay: 140ms"></span>
                        <span class="pg-dot" style="animation-delay: 280ms"></span>
                      </div>
                    {/if}

                    {#if turn.note}
                      <p class="rounded-lg border border-amber-500/25 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-600 dark:text-amber-400">
                        {turn.note}
                      </p>
                    {/if}

                    <!-- Telemetry & Action Footer -->
                    {#if !turn.pending}
                      <div class="flex flex-wrap items-center gap-1.5 pt-1 text-[11px] text-text-subtle">
                        {#if turn.ms != null}
                          <span class="rounded-md bg-surface-2 px-1.5 py-0.5 font-mono">{turn.ms}s</span>
                        {/if}
                        {#if turn.tokens != null}
                          <span class="rounded-md bg-surface-2 px-1.5 py-0.5 font-mono">{turn.tokens} tok</span>
                        {/if}
                        {#if turn.finish}
                          <span
                            class="rounded-md px-1.5 py-0.5 font-mono {turn.finish === 'network_error'
                              ? 'bg-rose-500/15 text-rose-500'
                              : turn.finish === 'length'
                                ? 'bg-amber-500/15 text-amber-600 dark:text-amber-400'
                                : 'bg-surface-2'}"
                          >
                            {turn.finish}
                          </span>
                        {/if}
                        <div class="ml-auto flex items-center gap-1">
                          {#if turn.content}
                            <button
                              type="button"
                              onclick={() => handleCopy(turn.content, `ans-${turn.id}`)}
                              class="inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[11px] text-text-muted transition-colors hover:bg-surface-2 hover:text-text-main cursor-pointer"
                              title="Copy markdown reply"
                            >
                              {#if copiedKey === `ans-${turn.id}`}
                                <Check class="size-3 text-emerald-500" />
                                <span>Copied</span>
                              {:else}
                                <Copy class="size-3" />
                                <span>Copy</span>
                              {/if}
                            </button>
                          {/if}
                          {#if idx === turns.length - 1 && !streaming}
                            <button
                              type="button"
                              onclick={() => void regenerateLast()}
                              class="inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[11px] text-text-muted transition-colors hover:bg-surface-2 hover:text-text-main cursor-pointer"
                              title="Regenerate response"
                            >
                              <RotateCcw class="size-3" />
                              <span>Retry</span>
                            </button>
                          {/if}
                        </div>
                      </div>
                    {/if}
                  </div>
                </div>
              {/if}
            {/each}
          </div>
        {/if}
      </div>

      <!-- Floating Jump-to-Latest Pill -->
      {#if userScrolledUp && turns.length > 0}
        <button
          type="button"
          transition:fly={{ y: 8, duration: 150 }}
          onclick={scrollToBottom}
          class="absolute bottom-[132px] left-1/2 z-20 -translate-x-1/2 inline-flex items-center gap-1.5 rounded-full border border-border bg-surface/95 px-3 py-1 text-xs font-medium text-text-main shadow-md backdrop-blur-xs transition-colors hover:bg-surface-2 cursor-pointer"
        >
          <ArrowDown class="size-3.5 text-brand-500" />
          <span>Latest</span>
        </button>
      {/if}

      <!-- Bottom Multimodal Composer Dock -->
      <div class="shrink-0 border-t border-border bg-surface-2/40 px-3.5 py-3 sm:px-5">
        {#if error}
          <div
            transition:slide={{ duration: 140 }}
            role="alert"
            class="mx-auto mb-2.5 flex max-w-3xl items-center justify-between gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400"
          >
            <span class="flex min-w-0 items-center gap-1.5">
              <AlertCircle class="size-3.5 shrink-0" />
              <span class="break-words">{error}</span>
            </span>
            <button
              type="button"
              onclick={() => (error = '')}
              class="shrink-0 rounded p-0.5 hover:bg-rose-500/20 cursor-pointer"
              aria-label="Dismiss error"
            >
              <X class="size-3.5" />
            </button>
          </div>
        {/if}

        <div
          class="mx-auto max-w-3xl rounded-2xl border border-border bg-surface shadow-xs transition-all focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/15"
        >
          <!-- Queued Media Attachments Strip -->
          {#if attachments.length > 0}
            <div transition:slide={{ duration: 150 }} class="border-b border-border/70 px-3 pt-2.5 pb-2 space-y-2">
              <div class="flex flex-wrap gap-2">
                {#each attachments as att (att.id)}
                  <div
                    transition:fade={{ duration: 120 }}
                    class="group relative flex items-center gap-2 rounded-xl border border-border bg-surface-2/60 p-1.5 pr-7 text-xs"
                  >
                    {#if att.kind === 'image' && att.dataUrl}
                      <img src={att.dataUrl} alt={att.name} class="size-9 rounded-lg object-cover shrink-0" />
                    {:else if att.kind === 'audio'}
                      <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-teal-500/10 text-teal-500">
                        <Mic class="size-4" />
                      </div>
                    {:else if att.kind === 'video'}
                      <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-purple-500/10 text-purple-500">
                        <VideoIcon class="size-4" />
                      </div>
                    {:else}
                      <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-sky-500/10 text-sky-500">
                        <FileText class="size-4" />
                      </div>
                    {/if}

                    <div class="min-w-0 max-w-[140px]">
                      <div class="truncate text-[11px] font-medium text-text-main" title={att.name}>{att.name}</div>
                      <div class="text-[10px] uppercase text-text-muted">
                        {att.kind} · {formatBytes(att.size)}
                      </div>
                    </div>

                    <button
                      type="button"
                      onclick={() => removeAttachment(att.id)}
                      class="absolute right-1 top-1 rounded-full p-0.5 text-text-muted hover:bg-surface-3 hover:text-rose-500 cursor-pointer"
                      aria-label="Remove {att.name}"
                    >
                      <X class="size-3.5" />
                    </button>
                  </div>
                {/each}
              </div>

              {#if attachmentWarnings.length > 0}
                <p class="flex items-center gap-1.5 text-[11px] text-amber-600 dark:text-amber-400">
                  <AlertCircle class="size-3.5 shrink-0" />
                  <span>
                    Selected model may not support {attachmentWarnings.join(', ')} input — switch model above if upstream rejects it.
                  </span>
                </p>
              {/if}
            </div>
          {/if}

          <textarea
            bind:this={composerEl}
            bind:value={prompt}
            oninput={autoResizeComposer}
            onkeydown={onKeydown}
            onpaste={handlePaste}
            rows="2"
            aria-label="Prompt to send"
            placeholder={modelId.trim()
              ? `Message ${modelId.trim()}... (paste image or drop files to attach)`
              : 'Pick a model above, then type a message...'}
            class="block w-full resize-none bg-transparent px-3.5 pt-3 pb-1.5 text-sm text-text-main placeholder:text-text-subtle focus:outline-none"
          ></textarea>

          <!-- Composer Footer Toolbar -->
          <div class="flex items-center justify-between gap-2 px-2.5 pb-2.5 pt-1">
            <div class="flex items-center gap-1.5">
              <!-- Media Attachment Popover Trigger -->
              <div bind:this={attachWrap} class="relative">
                <button
                  type="button"
                  onclick={() => (attachMenuOpen = !attachMenuOpen)}
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border px-2.5 text-xs font-medium transition-colors cursor-pointer {attachMenuOpen || attachments.length > 0
                    ? 'border-brand-500/40 bg-brand-500/10 text-brand-600 dark:text-brand-400'
                    : 'border-border bg-surface-2/70 text-text-muted hover:bg-surface-2 hover:text-text-main'}"
                  title="Attach image, PDF, document, audio, or video"
                  aria-label="Attach media"
                >
                  <Paperclip class="size-3.5" />
                  <span class="hidden sm:inline">Attach</span>
                  {#if attachments.length > 0}
                    <span class="rounded-full bg-brand-500 px-1.5 text-[10px] font-bold text-white">
                      {attachments.length}
                    </span>
                  {/if}
                </button>

                {#if attachMenuOpen}
                  <div
                    transition:fly={{ y: 6, duration: 140 }}
                    class="absolute bottom-full left-0 z-40 mb-2 w-56 rounded-xl border border-border bg-surface p-1.5 shadow-[var(--shadow-elev)]"
                  >
                    <div class="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-text-muted">
                      Attach Input Media
                    </div>
                    <button
                      type="button"
                      onclick={() => triggerFilePicker('image/*')}
                      class="flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-xs text-text-main hover:bg-surface-2 cursor-pointer"
                    >
                      <span class="flex items-center gap-2">
                        <ImageIcon class="size-3.5 text-blue-500" />
                        <span>Image (PNG, JPG, WebP)</span>
                      </span>
                      {#if activeModelModality?.input.image}
                        <span class="size-1.5 rounded-full bg-emerald-500" title="Supported by selected model"></span>
                      {/if}
                    </button>
                    <button
                      type="button"
                      onclick={() => triggerFilePicker('application/pdf,.txt,.md,.json,.csv,.yaml,.yml,.xml,.js,.ts,.py,.go,.rs,.sql,.html,.css,.log')}
                      class="flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-xs text-text-main hover:bg-surface-2 cursor-pointer"
                    >
                      <span class="flex items-center gap-2">
                        <FileText class="size-3.5 text-sky-500" />
                        <span>PDF / Text Document</span>
                      </span>
                      {#if activeModelModality?.input.doc}
                        <span class="size-1.5 rounded-full bg-emerald-500" title="Supported by selected model"></span>
                      {/if}
                    </button>
                    <button
                      type="button"
                      onclick={() => triggerFilePicker('audio/*')}
                      class="flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-xs text-text-main hover:bg-surface-2 cursor-pointer"
                    >
                      <span class="flex items-center gap-2">
                        <Mic class="size-3.5 text-teal-500" />
                        <span>Audio (MP3, WAV, OGG)</span>
                      </span>
                      {#if activeModelModality?.input.audio}
                        <span class="size-1.5 rounded-full bg-emerald-500" title="Supported by selected model"></span>
                      {/if}
                    </button>
                    <button
                      type="button"
                      onclick={() => triggerFilePicker('video/*')}
                      class="flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-xs text-text-main hover:bg-surface-2 cursor-pointer"
                    >
                      <span class="flex items-center gap-2">
                        <VideoIcon class="size-3.5 text-purple-500" />
                        <span>Video (MP4, WebM)</span>
                      </span>
                      {#if activeModelModality?.input.video}
                        <span class="size-1.5 rounded-full bg-emerald-500" title="Supported by selected model"></span>
                      {/if}
                    </button>
                    <div class="my-1 border-t border-border/60"></div>
                    <button
                      type="button"
                      onclick={() =>
                        triggerFilePicker(
                          'image/*,application/pdf,audio/*,video/*,.txt,.md,.json,.csv,.yaml,.yml,.xml,.html,.css,.js,.ts,.py,.go,.rs,.sql,.sh,.log',
                        )}
                      class="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs text-text-muted hover:bg-surface-2 hover:text-text-main cursor-pointer"
                    >
                      <Plus class="size-3.5" />
                      <span>Any supported file...</span>
                    </button>
                  </div>
                {/if}
              </div>

              <span class="hidden md:inline text-[11px] text-text-subtle">
                Enter to send · Shift+Enter newline · Ctrl+V paste image
              </span>
            </div>

            {#if streaming}
              <button
                type="button"
                onclick={stop}
                class="inline-flex h-8 items-center gap-1.5 rounded-xl bg-rose-600 px-3.5 text-xs font-semibold text-white shadow-xs transition-all hover:bg-rose-700 active:scale-[0.98] cursor-pointer"
              >
                <Square class="size-3 fill-current" />
                <span>Stop</span>
              </button>
            {:else}
              <button
                type="button"
                onclick={() => void send()}
                disabled={!modelId.trim() || (!prompt.trim() && attachments.length === 0)}
                class="inline-flex h-8 items-center gap-1.5 rounded-xl bg-brand-500 px-3.5 text-xs font-semibold text-white shadow-xs transition-all hover:bg-brand-600 active:scale-[0.98] disabled:cursor-not-allowed disabled:opacity-45 cursor-pointer"
              >
                <Send class="size-3.5" />
                <span>Send</span>
              </button>
            {/if}
          </div>
        </div>
      </div>
    </div>

    <!-- Collapsible Right Settings Panel (Desktop side column / Mobile slide panel) -->
    {#if showSettings}
      <aside
        transition:slide={{ duration: 180 }}
        class="shrink-0 overflow-y-auto border-t border-border bg-surface-2/40 p-4 lg:w-72 lg:border-l lg:border-t-0 space-y-4"
        aria-label="Session settings"
      >
        <div class="flex items-center justify-between">
          <h3 class="text-xs font-bold uppercase tracking-wider text-text-main">Session Settings</h3>
          <button
            type="button"
            onclick={() => (showSettings = false)}
            class="rounded-md p-1 text-text-muted hover:bg-surface-2 hover:text-text-main cursor-pointer"
            aria-label="Close settings"
          >
            <X class="size-3.5" />
          </button>
        </div>

        <!-- API Key Scope -->
        <label class="block space-y-1.5">
          <span class="flex items-center gap-1.5 text-[11px] font-semibold text-text-muted">
            <Key class="size-3" />
            API Key Scope
          </span>
          <select
            bind:value={keyId}
            aria-label="API key to bill the turn to"
            class="h-8 w-full rounded-lg border border-border bg-surface px-2.5 text-xs text-text-main focus:border-brand-500 focus:outline-none cursor-pointer"
          >
            <option value="">Global scope (no key)</option>
            {#each keys as k (k.id)}
              <option value={k.id}>{k.name || k.keyDisplay || k.id}</option>
            {/each}
          </select>
        </label>

        <!-- System Prompt + Presets -->
        <div class="space-y-1.5">
          <div class="flex items-center justify-between">
            <span class="text-[11px] font-semibold text-text-muted">System Prompt</span>
            {#if systemPrompt}
              <button
                type="button"
                onclick={() => (systemPrompt = '')}
                class="text-[10px] text-text-muted hover:text-rose-500 cursor-pointer"
              >
                Clear
              </button>
            {/if}
          </div>
          <textarea
            bind:value={systemPrompt}
            rows="4"
            placeholder="Optional instructions prepended to this conversation..."
            class="w-full rounded-lg border border-border bg-surface p-2.5 text-xs text-text-main placeholder:text-text-subtle focus:border-brand-500 focus:outline-none resize-y"
          ></textarea>
          <div class="flex flex-wrap gap-1">
            {#each SYSTEM_PRESETS as preset}
              <button
                type="button"
                onclick={() => (systemPrompt = preset.text)}
                class="rounded-md border border-border bg-surface px-2 py-0.5 text-[10px] font-medium text-text-muted transition-colors hover:border-brand-500/40 hover:text-text-main cursor-pointer"
              >
                {preset.label}
              </button>
            {/each}
          </div>
        </div>

        <!-- Temperature Slider -->
        <div class="space-y-1.5">
          <div class="flex items-center justify-between text-[11px]">
            <span class="font-semibold text-text-muted">Temperature</span>
            <span class="font-mono text-text-main">
              {temperature === null ? 'Default' : temperature.toFixed(1)}
              {#if temperature !== null}
                <button
                  type="button"
                  onclick={() => (temperature = null)}
                  class="ml-1.5 font-sans text-[10px] text-brand-500 hover:underline cursor-pointer"
                >
                  Reset
                </button>
              {/if}
            </span>
          </div>
          <input
            type="range"
            min="0"
            max="2"
            step="0.1"
            value={temperature ?? 1}
            oninput={(e) => (temperature = Number((e.currentTarget as HTMLInputElement).value))}
            aria-label="Temperature"
            class="w-full accent-brand-500 cursor-pointer"
          />
        </div>

        <!-- Max Tokens -->
        <div class="space-y-1.5">
          <label class="block space-y-1.5">
            <span class="text-[11px] font-semibold text-text-muted">Max Output Tokens</span>
            <input
              type="number"
              min="1"
              step="128"
              bind:value={maxTokens}
              placeholder="Model default"
              class="h-8 w-full rounded-lg border border-border bg-surface px-2.5 font-mono text-xs text-text-main placeholder:font-sans placeholder:text-text-subtle focus:border-brand-500 focus:outline-none"
            />
          </label>
          <div class="flex flex-wrap gap-1">
            {#each [
              { label: 'Auto', value: '' },
              { label: '2048', value: '2048' },
              { label: '4096', value: '4096' },
              { label: '8192', value: '8192' },
              { label: '16384', value: '16384' },
            ] as preset (preset.label)}
              <button
                type="button"
                onclick={() => (maxTokens = preset.value)}
                class="rounded-md border px-2 py-0.5 font-mono text-[10px] font-medium transition-colors cursor-pointer {maxTokens.trim() === preset.value
                  ? 'border-brand-500/40 bg-brand-500/15 text-brand-600 dark:text-brand-400'
                  : 'border-border bg-surface text-text-muted hover:border-brand-500/40 hover:text-text-main'}"
              >
                {preset.label}
              </button>
            {/each}
          </div>
          <p class="text-[10px] leading-relaxed text-text-subtle">
            Reasoning models share this budget between thinking and final output. Set 4096+ if a provider truncates early.
          </p>
        </div>

        <!-- Reasoning Effort -->
        <div class="space-y-1.5">
          <span class="text-[11px] font-semibold text-text-muted">Reasoning Effort</span>
          <div class="grid grid-cols-4 gap-1 rounded-lg border border-border bg-surface p-0.5">
            {#each [
              { id: '', label: 'Auto' },
              { id: 'low', label: 'Low' },
              { id: 'medium', label: 'Med' },
              { id: 'high', label: 'High' },
            ] as opt (opt.id)}
              <button
                type="button"
                onclick={() => (reasoningEffort = opt.id)}
                class="rounded-md py-1 text-[11px] font-medium transition-colors cursor-pointer {reasoningEffort === opt.id
                  ? 'bg-brand-500 text-white shadow-2xs'
                  : 'text-text-muted hover:text-text-main'}"
              >
                {opt.label}
              </button>
            {/each}
          </div>
        </div>
      </aside>
    {/if}
  </div>
</div>

<!-- Lightbox Preview for Attached / Generated Images -->
{#if lightboxImage}
  <div
    transition:fade={{ duration: 140 }}
    class="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
    onclick={(e) => {
      if (e.target === e.currentTarget) lightboxImage = null
    }}
    onkeydown={(e) => {
      if (e.key === 'Escape') lightboxImage = null
    }}
    role="dialog"
    aria-modal="true"
    aria-label="Image preview"
    tabindex="-1"
  >
    <div class="relative max-h-[88vh] max-w-[92vw]">
      <button
        type="button"
        onclick={() => (lightboxImage = null)}
        class="absolute -right-2 -top-2 z-10 flex size-8 items-center justify-center rounded-full border border-white/20 bg-black/70 text-white hover:bg-black cursor-pointer"
        aria-label="Close image preview"
      >
        <X class="size-4" />
      </button>
      <img
        src={lightboxImage.src}
        alt={lightboxImage.alt}
        class="max-h-[85vh] max-w-[90vw] rounded-xl border border-white/15 object-contain shadow-2xl"
      />
    </div>
  </div>
{/if}

<style>
  @keyframes pgMsgIn {
    from {
      opacity: 0;
      transform: translateY(6px);
    }
    to {
      opacity: 1;
      transform: translateY(0);
    }
  }

  .pg-msg-enter {
    animation: pgMsgIn 220ms cubic-bezier(0.22, 1, 0.36, 1) both;
  }

  @keyframes pgDotPulse {
    0%,
    80%,
    100% {
      opacity: 0.3;
      transform: scale(0.85);
    }
    40% {
      opacity: 1;
      transform: scale(1);
    }
  }

  .pg-dot {
    width: 6px;
    height: 6px;
    border-radius: 9999px;
    background: var(--color-text-muted, #888);
    animation: pgDotPulse 1.1s infinite ease-in-out;
  }

  @keyframes pgCursorBlink {
    0%,
    49% {
      opacity: 1;
    }
    50%,
    100% {
      opacity: 0;
    }
  }

  /* Scoped rich Markdown typography (headings, tables, lists, blockquotes, code cards) */
  :global(.pg-prose) {
    line-height: 1.65;
    word-break: break-word;
  }

  :global(.pg-prose > *:first-child) {
    margin-top: 0;
  }

  :global(.pg-prose > *:last-child) {
    margin-bottom: 0;
  }

  :global(.pg-prose.pg-streaming > p:last-child::after),
  :global(.pg-prose.pg-streaming > ul:last-child > li:last-child::after),
  :global(.pg-prose.pg-streaming > ol:last-child > li:last-child::after) {
    content: '';
    display: inline-block;
    width: 2px;
    height: 1em;
    margin-left: 3px;
    vertical-align: -0.15em;
    border-radius: 1px;
    background: var(--color-brand-500, #6366f1);
    animation: pgCursorBlink 900ms steps(1) infinite;
  }

  :global(.pg-prose p) {
    margin: 0.6em 0;
  }

  :global(.pg-prose h1),
  :global(.pg-prose h2),
  :global(.pg-prose h3),
  :global(.pg-prose h4) {
    font-weight: 700;
    line-height: 1.3;
    margin: 1.1em 0 0.45em;
    color: var(--color-text-main, inherit);
  }

  :global(.pg-prose h1) {
    font-size: 1.25rem;
    padding-bottom: 0.3em;
    border-bottom: 1px solid var(--color-border, rgba(128, 128, 128, 0.25));
  }

  :global(.pg-prose h2) {
    font-size: 1.1rem;
  }

  :global(.pg-prose h3) {
    font-size: 0.98rem;
  }

  :global(.pg-prose ul),
  :global(.pg-prose ol) {
    margin: 0.55em 0;
    padding-left: 1.45em;
  }

  :global(.pg-prose ul) {
    list-style-type: disc;
  }

  :global(.pg-prose ol) {
    list-style-type: decimal;
  }

  :global(.pg-prose li) {
    margin: 0.25em 0;
  }

  :global(.pg-prose li > ul),
  :global(.pg-prose li > ol) {
    margin: 0.2em 0;
  }

  :global(.pg-prose blockquote) {
    margin: 0.75em 0;
    padding: 0.4em 0.9em;
    border-left: 3px solid var(--color-brand-500, #6366f1);
    background: var(--color-surface-2, rgba(128, 128, 128, 0.08));
    border-radius: 0 0.5rem 0.5rem 0;
    color: var(--color-text-muted, inherit);
  }

  :global(.pg-prose hr) {
    margin: 1em 0;
    border: 0;
    border-top: 1px solid var(--color-border, rgba(128, 128, 128, 0.25));
  }

  :global(.pg-prose a) {
    color: var(--color-brand-500, #6366f1);
    text-decoration: underline;
    text-underline-offset: 2px;
  }

  :global(.pg-prose a:hover) {
    opacity: 0.85;
  }

  :global(.pg-prose :not(pre) > code) {
    font-family: var(--font-code, ui-monospace, SFMono-Regular, Menlo, monospace);
    font-size: 0.85em;
    padding: 0.12em 0.4em;
    border-radius: 0.375rem;
    border: 1px solid var(--color-border, rgba(128, 128, 128, 0.25));
    background: var(--color-surface-2, rgba(128, 128, 128, 0.12));
  }

  /* Markdown Tables */
  :global(.pg-prose .pg-table-wrap) {
    margin: 0.85em 0;
    width: 100%;
    overflow-x: auto;
    border-radius: 0.75rem;
    border: 1px solid var(--color-border, rgba(128, 128, 128, 0.28));
    background: var(--color-surface, transparent);
  }

  :global(.pg-prose table) {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.8125rem;
    line-height: 1.5;
  }

  :global(.pg-prose thead th) {
    background: var(--color-surface-2, rgba(128, 128, 128, 0.1));
    font-weight: 600;
    text-align: left;
    padding: 0.55rem 0.85rem;
    border-bottom: 1px solid var(--color-border, rgba(128, 128, 128, 0.28));
    white-space: nowrap;
  }

  :global(.pg-prose tbody td) {
    padding: 0.5rem 0.85rem;
    border-bottom: 1px solid var(--color-border-subtle, rgba(128, 128, 128, 0.18));
    vertical-align: top;
  }

  :global(.pg-prose tbody tr:last-child td) {
    border-bottom: 0;
  }

  :global(.pg-prose tbody tr:nth-child(even)) {
    background: color-mix(in srgb, var(--color-surface-2, #888) 40%, transparent);
  }

  /* Fenced Code Cards */
  :global(.pg-prose .pg-code-card) {
    margin: 0.8em 0;
    overflow: hidden;
    border-radius: 0.75rem;
    border: 1px solid var(--color-border, rgba(128, 128, 128, 0.28));
    background: var(--color-surface-2, rgba(128, 128, 128, 0.08));
  }

  :global(.pg-prose .pg-code-head) {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.35rem 0.75rem;
    border-bottom: 1px solid var(--color-border-subtle, rgba(128, 128, 128, 0.2));
    background: var(--color-surface-2, rgba(128, 128, 128, 0.12));
    font-size: 0.6875rem;
  }

  :global(.pg-prose .pg-code-lang) {
    font-family: var(--font-code, ui-monospace, SFMono-Regular, Menlo, monospace);
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--color-text-muted, #888);
    font-weight: 600;
  }

  :global(.pg-prose .pg-code-copy) {
    font-size: 0.6875rem;
    font-weight: 500;
    padding: 0.15rem 0.5rem;
    border-radius: 0.375rem;
    color: var(--color-text-muted, #888);
    cursor: pointer;
    transition: background-color 140ms ease, color 140ms ease;
  }

  :global(.pg-prose .pg-code-copy:hover) {
    background: var(--color-surface-3, rgba(128, 128, 128, 0.2));
    color: var(--color-text-main, inherit);
  }

  :global(.pg-prose .pg-code-copy.pg-copied) {
    color: #10b981;
  }

  :global(.pg-prose .pg-code-pre) {
    margin: 0;
    padding: 0.85rem;
    overflow-x: auto;
    font-family: var(--font-code, ui-monospace, SFMono-Regular, Menlo, monospace);
    font-size: 0.78rem;
    line-height: 1.55;
  }

  :global(.pg-prose .pg-md-img) {
    max-width: 100%;
    max-height: 360px;
    border-radius: 0.75rem;
    border: 1px solid var(--color-border, rgba(128, 128, 128, 0.25));
    margin: 0.65em 0;
    cursor: zoom-in;
  }

  :global(.pg-prose-muted) {
    color: var(--color-text-muted, inherit);
  }
</style>
