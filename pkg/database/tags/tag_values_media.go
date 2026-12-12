// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This file is part of Zaparoo Core.
//
// Zaparoo Core is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// Zaparoo Core is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.

package tags

import (
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/ZaparooProject/go-slugs"
)

// Values for films, TV and music, written by the media-server scrapers.

// SourceListSlug converts a value taken from a source's published list to
// its tag spelling: lower case, "&" to "and", "+" to "plus", apostrophes
// dropped, and every other run of punctuation or space one dash.
// "Laid-Back/Mellow" becomes "laid-back-mellow".
func SourceListSlug(raw string) string {
	s := strings.ToLower(raw)
	s = strings.NewReplacer("&", " and ", "+", " plus ", "'", "", "’", "").Replace(s)
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}), "-")
}

// filmGenreValues is the union of TMDB's movie and TV genres and TheTVDB's,
// with TMDB's paired genres ("Action & Adventure") split.
var filmGenreValues = []TagValue{
	"action", "adventure", "animation", "anime", "awards-show", "children", "comedy", "crime",
	"documentary", "drama", "family", "fantasy", "food", "game-show", "history",
	"home-and-garden", "horror", "indie", "martial-arts", "mini-series", "music", "musical",
	"mystery", "news", "podcast", "politics", "reality", "romance", "science-fiction", "soap",
	"sport", "suspense", "talk-show", "thriller", "travel", "tv-movie", "war", "western",
}

// filmGenreAliases maps other spellings, by SourceListSlug, to their values.
// A paired genre maps to both halves.
var filmGenreAliases = sync.OnceValue(func() map[string][]TagValue {
	return map[string][]TagValue{
		"sci-fi":                      {"science-fiction"},
		"scifi":                       {"science-fiction"},
		"sf":                          {"science-fiction"},
		"kids":                        {"children"},
		"childrens":                   {"children"},
		"talk":                        {"talk-show"},
		"sports":                      {"sport"},
		"miniseries":                  {"mini-series"},
		"tv-mini-series":              {"mini-series"},
		"film-tv-movie":               {"tv-movie"},
		"gameshow":                    {"game-show"},
		"awards":                      {"awards-show"},
		"action-and-adventure":        {"action", "adventure"},
		"sci-fi-and-fantasy":          {"science-fiction", "fantasy"},
		"science-fiction-and-fantasy": {"science-fiction", "fantasy"},
		"war-and-politics":            {"war", "politics"},
	}
})

// LookupFilmGenre resolves a film or TV genre name to its filmgenre values.
// ok is false for a genre the list lacks.
func LookupFilmGenre(raw string) (values []TagValue, ok bool) {
	key := SourceListSlug(raw)
	if IsCanonicalValue(TagTypeFilmGenre, TagValue(key)) {
		return []TagValue{TagValue(key)}, true
	}
	values, ok = filmGenreAliases()[key]
	return values, ok
}

// musicGenreValues are AllMusic's 21 top-level genres.
var musicGenreValues = []TagValue{
	"avant-garde", "blues", "childrens", "classical", "comedy-spoken", "country",
	"easy-listening", "electronic", "folk", "holiday", "international", "jazz", "latin",
	"new-age", "pop-rock", "rap", "r-and-b", "reggae", "religious", "stage-and-screen", "vocal",
}

var musicGenreAliases = sync.OnceValue(func() map[string]TagValue {
	return map[string]TagValue{
		"hip-hop":          "rap",
		"hiphop":           "rap",
		"hip-hop-rap":      "rap",
		"rap-hip-hop":      "rap",
		"rock":             "pop-rock",
		"pop":              "pop-rock",
		"rock-pop":         "pop-rock",
		"pop-and-rock":     "pop-rock",
		"soundtrack":       "stage-and-screen",
		"soundtracks":      "stage-and-screen",
		"stage-screen":     "stage-and-screen",
		"rnb":              "r-and-b",
		"r-b":              "r-and-b",
		"rhythm-and-blues": "r-and-b",
		"children":         "childrens",
		"kids":             "childrens",
		"comedy":           "comedy-spoken",
		"spoken-word":      "comedy-spoken",
		"spoken":           "comedy-spoken",
		"electronica":      "electronic",
		"world":            "international",
		"world-music":      "international",
		"avantgarde":       "avant-garde",
		"religious-music":  "religious",
	}
})

// LookupMusicGenre resolves a music genre name to one of AllMusic's
// top-level genres. ok is false for any other genre; the caller stores that
// as a musicstyle instead.
func LookupMusicGenre(raw string) (value TagValue, ok bool) {
	key := SourceListSlug(raw)
	if IsCanonicalValue(TagTypeMusicGenre, TagValue(key)) {
		return TagValue(key), true
	}
	value, ok = musicGenreAliases()[key]
	return value, ok
}

// musicThemeValues are AllMusic's themes, converted with SourceListSlug.
var musicThemeValues = []TagValue{
	"action", "adventure", "affection-fondness", "affirmation", "anger-hostility", "animals",
	"anniversary", "argument", "at-the-beach", "at-the-office", "autumn", "award-winners",
	"awareness", "background-music", "barbeque", "biographical", "birth", "birthday", "breakup",
	"cars", "catharsis", "celebration", "celebrities", "children", "christmas", "christmas-party",
	"church", "city-life", "classy-gatherings", "club", "comfort", "compassion", "conflict",
	"cool-and-cocky", "country-life", "crime", "dance-party", "dancing", "day-driving",
	"daydreaming", "death", "desert", "despair", "destiny", "dinner-ambiance", "disappointment",
	"divorce", "doubt", "dreaming", "drinking", "drugs", "early-morning", "easter", "empowerment",
	"escape", "everyday-life", "exercise-workout", "faith", "fame", "family", "family-gatherings",
	"fantasy", "fear", "feeling-blue", "feminism", "flying", "food-eating", "forgiveness",
	"fourth-of-july", "freedom", "friendship", "funeral", "futurism", "girls-night-out",
	"good-times", "goodbyes", "graduation", "gratitude", "guys-night-out", "halloween",
	"hanging-out", "happiness", "healing-comfort", "heartache", "heartbreak", "high-school",
	"history", "holidays", "home", "homecoming", "hope", "housework", "illness", "imagination",
	"in-love", "introspection", "jealousy", "joy", "late-night", "lgbtq", "lifecycle",
	"loneliness", "long-walk", "longing", "loss-grief", "lying", "magic", "maverick",
	"meditation", "memorial", "military", "mischief", "monday-morning", "money", "moon",
	"morning", "motivation", "music", "myths-and-legends", "nature", "new-love", "night-driving",
	"nighttime", "nostalgia", "open-road", "other-times-and-places", "pain", "parenthood",
	"partying", "passion", "patriotism", "peace", "picnic", "playful", "poetry",
	"politics-society", "pool-party", "pride", "prom", "promises", "protest", "rainy-day",
	"reflection", "regret", "relationships", "relaxation", "religion", "reminiscing", "reunion",
	"revolution", "road-trip", "romance", "romantic-evening", "scary-music", "school", "science",
	"scifi", "seduction", "separation", "sex", "slow-dance", "small-gathering", "solitude",
	"sorrow", "space", "sports", "spring", "starry-sky", "starting-out", "stay-in-bed", "storms",
	"street-life", "struggle", "summer", "sun", "sunday-afternoon", "sweet-dreams", "technology",
	"teenagers", "temptation", "tgif", "thanksgiving", "the-great-outdoors", "theme", "tragedy",
	"travel", "truth", "vacation", "victory", "violence", "visions", "war", "water", "weather",
	"wedding", "winter", "wisdom", "word-play", "work", "world-view", "yearning", "yolo", "youth",
	"zeitgeist",
}

// musicMoodValues are AllMusic's moods, converted with SourceListSlug, plus
// in-love.
var musicMoodValues = []TagValue{
	"acerbic", "aggressive", "agreeable", "airy", "ambitious", "amiable-good-natured", "angry",
	"angst-ridden", "anguished-distraught", "angular", "animated", "anthemic", "apocalyptic",
	"arid", "athletic", "atmospheric", "austere", "autumnal", "belligerent", "benevolent",
	"bitter", "bittersweet", "bleak", "boisterous", "bombastic", "bouncy", "brash", "brassy",
	"bravado", "bright", "brittle", "brooding", "calm-peaceful", "campy", "capricious",
	"carefree", "cartoonish", "cathartic", "celebratory", "cerebral", "cheerful", "child-like",
	"circular", "clinical", "cold", "comic", "complex", "concise", "confessional", "confident",
	"confrontational", "cosmopolitan", "crunchy", "cute", "cynical-sarcastic", "dark",
	"declamatory", "defiant", "delicate", "demonic", "desperate", "detached", "devotional",
	"difficult", "dignified-noble", "dissonant", "dramatic", "dreamy", "driving", "druggy",
	"earnest", "earthy", "ebullient", "eccentric", "ecstatic", "eerie", "effervescent",
	"elaborate", "elegant", "elegiac", "energetic", "enigmatic", "epic", "erotic", "ethereal",
	"euphoric", "exciting", "exotic", "exploratory", "explosive", "extroverted", "exuberant",
	"fantastic-fantasy-like", "feral", "feverish", "fierce", "fiery", "flashy", "flowing",
	"fractured", "freewheeling", "fun", "funereal", "gentle", "giddy", "gleeful", "gloomy",
	"graceful", "greasy", "grim", "gritty", "gutsy", "happy", "harsh", "heavy", "hedonistic",
	"heroic", "hostile", "humorous", "hungry", "hymn-like", "hyper", "hypnotic", "improvisatory",
	"in-love", "indulgent", "innocent", "insular", "intense", "intimate", "introspective",
	"ironic", "irreverent", "jovial", "joyous", "kinetic", "knotty", "laid-back-mellow",
	"languid", "lazy", "light", "literate", "lively", "lonely", "loose", "lush", "lyrical",
	"macabre", "magical", "majestic", "malevolent", "manic", "marching", "martial", "meandering",
	"mechanical", "meditative", "melancholy", "melodic", "menacing", "messy", "mighty",
	"monastic", "monumental", "motoric", "mysterious", "mystical", "naive", "narcotic",
	"narrative", "negative", "nervous-jittery", "nihilistic", "nocturnal", "nostalgic", "ominous",
	"optimistic", "opulent", "organic", "ornate", "outraged", "outrageous", "paranoid",
	"passionate", "pastoral", "patriotic", "perky", "philosophical", "plain", "plaintive",
	"playful", "poetic", "poignant", "positive", "powerful", "precious", "provocative", "pulsing",
	"pure", "quaint", "quirky", "radiant", "rambunctious", "ramshackle", "raucous",
	"reassuring-consoling", "rebellious", "reckless", "refined", "reflective", "regretful",
	"relaxed", "reserved", "resolute", "restrained", "reverent", "rhapsodic", "rollicking",
	"romantic", "rousing", "rowdy", "rustic", "sacred", "sad", "sarcastic", "sardonic",
	"satirical", "savage", "scary", "scattered", "searching", "seductive", "self-conscious",
	"sensual", "sentimental", "serious", "severe", "sexual", "sexy", "shimmering", "silly",
	"sleazy", "slick", "smooth", "snide", "soft-quiet", "somber", "soothing", "sophisticated",
	"spacey", "spacious", "sparkling", "sparse", "spicy", "spiritual", "spontaneous", "spooky",
	"sprawling", "sprightly", "springlike", "stately", "street-smart", "striding", "strong",
	"stylish", "suffocating", "sugary", "summery", "sunny", "suspenseful", "swaggering", "sweet",
	"swinging", "technical", "tender", "tense-anxious", "theatrical", "thoughtful", "threatening",
	"thrilling", "tight", "tough", "tragic", "transparent-translucent", "trashy", "trippy",
	"triumphant", "turbulent", "uncompromising", "understated", "unsettling", "uplifting",
	"urgent", "virile", "visceral", "volatile", "vulgar", "vulnerable", "warm", "weary",
	"whimsical", "wintry", "wistful", "witty", "wry", "yearning",
}

// LookupMusicTheme resolves an AllMusic theme name ("Affection/Fondness").
// ok is false for a theme the list lacks.
func LookupMusicTheme(raw string) (value TagValue, ok bool) {
	v := TagValue(SourceListSlug(raw))
	return v, v != "" && IsCanonicalValue(TagTypeMusicTheme, v)
}

// LookupMusicMood resolves an AllMusic mood name ("Laid-Back/Mellow"). ok is
// false for a mood the list lacks.
func LookupMusicMood(raw string) (value TagValue, ok bool) {
	v := TagValue(SourceListSlug(raw))
	return v, v != "" && IsCanonicalValue(TagTypeMusicMood, v)
}

// Picture and sound values, one set per file.
const (
	TagResolutionSD    TagValue = "sd"
	TagResolution720p  TagValue = "720p"
	TagResolution1080p TagValue = "1080p"
	TagResolution4K    TagValue = "4k"
	TagResolution8K    TagValue = "8k"

	TagHDR10          TagValue = "hdr10"
	TagHDR10Plus      TagValue = "hdr10plus"
	TagHDRDolbyVision TagValue = "dolbyvision"
	TagHDRHLG         TagValue = "hlg"
)

var resolutionValues = []TagValue{
	TagResolutionSD, TagResolution720p, TagResolution1080p, TagResolution4K, TagResolution8K,
}

var hdrValues = []TagValue{TagHDR10, TagHDR10Plus, TagHDRDolbyVision, TagHDRHLG}

// audioChannelLayouts maps a track's channel count to its layout. 3, 4 and 5
// channels are left out: each is two layouts (3.0 or 2.1, 4.0 or 3.1, 5.0 or
// 4.1), which only the source's layout name tells apart.
var audioChannelLayouts = map[int]TagValue{
	1: "1-0", 2: "2-0", 6: "5-1", 7: "6-1", 8: "7-1",
}

var audioChannelValues = []TagValue{
	"1-0", "2-0", "2-1", "3-0", "3-1", "4-0", "4-1", "5-0", "5-1", "6-1", "7-1",
}

// Codec values. A file has one video codec and a codec per sound track.
const (
	TagVideoCodecH264  TagValue = "h264"
	TagVideoCodecHEVC  TagValue = "hevc"
	TagVideoCodecAV1   TagValue = "av1"
	TagVideoCodecVP9   TagValue = "vp9"
	TagVideoCodecVP8   TagValue = "vp8"
	TagVideoCodecMPEG2 TagValue = "mpeg2"
	TagVideoCodecMPEG4 TagValue = "mpeg4"
	TagVideoCodecVC1   TagValue = "vc1"

	TagAudioCodecAAC    TagValue = "aac"
	TagAudioCodecAC3    TagValue = "ac3"
	TagAudioCodecEAC3   TagValue = "eac3"
	TagAudioCodecDTS    TagValue = "dts"
	TagAudioCodecDTSHD  TagValue = "dtshd"
	TagAudioCodecTrueHD TagValue = "truehd"
	TagAudioCodecFLAC   TagValue = "flac"
	TagAudioCodecALAC   TagValue = "alac"
	TagAudioCodecMP3    TagValue = "mp3"
	TagAudioCodecOpus   TagValue = "opus"
	TagAudioCodecVorbis TagValue = "vorbis"
	TagAudioCodecPCM    TagValue = "pcm"
)

var videoCodecValues = []TagValue{
	TagVideoCodecH264, TagVideoCodecHEVC, TagVideoCodecAV1, TagVideoCodecVP9, TagVideoCodecVP8,
	TagVideoCodecMPEG2, TagVideoCodecMPEG4, TagVideoCodecVC1,
}

var audioCodecValues = []TagValue{
	TagAudioCodecAAC, TagAudioCodecAC3, TagAudioCodecEAC3, TagAudioCodecDTS, TagAudioCodecDTSHD,
	TagAudioCodecTrueHD, TagAudioCodecFLAC, TagAudioCodecALAC, TagAudioCodecMP3, TagAudioCodecOpus,
	TagAudioCodecVorbis, TagAudioCodecPCM,
}

// videoCodecNames maps the codec names Kodi, Jellyfin and Plex report (FFmpeg's
// names and common aliases), folded by codecKey, to codec values.
var videoCodecNames = sync.OnceValue(func() map[string]TagValue {
	return map[string]TagValue{
		"h264": TagVideoCodecH264, "avc": TagVideoCodecH264, "avc1": TagVideoCodecH264, "x264": TagVideoCodecH264,
		"hevc": TagVideoCodecHEVC, "h265": TagVideoCodecHEVC, "x265": TagVideoCodecHEVC,
		"hvc1": TagVideoCodecHEVC, "hev1": TagVideoCodecHEVC,
		"av1": TagVideoCodecAV1, "av01": TagVideoCodecAV1,
		"vp9": TagVideoCodecVP9, "vp8": TagVideoCodecVP8,
		"mpeg2": TagVideoCodecMPEG2, "mpeg2video": TagVideoCodecMPEG2,
		"mpeg4": TagVideoCodecMPEG4, "mp4v": TagVideoCodecMPEG4, "xvid": TagVideoCodecMPEG4, "divx": TagVideoCodecMPEG4,
		"vc1": TagVideoCodecVC1, "wvc1": TagVideoCodecVC1,
	}
})

// audioCodecNames maps reported audio codec names, folded by codecKey, to
// codec values. Kodi and Plex call DTS "dca", and DTS-HD Master Audio
// "dtshdma" or "dcama".
var audioCodecNames = sync.OnceValue(func() map[string]TagValue {
	return map[string]TagValue{
		"aac": TagAudioCodecAAC, "ac3": TagAudioCodecAC3, "a52": TagAudioCodecAC3,
		"eac3": TagAudioCodecEAC3, "ec3": TagAudioCodecEAC3,
		"dts": TagAudioCodecDTS, "dca": TagAudioCodecDTS,
		"dtshd": TagAudioCodecDTSHD, "dtshdma": TagAudioCodecDTSHD, "dtshdhra": TagAudioCodecDTSHD,
		"dcama": TagAudioCodecDTSHD, "dcahra": TagAudioCodecDTSHD,
		"truehd": TagAudioCodecTrueHD, "mlp": TagAudioCodecTrueHD,
		"flac": TagAudioCodecFLAC, "alac": TagAudioCodecALAC,
		"mp3": TagAudioCodecMP3, "mp3float": TagAudioCodecMP3,
		"opus": TagAudioCodecOpus, "vorbis": TagAudioCodecVorbis,
		"pcm": TagAudioCodecPCM, "lpcm": TagAudioCodecPCM,
	}
})

// codecKey folds a codec name for lookup: lower case, without separators.
func codecKey(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// LookupVideoCodec resolves a video stream's codec name ("h264", "HEVC",
// "mpeg2video"). ok is false for an unknown codec.
func LookupVideoCodec(raw string) (value TagValue, ok bool) {
	value, ok = videoCodecNames()[codecKey(raw)]
	return value, ok
}

// LookupAudioCodec resolves an audio stream's codec name ("eac3", "DCA",
// "dtshd_ma", "pcm_s24le"). Every PCM sample format is pcm. ok is false for
// an unknown codec.
func LookupAudioCodec(raw string) (value TagValue, ok bool) {
	key := codecKey(raw)
	if strings.HasPrefix(key, "pcm") {
		return TagAudioCodecPCM, true
	}
	value, ok = audioCodecNames()[key]
	return value, ok
}

// AudioCodecForProfile refines an audio codec by the stream's profile.
// Jellyfin and Plex report DTS-HD as plain DTS ("dts", "dca") with the HD
// part in the profile ("DTS-HD MA", "ma"), so without the profile those
// tracks would be tagged dts.
func AudioCodecForProfile(value TagValue, profile string) TagValue {
	if value != TagAudioCodecDTS {
		return value
	}
	key := codecKey(profile)
	if key == "ma" || key == "hra" || strings.HasPrefix(key, "dtshd") {
		return TagAudioCodecDTSHD
	}
	return value
}

// ResolutionFor classes a picture size. Either side counts, so a cropped
// widescreen film (1920x800) is still 1080p. ok is false for a missing size.
func ResolutionFor(width, height int) (value TagValue, ok bool) {
	if width <= 0 || height <= 0 {
		return "", false
	}
	switch {
	case width >= 7680 || height >= 4320:
		return TagResolution8K, true
	case width >= 3840 || height >= 2160:
		return TagResolution4K, true
	case width >= 1920 || height >= 1080:
		return TagResolution1080p, true
	case width >= 1280 || height >= 720:
		return TagResolution720p, true
	default:
		return TagResolutionSD, true
	}
}

// LookupHDR resolves a video stream's HDR type as Kodi and its peers name
// it ("hdr10", "dolbyvision", "Dolby Vision", "HLG"). ok is false for SDR
// and for an unknown type.
func LookupHDR(raw string) (value TagValue, ok bool) {
	switch strings.ReplaceAll(SourceListSlug(raw), "-", "") {
	case "hdr10", "hdr":
		return TagHDR10, true
	case "hdr10plus":
		return TagHDR10Plus, true
	case "dolbyvision", "dovi", "dv":
		return TagHDRDolbyVision, true
	case "hlg":
		return TagHDRHLG, true
	default:
		return "", false
	}
}

// AudioChannelsFor names a track's channel layout from its channel count.
// ok is false for a count with no single layout.
func AudioChannelsFor(channels int) (value TagValue, ok bool) {
	value, ok = audioChannelLayouts[channels]
	return value, ok
}

// namedChannelLayouts are FFmpeg's layout names that are not "X.Y".
var namedChannelLayouts = map[string]TagValue{
	"mono": "1-0", "stereo": "2-0", "quad": "4-0",
}

// LookupAudioChannelLayout resolves a track's channel layout as FFmpeg names
// it, which Jellyfin and Plex pass on ("stereo", "2.1", "5.1(side)", "quad").
// ok is false for a layout with no value.
func LookupAudioChannelLayout(raw string) (value TagValue, ok bool) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(name, '('); i >= 0 {
		name = strings.TrimSpace(name[:i])
	}
	if v, found := namedChannelLayouts[name]; found {
		return v, true
	}
	front, lfe, found := strings.Cut(name, ".")
	if !found {
		return "", false
	}
	value = TagValue(front + "-" + lfe)
	if !IsCanonicalValue(TagTypeAudioChannels, value) {
		return "", false
	}
	return value, true
}

// iso6392 maps ISO 639-2 codes, bibliographic and terminology forms, to the
// lang values that have one.
var iso6392 = sync.OnceValue(func() map[string]TagValue {
	return map[string]TagValue{
		"eng": TagLangEN, "spa": TagLangES, "fre": TagLangFR, "fra": TagLangFR, "por": TagLangPT,
		"ger": TagLangDE, "deu": TagLangDE, "ita": TagLangIT, "swe": TagLangSV, "dut": TagLangNL,
		"nld": TagLangNL, "dan": TagLangDA, "nor": TagLangNO, "nob": TagLangNO, "nno": TagLangNO,
		"fin": TagLangFI, "cze": TagLangCS, "ces": TagLangCS, "slv": TagLangSL, "rus": TagLangRU,
		"pol": TagLangPL, "jpn": TagLangJA, "chi": TagLangZH, "zho": TagLangZH, "cmn": TagLangZH,
		"kor": TagLangKO, "cat": TagLangCA, "ara": TagLangAR, "bul": TagLangBG, "bos": TagLangBS,
		"wel": TagLangCY, "cym": TagLangCY, "gre": TagLangEL, "ell": TagLangEL, "epo": TagLangEO,
		"est": TagLangET, "per": TagLangFA, "fas": TagLangFA, "gle": TagLangGA, "guj": TagLangGU,
		"heb": TagLangHE, "hin": TagLangHI, "hrv": TagLangHR, "hun": TagLangHU, "ice": TagLangIS,
		"isl": TagLangIS, "lit": TagLangLT, "lav": TagLangLV, "may": TagLangMS, "msa": TagLangMS,
		"rum": TagLangRO, "ron": TagLangRO, "slo": TagLangSK, "slk": TagLangSK, "alb": TagLangSQ,
		"sqi": TagLangSQ, "srp": TagLangSR, "tha": TagLangTH, "tur": TagLangTR, "urd": TagLangUR,
		"vie": TagLangVI, "yid": TagLangYI, "pob": TagLangPTBR,
	}
})

// LookupLanguageCode resolves a stream's language, an ISO 639-2 or 639-1
// code or an English name ("eng", "en", "English"), to a lang value. ok is
// false for "und", "zxx" and any language the list lacks.
func LookupLanguageCode(raw string) (value TagValue, ok bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if v, found := iso6392()[key]; found {
		return v, true
	}
	return LookupLanguageWord(raw)
}

// countryNames lists every ISO 3166-1 country with its English short name.
// The country tag stores the two-letter code.
var countryNames = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"ad": "Andorra", "ae": "United Arab Emirates", "af": "Afghanistan",
		"ag": "Antigua and Barbuda", "ai": "Anguilla", "al": "Albania", "am": "Armenia",
		"ao": "Angola", "aq": "Antarctica", "ar": "Argentina", "as": "American Samoa",
		"at": "Austria", "au": "Australia", "aw": "Aruba", "ax": "Aland Islands",
		"az": "Azerbaijan", "ba": "Bosnia and Herzegovina", "bb": "Barbados", "bd": "Bangladesh",
		"be": "Belgium", "bf": "Burkina Faso", "bg": "Bulgaria", "bh": "Bahrain", "bi": "Burundi",
		"bj": "Benin", "bl": "Saint Barthelemy", "bm": "Bermuda", "bn": "Brunei", "bo": "Bolivia",
		"bq": "Caribbean Netherlands", "br": "Brazil", "bs": "Bahamas", "bt": "Bhutan",
		"bv": "Bouvet Island", "bw": "Botswana", "by": "Belarus", "bz": "Belize", "ca": "Canada",
		"cc": "Cocos Islands", "cd": "Democratic Republic of the Congo",
		"cf": "Central African Republic", "cg": "Republic of the Congo", "ch": "Switzerland",
		"ci": "Cote d'Ivoire", "ck": "Cook Islands", "cl": "Chile", "cm": "Cameroon", "cn": "China",
		"co": "Colombia", "cr": "Costa Rica", "cu": "Cuba", "cv": "Cape Verde", "cw": "Curacao",
		"cx": "Christmas Island", "cy": "Cyprus", "cz": "Czechia", "de": "Germany",
		"dj": "Djibouti", "dk": "Denmark", "dm": "Dominica", "do": "Dominican Republic",
		"dz": "Algeria", "ec": "Ecuador", "ee": "Estonia", "eg": "Egypt", "eh": "Western Sahara",
		"er": "Eritrea", "es": "Spain", "et": "Ethiopia", "fi": "Finland", "fj": "Fiji",
		"fk": "Falkland Islands", "fm": "Micronesia", "fo": "Faroe Islands", "fr": "France",
		"ga": "Gabon", "gb": "United Kingdom", "gd": "Grenada", "ge": "Georgia",
		"gf": "French Guiana", "gg": "Guernsey", "gh": "Ghana", "gi": "Gibraltar",
		"gl": "Greenland", "gm": "Gambia", "gn": "Guinea", "gp": "Guadeloupe",
		"gq": "Equatorial Guinea", "gr": "Greece", "gs": "South Georgia and the South Sandwich Islands",
		"gt": "Guatemala", "gu": "Guam", "gw": "Guinea-Bissau", "gy": "Guyana", "hk": "Hong Kong",
		"hm": "Heard Island and McDonald Islands", "hn": "Honduras", "hr": "Croatia", "ht": "Haiti",
		"hu": "Hungary", "id": "Indonesia", "ie": "Ireland", "il": "Israel", "im": "Isle of Man",
		"in": "India", "io": "British Indian Ocean Territory", "iq": "Iraq", "ir": "Iran",
		"is": "Iceland", "it": "Italy", "je": "Jersey", "jm": "Jamaica", "jo": "Jordan",
		"jp": "Japan", "ke": "Kenya", "kg": "Kyrgyzstan", "kh": "Cambodia", "ki": "Kiribati",
		"km": "Comoros", "kn": "Saint Kitts and Nevis", "kp": "North Korea", "kr": "South Korea",
		"kw": "Kuwait", "ky": "Cayman Islands", "kz": "Kazakhstan", "la": "Laos", "lb": "Lebanon",
		"lc": "Saint Lucia", "li": "Liechtenstein", "lk": "Sri Lanka", "lr": "Liberia",
		"ls": "Lesotho", "lt": "Lithuania", "lu": "Luxembourg", "lv": "Latvia", "ly": "Libya",
		"ma": "Morocco", "mc": "Monaco", "md": "Moldova", "me": "Montenegro",
		"mf": "Saint Martin", "mg": "Madagascar", "mh": "Marshall Islands",
		"mk": "North Macedonia", "ml": "Mali", "mm": "Myanmar", "mn": "Mongolia", "mo": "Macao",
		"mp": "Northern Mariana Islands", "mq": "Martinique", "mr": "Mauritania",
		"ms": "Montserrat", "mt": "Malta", "mu": "Mauritius", "mv": "Maldives", "mw": "Malawi",
		"mx": "Mexico", "my": "Malaysia", "mz": "Mozambique", "na": "Namibia",
		"nc": "New Caledonia", "ne": "Niger", "nf": "Norfolk Island", "ng": "Nigeria",
		"ni": "Nicaragua", "nl": "Netherlands", "no": "Norway", "np": "Nepal", "nr": "Nauru",
		"nu": "Niue", "nz": "New Zealand", "om": "Oman", "pa": "Panama", "pe": "Peru",
		"pf": "French Polynesia", "pg": "Papua New Guinea", "ph": "Philippines", "pk": "Pakistan",
		"pl": "Poland", "pm": "Saint Pierre and Miquelon", "pn": "Pitcairn Islands",
		"pr": "Puerto Rico", "ps": "Palestine", "pt": "Portugal", "pw": "Palau", "py": "Paraguay",
		"qa": "Qatar", "re": "Reunion", "ro": "Romania", "rs": "Serbia", "ru": "Russia",
		"rw": "Rwanda", "sa": "Saudi Arabia", "sb": "Solomon Islands", "sc": "Seychelles",
		"sd": "Sudan", "se": "Sweden", "sg": "Singapore", "sh": "Saint Helena", "si": "Slovenia",
		"sj": "Svalbard and Jan Mayen", "sk": "Slovakia", "sl": "Sierra Leone", "sm": "San Marino",
		"sn": "Senegal", "so": "Somalia", "sr": "Suriname", "ss": "South Sudan",
		"st": "Sao Tome and Principe", "sv": "El Salvador", "sx": "Sint Maarten", "sy": "Syria",
		"sz": "Eswatini", "tc": "Turks and Caicos Islands", "td": "Chad",
		"tf": "French Southern Territories", "tg": "Togo", "th": "Thailand", "tj": "Tajikistan",
		"tk": "Tokelau", "tl": "Timor-Leste", "tm": "Turkmenistan", "tn": "Tunisia", "to": "Tonga",
		"tr": "Turkey", "tt": "Trinidad and Tobago", "tv": "Tuvalu", "tw": "Taiwan",
		"tz": "Tanzania", "ua": "Ukraine", "ug": "Uganda", "um": "United States Minor Outlying Islands",
		"us": "United States", "uy": "Uruguay", "uz": "Uzbekistan", "va": "Vatican City",
		"vc": "Saint Vincent and the Grenadines", "ve": "Venezuela", "vg": "British Virgin Islands",
		"vi": "United States Virgin Islands", "vn": "Vietnam", "vu": "Vanuatu",
		"wf": "Wallis and Futuna", "ws": "Samoa", "ye": "Yemen", "yt": "Mayotte",
		"za": "South Africa", "zm": "Zambia", "zw": "Zimbabwe",
	}
})

// formerCountryNames lists countries that no longer exist by their ISO 3166-3
// code. Their old two-letter codes were reused or are ambiguous ("cs" later
// named Serbia and Montenegro), so the four-letter code is stored.
var formerCountryNames = map[string]string{
	"suhh": "Soviet Union", "yucs": "Yugoslavia", "cshh": "Czechoslovakia",
	"ddde": "East Germany", "csxx": "Serbia and Montenegro",
}

// countryAliases maps other names, by SourceListSlug, to codes. TMDB and
// TheTVDB name some countries differently from ISO's short names.
var countryAliases = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"ussr":                                "suhh",
		"union-of-soviet-socialist-republics": "suhh",
		"socialist-federal-republic-of-yugoslavia": "yucs",
		"federal-republic-of-yugoslavia":           "yucs",
		"german-democratic-republic":               "ddde",
		"gdr":                                      "ddde",
		"usa":                                      "us",
		"us":                                       "us",
		"america":                                  "us",
		"united-states-of-america":                 "us",
		"uk":                                       "gb",
		"great-britain":                            "gb",
		"britain":                                  "gb",
		"england":                                  "gb",
		"scotland":                                 "gb",
		"wales":                                    "gb",
		"northern-ireland":                         "gb",
		"west-germany":                             "de",
		"federal-republic-of-germany":              "de",
		"russian-federation":                       "ru",
		"korea":                                    "kr",
		"republic-of-korea":                        "kr",
		"korea-republic-of":                        "kr",
		"korea-south":                              "kr",
		"democratic-peoples-republic-of-korea":     "kp",
		"czech-republic":                           "cz",
		"macedonia":                                "mk",
		"swaziland":                                "sz",
		"burma":                                    "mm",
		"holland":                                  "nl",
		"the-netherlands":                          "nl",
		"ivory-coast":                              "ci",
		"vatican":                                  "va",
		"holy-see":                                 "va",
		"east-timor":                               "tl",
		"cabo-verde":                               "cv",
		"brunei-darussalam":                        "bn",
		"lao-peoples-democratic-republic":          "la",
		"syrian-arab-republic":                     "sy",
		"iran-islamic-republic-of":                 "ir",
		"viet-nam":                                 "vn",
		"taiwan-province-of-china":                 "tw",
		"republic-of-china":                        "tw",
		"peoples-republic-of-china":                "cn",
		"hong-kong-sar-china":                      "hk",
		"macau":                                    "mo",
		"palestinian-territories":                  "ps",
		"state-of-palestine":                       "ps",
		"turkiye":                                  "tr",
		"moldova-republic-of":                      "md",
		"tanzania-united-republic-of":              "tz",
		"bolivia-plurinational-state-of":           "bo",
		"venezuela-bolivarian-republic-of":         "ve",
		"congo":                                    "cg",
		"congo-the-democratic-republic-of-the":     "cd",
		"dr-congo":                                 "cd",
		"uae":                                      "ae",
	}
})

var countryValues = sync.OnceValue(func() []TagValue {
	out := make([]TagValue, 0, len(countryNames())+len(formerCountryNames))
	for code := range countryNames() {
		out = append(out, TagValue(code))
	}
	for code := range formerCountryNames {
		out = append(out, TagValue(code))
	}
	return out
})

var countryByName = sync.OnceValue(func() map[string]string {
	out := make(map[string]string, len(countryNames())+len(formerCountryNames)+len(countryAliases()))
	for code, name := range countryNames() {
		out[SourceListSlug(name)] = code
	}
	for code, name := range formerCountryNames {
		out[SourceListSlug(name)] = code
	}
	for alias, code := range countryAliases() {
		out[alias] = code
	}
	return out
})

// LookupCountry resolves a country's English name or two-letter code
// ("United States of America", "Germany", "GB") to its ISO 3166-1 code, or a
// former country's name ("Soviet Union") to its ISO 3166-3 code.
// Accents are folded first, so "Côte d'Ivoire" and "Türkiye" resolve.
func LookupCountry(raw string) (value TagValue, ok bool) {
	folded := slugs.NormalizeUnicode(slugs.NormalizeWidth(strings.TrimSpace(raw)), nil)
	key := SourceListSlug(folded)
	if len(key) == 2 {
		if _, found := countryNames()[key]; found {
			return TagValue(key), true
		}
	}
	if code, found := countryByName()[key]; found {
		return TagValue(code), true
	}
	return "", false
}

// NormalizePersonName converts a person's, artist's or album's name to the
// free-text tag shape: accents folded, lower case, "&" to "and", "+" to
// "plus", apostrophes dropped and every other run of punctuation or space one
// dash. Unlike NormalizeCompanyName it keeps every word and bracket, since a
// name is not a game title: "The Who" stays "the-who".
func NormalizePersonName(raw string) TagValue {
	s := slugs.NormalizeUnicode(slugs.NormalizeWidth(raw), nil)
	s = strings.ToLower(s)
	s = strings.NewReplacer("&", " and ", "+", " plus ", "'", "", "’", "", "`", "").Replace(s)
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
	out := strings.Join(words, "-")
	for len(out) > maxFreeTextTagLen {
		cut := strings.LastIndexByte(out[:maxFreeTextTagLen], '-')
		if cut <= 0 {
			return ""
		}
		out = out[:cut]
	}
	return TagValue(out)
}

// RuntimeMinutes renders a running time in seconds as whole minutes for the
// runtime property. ok is false for a missing time.
func RuntimeMinutes(seconds int) (value string, ok bool) {
	if seconds <= 0 {
		return "", false
	}
	return strconv.Itoa((seconds + 30) / 60), true
}
