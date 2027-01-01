// Service-kind inference for a model id, ported from upstream
// inferKindFromUnknownModelId (src/app/api/v1/models/route.js).
//
// It exists because the dashboard writes a custom-model row before anything
// knows what the model is. The import paths used to hardcode `type: 'llm'`,
// which the gateway then believed: modelKind() reads the stored `type` first,
// so a row saying "llm" is an LLM even when its id ends in `-tts`. That is how
// veo-3.1-generate-preview, lyria-3.5, gemini-3.8-flash-tts and
// gemini-nano-banana-2.1 ended up listed as chat models on /v1/models.
//
// The regexes are upstream's, in upstream's order — embedding, then tts, then
// image — so a row written here resolves to the same kind the Node gateway
// would infer for the same id.

/** Service kinds a custom-model row can carry. */
export type ModelServiceKind = 'llm' | 'embedding' | 'tts' | 'stt' | 'image' | 'video' | 'moderation'

const EMBEDDING_HINT = /embed|\bbge-|\bvoyage-\d|\bnvclip\b/i
const TTS_HINT =
  /tts|speech|audio|voice|kokoro|fastpitch|tacotron|elevenlabs|eleven_(v\d|flash|multilingual|turbo)|cosyvoice|chatterbox|orpheus|playdialog|inworld-tts/i
const IMAGE_HINT =
  /image|imagen|dall-?e|flux|sdxl|sd-|stable-diffusion|nano-?banana|seedream|midjourney|ideogram|recraft|kontext|hidream|krea|kolors|pixart|cogview|wanx|z-image|playground-v\d/i

// A chat model whose id merely contains a media word. Checked before every
// positive hint, because upstream's `audio` branch claims ids like
// stepaudio-2.5-chat and gpt-4o-audio-preview: filing a working chat model as
// TTS removes it from the default listing, which is a worse failure than
// leaving a media model in.
//
// The `audio` spellings are the native audio-in/audio-out chat models — they
// speak the chat protocol and belong in the LLM list, unlike a synthesis model
// that only answers /v1/audio/speech.
const CHAT_DESPITE_MEDIA_WORD =
  /-(chat|instruct|realtime|thinking|reasoner)\b|\bchat-|native-?audio|audio-preview/i

// Video generation models reachable through /v1/videos/generations.
// Image-specialized models from video vendors (e.g. kling-image-4.0, gen4_image)
// are excluded so they stay in IMAGE_HINT.
const VIDEO_HINT =
  /\bveo\b|veo-|\bsora\b|sora-|video|seedance|hailuo|vidu|luma-ray|ray-2|cogvideo|mochi-1|pika-|gen[34]a?_turbo|\bwan\d|\bkling\b/i

// Speech recognition is the opposite direction of TTS and must not be caught by
// the "speech" or "audio" hints. Checked first, like notTTSName in the Go
// providers package.
const STT_HINT = /speech[-_]?to[-_]?text|\b(stt|asr|whisper)\b|transcri|parakeet|scribe[-_]v\d/i
const MODERATION_HINT = /moderation|omni-moderation/i

/**
 * Infers the service kind of a model from its id alone.
 *
 * Returns 'llm' when no hint matches, which is both upstream's fallback and the
 * safe answer: a misclassified chat model disappears from the default listing,
 * so an unknown id stays where a client can still reach it.
 */
export function inferModelKind(modelId: string): ModelServiceKind {
  const id = (modelId || '').trim()
  if (!id) return 'llm'

  if (CHAT_DESPITE_MEDIA_WORD.test(id)) return 'llm'

  // Checked before the TTS hint so "speech" and "audio" cannot claim a
  // recognition id. 'stt' is one of the kinds the gateway's own
  // nonLLMServiceKinds knows, so returning it keeps whisper out of the chat
  // list instead of only steering it away from TTS.
  if (MODERATION_HINT.test(id)) return 'moderation'
  if (STT_HINT.test(id)) return 'stt'

  if (EMBEDDING_HINT.test(id)) return 'embedding'
  if (TTS_HINT.test(id)) return 'tts'
  // Explicit image markers beat video vendor names (e.g. kling-image-4.0, gen4_image).
  if (/image|imagen/i.test(id) && !/video/i.test(id)) return 'image'
  if (VIDEO_HINT.test(id)) return 'video'
  if (IMAGE_HINT.test(id)) return 'image'
  return 'llm'
}

const NON_LLM_KINDS = new Set<ModelServiceKind>(['embedding', 'tts', 'stt', 'image', 'video', 'moderation'])

/**
 * Resolves the effective service kind of a model row (builtin or custom).
 *
 * Explicit non-LLM stored types (`image`, `video`, `tts`, `stt`, `embedding`)
 * are trusted verbatim. Rows stored as `llm`/`chat`/empty (including legacy
 * custom-model imports that hardcoded `type: 'llm'`) are re-inferred from
 * their model id so media models still surface accurately in Media Providers.
 */
export function effectiveModelKind(model: unknown, fallback: ModelServiceKind = 'llm'): ModelServiceKind {
  if (typeof model === 'string') {
    const inferred = inferModelKind(model)
    return inferred || fallback
  }
  if (!model || typeof model !== 'object') return fallback
  const obj = model as Record<string, unknown>
  const rawType = String(obj.type || obj.kind || '').trim().toLowerCase()
  if (NON_LLM_KINDS.has(rawType as ModelServiceKind)) {
    return rawType as ModelServiceKind
  }
  const id = String(obj.id || obj.name || '').trim()
  if (id) {
    const inferred = inferModelKind(id)
    if (inferred !== 'llm') return inferred
  }
  return fallback
}

/**
 * Reports whether a model (custom or builtin) should appear under a given media
 * provider kind tab (`image`, `video`, `tts`, `stt`, `embedding`).
 *
 * Matches either by `effectiveModelKind` OR by explicit output modality flags
 * (e.g. a compatible model tagged with `caps.imageOutput` or `caps.audioOutput`
 * on the Providers page).
 */
export function modelMatchesMediaKind(
  model: unknown,
  kind: string,
  serverCaps?: {
    imageOutput?: boolean
    audioOutput?: boolean
    videoOutput?: boolean
  } | null,
): boolean {
  const k = kind.trim().toLowerCase()
  if (!k) return false
  if (effectiveModelKind(model) === k) return true
  const obj = model && typeof model === 'object' ? (model as Record<string, unknown>) : null
  const caps = obj?.caps && typeof obj.caps === 'object' ? (obj.caps as Record<string, unknown>) : null
  if (k === 'image' && (caps?.imageOutput === true || serverCaps?.imageOutput === true)) return true
  if (k === 'video' && (caps?.videoOutput === true || serverCaps?.videoOutput === true)) return true
  if (k === 'tts' && (caps?.audioOutput === true || serverCaps?.audioOutput === true)) return true
  return false
}

/**
 * Builds the `alias|id|type` key a customModels row is stored under, with the
 * type inferred from the id.
 *
 * The key's third segment and the value's `type` field have to agree — the
 * gateway reads the value, the dashboard de-duplicates on the key — so both
 * come from one call rather than two places that can drift.
 */
export function customModelKeyFor(alias: string, modelId: string, storedKind?: string): string {
  // Plain string, not ModelServiceKind: a kv row carries whatever an earlier
  // build or a hand edit wrote, and a delete must address the key that exists.
  const kind = storedKind?.trim() || inferModelKind(modelId)
  return `${alias}|${modelId}|${kind}`
}
