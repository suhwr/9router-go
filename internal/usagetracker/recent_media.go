package usagetracker

import "regexp"

// mediaEndpointRe matches every non-LLM surface whose completed requests stay
// visible in recent activity even when the upstream reports no token counts,
// and which must not be collapsed by the per-minute dedup: two billable media
// calls in the same minute are still two requests. The pattern covers image,
// video, audio (STT/TTS/music/sound), moderation, embeddings, rerank, web
// search/fetch and system-one endpoints.
var mediaEndpointRe = regexpMustCompileMedia()

func regexpMustCompileMedia() *regexp.Regexp {
	return regexp.MustCompile(`^(?:/api)?/v1/(?:images/(?:generations|edits)(?:$|[/?].*)|videos/.*|audio/.*|moderations(?:$|[/?].*)|embeddings(?:$|[/?].*)|multimodal-embeddings(?:$|[/?].*)|rerank(?:$|[/?].*)|search(?:$|[/?].*)|web/fetch(?:$|[/?].*)|scrape(?:$|[/?].*)|systemone(?:$|[/?].*))`)
}

func recentMediaEndpoint(endpoint string) bool {
	return imageEndpointRe.MatchString(endpoint) || mediaEndpointRe.MatchString(endpoint)
}
