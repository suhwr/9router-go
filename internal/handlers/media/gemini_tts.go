package media

import (
	"encoding/base64"
	json "encoding/json/v2"
	"fmt"
	"strings"
)

// The request lane itself (forwardGeminiTTS / tryGeminiTTSConn) is the
// fork's implementation in tts_forward.go, which also serves Antigravity and
// OAuth credentials and converts the PCM answer to WAV/MP3; this file keeps
// upstream's pure helpers.
//
// Gemini TTS is a native generateContent model, not an OpenAI audio/speech
// endpoint: the generic forward dialled …/openai/v1/audio/speech, which
// Google answers 404 under every credential. The native shape is the same
// contents/parts body the image lane speaks, with responseModalities AUDIO
// and the voice under generationConfig.speech_config, and audio back as an
// inlineData part. Vendor docs (ai.google.dev/gemini-api/docs/speech-
// generation): model gemini-2.5-flash-preview-tts, voice_name e.g. "Kore".

// geminiTTSDefaultVoice is the voice used when the client names none. Kore is
// the vendor's documented example voice and one of the catalog's prebuilt
// voices (gemini-tts-voices).
const geminiTTSDefaultVoice = "Kore"

// geminiTTSVoice resolves the prebuilt voice for one request: the OpenAI
// voice field wins unless it is a placeholder (alloy/default/empty), in which
// case the model id's voice segment (model/voice, the MiMo-style spelling) is
// honoured, then the default.
func geminiTTSVoice(voice, model string) string {
	v := strings.TrimSpace(voice)
	if v == "" || v == "alloy" || v == "default" {
		if _, after, ok := strings.Cut(model, "/"); ok && strings.TrimSpace(after) != "" {
			v = strings.TrimSpace(after)
		} else {
			v = geminiTTSDefaultVoice
		}
	}
	return v
}

// geminiTTSModelID strips a model/voice segment back to the bare model id the
// native route addresses.
func geminiTTSModelID(model string) string {
	if before, _, ok := strings.Cut(model, "/"); ok && before != "" {
		return before
	}
	return model
}

// geminiTTSPayload builds the native generateContent body for one utterance.
func geminiTTSPayload(input, voice string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"contents": []any{map[string]any{"parts": []any{map[string]string{"text": input}}}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speech_config": map[string]any{
				"voice_config": map[string]any{
					"prebuilt_voice_config": map[string]string{"voice_name": voice},
				},
			},
		},
	})
}

// geminiAudioFromGenerateContent extracts the audio bytes from a native
// generateContent response: candidates[].content.parts[].inlineData.
func geminiAudioFromGenerateContent(body []byte) ([]byte, string, error) {
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, "", err
	}
	for _, c := range parsed.Candidates {
		for _, p := range c.Content.Parts {
			if p.InlineData == nil || p.InlineData.Data == "" {
				continue
			}
			audio, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
			if err != nil {
				return nil, "", fmt.Errorf("decode gemini audio: %w", err)
			}
			return audio, p.InlineData.MimeType, nil
		}
	}
	return nil, "", fmt.Errorf("gemini returned no audio")
}
