import type { ModelCaps } from '../api/client'
import { effectiveModelKind, type ModelServiceKind } from './modelKindInference'
import { getModelCaps } from './models'

export interface ModelModalities {
  kind: ModelServiceKind
  reasoning: boolean
  search: boolean
  jailbreak: boolean
  free: boolean
  input: {
    text: boolean
    doc: boolean
    image: boolean
    video: boolean
    audio: boolean
  }
  output: {
    text: boolean
    image: boolean
    video: boolean
    audio: boolean
    embedding: boolean
  }
}

function bareLower(modelId: string): string {
  let clean = (modelId || '').trim()
  const paren = clean.indexOf('(')
  if (paren !== -1) clean = clean.slice(0, paren).trim()
  const slash = clean.lastIndexOf('/')
  if (slash !== -1) clean = clean.slice(slash + 1)
  return clean.toLowerCase()
}

function heuristicDocInput(idLower: string): boolean {
  return (
    /claude-(3|4|5|sonnet|opus|haiku)/.test(idLower) ||
    /gemini-(1\.5|2|3|4)/.test(idLower) ||
    /gpt-(4o|4\.1|4\.5|5|6)/.test(idLower) ||
    /\bo[134]($|-|\.)/.test(idLower) ||
    /kimi-k[23]/.test(idLower) ||
    /qwen(3\.[5-9]|2\.5-vl|3-vl|-vl)/.test(idLower) ||
    /grok-[34]/.test(idLower) ||
    /mistral-large|pixtral/.test(idLower)
  )
}

function heuristicVideoInput(idLower: string): boolean {
  return (
    /gemini-(1\.5|2|3|4)/.test(idLower) ||
    /qwen(2\.5-vl|3-vl|3\.[5-9])/.test(idLower) ||
    /mimo-(v2-)?omni/.test(idLower) ||
    /kimi-k(2\.5|2\.7|3)/.test(idLower) ||
    /glm-(4\.[5-9]v|5v)/.test(idLower) ||
    /internvl/.test(idLower)
  )
}

function heuristicAudioInput(idLower: string): boolean {
  return (
    /gemini-(1\.5|2|3|4)/.test(idLower) ||
    /gpt-4o-audio|gpt-4o-realtime|gpt-realtime/.test(idLower) ||
    /mimo-(v2-)?omni|qwen(\d(\.\d)?)?-omni/.test(idLower) ||
    /stepaudio|voxtral/.test(idLower)
  )
}

function heuristicImageEditInput(idLower: string): boolean {
  return /gpt-image|gemini|nano-?banana|kontext|edit|seedream|flux-?2|grok-imagine-image|midjourney|qwen-image/.test(
    idLower,
  )
}

function heuristicVideoRefImageInput(idLower: string): boolean {
  return /veo|sora|wan\d|kling|runway|gen[34]|seedance|hailuo|vidu|luma|ray-2|grok-imagine-video/.test(idLower)
}

function heuristicMultimodalEmbed(idLower: string): boolean {
  return /nvclip|vlm-embed|embed-vl|gemini-embedding-2/.test(idLower)
}

const MODALITY_CACHE_LIMIT = 4096
const modalityCache = new Map<string, ModelModalities>()

function simpleCapsCacheKey(modelId: string, serverCaps?: Partial<ModelCaps> | null): string | null {
  if (!serverCaps) return modelId
  const keys = Object.keys(serverCaps)
  if (keys.length === 0) return modelId
  for (let i = 0; i < keys.length; i++) {
    const k = keys[i]
    if (k !== 'vision' && k !== 'reasoning' && k !== 'audioInput') return null
  }
  return `${modelId}\0${serverCaps.vision ?? ''}\0${serverCaps.reasoning ?? ''}\0${serverCaps.audioInput ?? ''}`
}

/**
 * Resolves full granular Input & Output modalities and feature flags for a model.
 * Combines explicit custom-model flags, server `/api/models/caps` data (including
 * user capability overrides), service kind, and family heuristics.
 */
export function getModelModalities(
  modelId: string,
  modelObj?: unknown,
  serverCaps?: Partial<ModelCaps> | null,
): ModelModalities {
  const obj = modelObj && typeof modelObj === 'object' ? (modelObj as Record<string, unknown>) : null
  const cacheKey = obj === null ? simpleCapsCacheKey(modelId, serverCaps) : null
  if (cacheKey !== null) {
    const hit = modalityCache.get(cacheKey)
    if (hit) return hit
  }
  const result = computeModelModalities(modelId, obj, serverCaps)
  if (cacheKey !== null) {
    if (modalityCache.size >= MODALITY_CACHE_LIMIT) {
      modalityCache.clear()
    }
    modalityCache.set(cacheKey, result)
  }
  return result
}

function computeModelModalities(
  modelId: string,
  obj: Record<string, unknown> | null,
  serverCaps?: Partial<ModelCaps> | null,
): ModelModalities {
  const objCaps = obj?.caps && typeof obj.caps === 'object' ? (obj.caps as Record<string, unknown>) : null
  const idLower = bareLower(modelId || String(obj?.id || ''))
  const kind = effectiveModelKind(obj ?? modelId)
  const clientCaps = getModelCaps(modelId, obj)

  const resolveFlag = (
    serverVal: boolean | undefined,
    objVal: unknown,
    fallback: boolean,
  ): boolean => {
    if (typeof objVal === 'boolean') return objVal
    if (typeof serverVal === 'boolean') return serverVal
    return fallback
  }

  // Non-LLM media lanes have well-defined input/output directions.
  if (kind === 'embedding') {
    return {
      kind,
      reasoning: false,
      search: false,
      jailbreak: false,
      free: Boolean(serverCaps?.free || obj?.isFree || objCaps?.free),
      input: {
        text: true,
        doc: false,
        image: resolveFlag(serverCaps?.vision, objCaps?.vision, heuristicMultimodalEmbed(idLower)),
        video: false,
        audio: false,
      },
      output: {
        text: false,
        image: false,
        video: false,
        audio: false,
        embedding: true,
      },
    }
  }

  if (kind === 'stt') {
    return {
      kind,
      reasoning: false,
      search: false,
      jailbreak: false,
      free: Boolean(serverCaps?.free || obj?.isFree || objCaps?.free),
      input: {
        text: false,
        doc: false,
        image: false,
        video: false,
        audio: true,
      },
      output: {
        text: true,
        image: false,
        video: false,
        audio: false,
        embedding: false,
      },
    }
  }

  if (kind === 'tts') {
    return {
      kind,
      reasoning: false,
      search: false,
      jailbreak: false,
      free: Boolean(serverCaps?.free || obj?.isFree || objCaps?.free),
      input: {
        text: true,
        doc: false,
        image: false,
        video: false,
        audio: false,
      },
      output: {
        text: false,
        image: false,
        video: false,
        audio: true,
        embedding: false,
      },
    }
  }

  if (kind === 'video') {
    return {
      kind,
      reasoning: false,
      search: false,
      jailbreak: Boolean(serverCaps?.jailbreak || objCaps?.jailbreak),
      free: Boolean(serverCaps?.free || obj?.isFree || objCaps?.free),
      input: {
        text: true,
        doc: false,
        image: resolveFlag(serverCaps?.vision, objCaps?.vision, heuristicVideoRefImageInput(idLower)),
        video: false,
        audio: false,
      },
      output: {
        text: false,
        image: false,
        video: true,
        audio: false,
        embedding: false,
      },
    }
  }

  if (kind === 'image') {
    const nativeChatImage = /gemini.*image|nano-?banana/.test(idLower)
    return {
      kind,
      reasoning: false,
      search: false,
      jailbreak: Boolean(serverCaps?.jailbreak || objCaps?.jailbreak),
      free: Boolean(serverCaps?.free || obj?.isFree || objCaps?.free),
      input: {
        text: true,
        doc: false,
        image: resolveFlag(serverCaps?.vision, objCaps?.vision, heuristicImageEditInput(idLower)),
        video: false,
        audio: false,
      },
      output: {
        text: nativeChatImage,
        image: true,
        video: false,
        audio: false,
        embedding: false,
      },
    }
  }

  // LLM / chat models
  const hasImageIn = resolveFlag(serverCaps?.vision, objCaps?.vision, clientCaps.vision)
  const hasDocIn = resolveFlag(serverCaps?.pdf, objCaps?.pdf, heuristicDocInput(idLower))
  const hasVideoIn = resolveFlag(serverCaps?.videoInput, objCaps?.videoInput, heuristicVideoInput(idLower))
  const hasAudioIn = resolveFlag(
    serverCaps?.audioInput,
    objCaps?.audioInput,
    clientCaps.audioInput || heuristicAudioInput(idLower),
  )
  const hasReasoning = resolveFlag(serverCaps?.reasoning, objCaps?.reasoning, clientCaps.reasoning)

  const hasImageOut = resolveFlag(
    serverCaps?.imageOutput,
    objCaps?.imageOutput,
    Boolean(obj?.imageGen),
  )
  const hasVideoOut = resolveFlag(serverCaps?.videoOutput, objCaps?.videoOutput, false)
  const hasAudioOut = resolveFlag(
    serverCaps?.audioOutput,
    objCaps?.audioOutput,
    /audio-preview|realtime|omni|native-?audio/i.test(idLower),
  )

  return {
    kind: 'llm',
    reasoning: hasReasoning,
    search: resolveFlag(serverCaps?.search, objCaps?.search, false),
    jailbreak: resolveFlag(serverCaps?.jailbreak, objCaps?.jailbreak, false),
    free: Boolean(serverCaps?.free || obj?.isFree || objCaps?.free),
    input: {
      text: true,
      doc: hasDocIn,
      image: hasImageIn,
      video: hasVideoIn,
      audio: hasAudioIn,
    },
    output: {
      text: true,
      image: hasImageOut,
      video: hasVideoOut,
      audio: hasAudioOut,
      embedding: false,
    },
  }
}
