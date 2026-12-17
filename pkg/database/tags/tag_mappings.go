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
	"strings"
	"sync"
)

// mapFilenameTagToCanonical converts filename-based tags (No-Intro, TOSEC conventions)
// to canonical GameDataBase-style hierarchical tags.
// Returns a slice of canonical tags as some filename tags map to multiple canonical tags.
func mapFilenameTagToCanonical(tag string) []CanonicalTag {
	tag = strings.ToLower(strings.TrimSpace(tag))
	tags := allTagMappings()[tag]
	// Return a copy to avoid modifying the original map values
	if len(tags) == 0 {
		return nil
	}
	result := make([]CanonicalTag, len(tags))
	copy(result, tags)
	return result
}

// LookupRegionWord resolves a spelled-out or coded region word to its canonical
// region value, reusing the filename mapping table so external metadata sources
// and filenames agree on how "Japan" or "Hong Kong" is stored. Only the region
// tag is returned: the table also carries an implied language for most regions,
// which is an inference a metadata source stating a release region has not made.
// ok is false for a word the table does not know.
func LookupRegionWord(raw string) (value TagValue, ok bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	key = strings.ReplaceAll(key, " ", "-")
	for _, tag := range allTagMappings()[key] {
		if tag.Type == TagTypeRegion {
			return tag.Value, true
		}
	}
	return "", false
}

// allTagMappings is a unified map of all filename tags to canonical tags.
// Keys are normalized (lowercase, spaces→dashes, no periods).
// Using a single map provides O(1) lookup instead of sequential checks across multiple maps.
// Using CanonicalTag structs eliminates runtime string splitting operations.
// Note: Ambiguous tags (ch, tr, bs, hi, st, np) are handled with special logic in filename_parser.go
var allTagMappings = sync.OnceValue(func() map[string][]CanonicalTag {
	return map[string][]CanonicalTag{
		// ============================================================================
		// REGION MAPPINGS
		// ============================================================================
		// Maps filename region tags to canonical region + language tags
		// Note: Many regions auto-add language tags based on typical release patterns
		// (e.g., USA→English, Japan→Japanese). This is intentional for convenience,
		// though individual games may have different language configurations.
		// Multilingual regions (Belgium, Switzerland, Singapore, etc.) do not auto-add
		// language tags as there's no single predominant language.

		// No-Intro style regions (full names)
		"world":          {{Type: TagTypeRegion, Value: TagRegionWorld}},
		"europe":         {{Type: TagTypeRegion, Value: TagRegionEU}},
		"asia":           {{Type: TagTypeRegion, Value: TagRegionAsia}},
		"australia":      {{Type: TagTypeRegion, Value: TagRegionAU}, {Type: TagTypeLang, Value: TagLangEN}},
		"brazil":         {{Type: TagTypeRegion, Value: TagRegionBR}, {Type: TagTypeLang, Value: TagLangPT}},
		"canada":         {{Type: TagTypeRegion, Value: TagRegionCA}, {Type: TagTypeLang, Value: TagLangEN}},
		"china":          {{Type: TagTypeRegion, Value: TagRegionCN}, {Type: TagTypeLang, Value: TagLangZH}},
		"france":         {{Type: TagTypeRegion, Value: TagRegionFR}, {Type: TagTypeLang, Value: TagLangFR}},
		"germany":        {{Type: TagTypeRegion, Value: TagRegionDE}, {Type: TagTypeLang, Value: TagLangDE}},
		"greece":         {{Type: TagTypeRegion, Value: TagRegionGR}, {Type: TagTypeLang, Value: TagLangEL}},
		"hong-kong":      {{Type: TagTypeRegion, Value: TagRegionHK}}, // Multilingual: Chinese/English
		"italy":          {{Type: TagTypeRegion, Value: TagRegionIT}, {Type: TagTypeLang, Value: TagLangIT}},
		"japan":          {{Type: TagTypeRegion, Value: TagRegionJP}, {Type: TagTypeLang, Value: TagLangJA}},
		"korea":          {{Type: TagTypeRegion, Value: TagRegionKR}, {Type: TagTypeLang, Value: TagLangKO}},
		"netherlands":    {{Type: TagTypeRegion, Value: TagRegionNL}, {Type: TagTypeLang, Value: TagLangNL}},
		"spain":          {{Type: TagTypeRegion, Value: TagRegionES}, {Type: TagTypeLang, Value: TagLangES}},
		"sweden":         {{Type: TagTypeRegion, Value: TagRegionSE}, {Type: TagTypeLang, Value: TagLangSV}},
		"usa":            {{Type: TagTypeRegion, Value: TagRegionUS}, {Type: TagTypeLang, Value: TagLangEN}},
		"poland":         {{Type: TagTypeRegion, Value: TagRegionPL}, {Type: TagTypeLang, Value: TagLangPL}},
		"finland":        {{Type: TagTypeRegion, Value: TagRegionFI}, {Type: TagTypeLang, Value: TagLangFI}},
		"denmark":        {{Type: TagTypeRegion, Value: TagRegionDK}, {Type: TagTypeLang, Value: TagLangDA}},
		"portugal":       {{Type: TagTypeRegion, Value: TagRegionPT}, {Type: TagTypeLang, Value: TagLangPT}},
		"norway":         {{Type: TagTypeRegion, Value: TagRegionNO}, {Type: TagTypeLang, Value: TagLangNO}},
		"russia":         {{Type: TagTypeRegion, Value: TagRegionRU}, {Type: TagTypeLang, Value: TagLangRU}},
		"taiwan":         {{Type: TagTypeRegion, Value: TagRegionTW}, {Type: TagTypeLang, Value: TagLangZH}},
		"argentina":      {{Type: TagTypeRegion, Value: TagRegionAR}, {Type: TagTypeLang, Value: TagLangES}},
		"mexico":         {{Type: TagTypeRegion, Value: TagRegionMX}, {Type: TagTypeLang, Value: TagLangES}},
		"scandinavia":    {{Type: TagTypeRegion, Value: TagRegionScandinavia}}, // multi-country region, no single lang
		"united-kingdom": {{Type: TagTypeRegion, Value: TagRegionGB}, {Type: TagTypeLang, Value: TagLangEN}},
		"uk":             {{Type: TagTypeRegion, Value: TagRegionGB}, {Type: TagTypeLang, Value: TagLangEN}},

		// TOSEC style regions (country codes)
		// United Arab Emirates
		"ae": {{Type: TagTypeRegion, Value: TagRegionAE}, {Type: TagTypeLang, Value: TagLangAR}},
		"al": {{Type: TagTypeRegion, Value: TagRegionAL}},
		"as": {{Type: TagTypeRegion, Value: TagRegionAS}},
		"at": {{Type: TagTypeRegion, Value: TagRegionAT}, {Type: TagTypeLang, Value: TagLangDE}}, // Austria
		"au": {{Type: TagTypeRegion, Value: TagRegionAU}, {Type: TagTypeLang, Value: TagLangEN}}, // Australia
		"ba": {{Type: TagTypeRegion, Value: TagRegionBA}},
		"be": {{Type: TagTypeRegion, Value: TagRegionBE}}, // Belgium - multilingual (Dutch/French/German)
		"bg": {{Type: TagTypeRegion, Value: TagRegionBG}, {Type: TagTypeLang, Value: TagLangBG}},
		"br": {{Type: TagTypeRegion, Value: TagRegionBR}, {Type: TagTypeLang, Value: TagLangPT}},
		// Canada - predominantly English in gaming
		"ca": {{Type: TagTypeRegion, Value: TagRegionCA}, {Type: TagTypeLang, Value: TagLangEN}},
		// Switzerland - context-aware: if lang:de present → region:ch; else → lang:zh (see filename_parser.go)
		"ch": {{Type: TagTypeRegion, Value: TagRegionCH}},
		"cl": {{Type: TagTypeRegion, Value: TagRegionCL}, {Type: TagTypeLang, Value: TagLangES}}, // Chile
		"cn": {{Type: TagTypeRegion, Value: TagRegionCN}, {Type: TagTypeLang, Value: TagLangZH}},
		// Serbia, also Czech language
		"cs": {{Type: TagTypeRegion, Value: TagRegionCS}, {Type: TagTypeLang, Value: TagLangCS}},
		"cy": {{Type: TagTypeRegion, Value: TagRegionCY}},
		"cz": {{Type: TagTypeRegion, Value: TagRegionCZ}, {Type: TagTypeLang, Value: TagLangCS}},
		"de": {{Type: TagTypeRegion, Value: TagRegionDE}, {Type: TagTypeLang, Value: TagLangDE}},
		"dk": {{Type: TagTypeRegion, Value: TagRegionDK}, {Type: TagTypeLang, Value: TagLangDA}},
		"ee": {{Type: TagTypeRegion, Value: TagRegionEE}, {Type: TagTypeLang, Value: TagLangET}}, // Estonia
		"eg": {{Type: TagTypeRegion, Value: TagRegionEG}, {Type: TagTypeLang, Value: TagLangAR}}, // Egypt
		"es": {{Type: TagTypeRegion, Value: TagRegionES}, {Type: TagTypeLang, Value: TagLangES}},
		"eu": {{Type: TagTypeRegion, Value: TagRegionEU}}, // Europe - multi-region
		"fi": {{Type: TagTypeRegion, Value: TagRegionFI}, {Type: TagTypeLang, Value: TagLangFI}},
		"fr": {{Type: TagTypeRegion, Value: TagRegionFR}, {Type: TagTypeLang, Value: TagLangFR}},
		"gb": {{Type: TagTypeRegion, Value: TagRegionGB}, {Type: TagTypeLang, Value: TagLangEN}},
		"gr": {{Type: TagTypeRegion, Value: TagRegionGR}, {Type: TagTypeLang, Value: TagLangEL}},
		"hk": {{Type: TagTypeRegion, Value: TagRegionHK}}, // Hong Kong - multilingual (Chinese/English)
		"hr": {{Type: TagTypeRegion, Value: TagRegionHR}, {Type: TagTypeLang, Value: TagLangHR}},
		"hu": {{Type: TagTypeRegion, Value: TagRegionHU}, {Type: TagTypeLang, Value: TagLangHU}},
		"id": {{Type: TagTypeRegion, Value: TagRegionID}},
		"ie": {{Type: TagTypeRegion, Value: TagRegionIE}, {Type: TagTypeLang, Value: TagLangEN}},
		"il": {{Type: TagTypeRegion, Value: TagRegionIL}, {Type: TagTypeLang, Value: TagLangHE}},
		"in": {{Type: TagTypeRegion, Value: TagRegionIN}, {Type: TagTypeLang, Value: TagLangHI}},
		"ir": {{Type: TagTypeRegion, Value: TagRegionIR}, {Type: TagTypeLang, Value: TagLangFA}},
		"is": {{Type: TagTypeRegion, Value: TagRegionIS}, {Type: TagTypeLang, Value: TagLangIS}}, // Iceland
		"it": {{Type: TagTypeRegion, Value: TagRegionIT}, {Type: TagTypeLang, Value: TagLangIT}},
		"jo": {{Type: TagTypeRegion, Value: TagRegionJO}, {Type: TagTypeLang, Value: TagLangAR}}, // Jordan
		"jp": {{Type: TagTypeRegion, Value: TagRegionJP}, {Type: TagTypeLang, Value: TagLangJA}},
		"kr": {{Type: TagTypeRegion, Value: TagRegionKR}, {Type: TagTypeLang, Value: TagLangKO}},
		"lt": {{Type: TagTypeRegion, Value: TagRegionLT}, {Type: TagTypeLang, Value: TagLangLT}},
		"lu": {{Type: TagTypeRegion, Value: TagRegionLU}}, // Luxembourg (multilingual)
		"lv": {{Type: TagTypeRegion, Value: TagRegionLV}, {Type: TagTypeLang, Value: TagLangLV}},
		"mn": {{Type: TagTypeRegion, Value: TagRegionMN}},
		"mx": {{Type: TagTypeRegion, Value: TagRegionMX}, {Type: TagTypeLang, Value: TagLangES}},
		"my": {{Type: TagTypeRegion, Value: TagRegionMY}, {Type: TagTypeLang, Value: TagLangMS}},
		"nl": {{Type: TagTypeRegion, Value: TagRegionNL}, {Type: TagTypeLang, Value: TagLangNL}},
		"no": {{Type: TagTypeRegion, Value: TagRegionNO}, {Type: TagTypeLang, Value: TagLangNO}},
		"np": {{Type: TagTypeRegion, Value: TagRegionNP}},
		// New Zealand
		"nz": {{Type: TagTypeRegion, Value: TagRegionNZ}, {Type: TagTypeLang, Value: TagLangEN}},
		// NZ full name
		"new-zealand": {{Type: TagTypeRegion, Value: TagRegionNZ}, {Type: TagTypeLang, Value: TagLangEN}},
		"om":          {{Type: TagTypeRegion, Value: TagRegionOM}, {Type: TagTypeLang, Value: TagLangAR}}, // Oman
		"pe":          {{Type: TagTypeRegion, Value: TagRegionPE}, {Type: TagTypeLang, Value: TagLangES}}, // Peru
		"ph":          {{Type: TagTypeRegion, Value: TagRegionPH}},
		"pl":          {{Type: TagTypeRegion, Value: TagRegionPL}, {Type: TagTypeLang, Value: TagLangPL}},
		"pt":          {{Type: TagTypeRegion, Value: TagRegionPT}, {Type: TagTypeLang, Value: TagLangPT}},
		"qa":          {{Type: TagTypeRegion, Value: TagRegionQA}, {Type: TagTypeLang, Value: TagLangAR}}, // Qatar
		"ro":          {{Type: TagTypeRegion, Value: TagRegionRO}, {Type: TagTypeLang, Value: TagLangRO}},
		"ru":          {{Type: TagTypeRegion, Value: TagRegionRU}, {Type: TagTypeLang, Value: TagLangRU}},
		"se":          {{Type: TagTypeRegion, Value: TagRegionSE}, {Type: TagTypeLang, Value: TagLangSV}},
		"sg":          {{Type: TagTypeRegion, Value: TagRegionSG}}, // Singapore (multilingual)
		"si":          {{Type: TagTypeRegion, Value: TagRegionSI}, {Type: TagTypeLang, Value: TagLangSL}},
		"sk":          {{Type: TagTypeRegion, Value: TagRegionSK}, {Type: TagTypeLang, Value: TagLangSK}},
		"th":          {{Type: TagTypeRegion, Value: TagRegionTH}, {Type: TagTypeLang, Value: TagLangTH}},
		// Turkey - context-aware: ()=region/lang, []=translated (see filename_parser.go)
		"tr": {{Type: TagTypeRegion, Value: TagRegionTR}},
		"tw": {{Type: TagTypeRegion, Value: TagRegionTW}, {Type: TagTypeLang, Value: TagLangZH}}, // Taiwan
		"us": {{Type: TagTypeRegion, Value: TagRegionUS}, {Type: TagTypeLang, Value: TagLangEN}},
		"vn": {{Type: TagTypeRegion, Value: TagRegionVN}, {Type: TagTypeLang, Value: TagLangVI}},
		"w":  {{Type: TagTypeRegion, Value: TagRegionWorld}}, // MiSTer Arcade shorthand for "World"
		"yu": {{Type: TagTypeRegion, Value: TagRegionYU}},
		"za": {{Type: TagTypeRegion, Value: TagRegionZA}},

		// ============================================================================
		// LANGUAGE MAPPINGS
		// ============================================================================
		// Note: Some language codes overlap with region codes above and are merged there.
		// These are either standalone language codes or ones where the region mapping doesn't auto-add the language.
		// The following are already mapped with regions: cs, da, fi, nl, no, pt, sv
		"ar": {{Type: TagTypeLang, Value: TagLangAR}},
		"bs": {{Type: TagTypeLang, Value: TagLangBS}},
		"da": {{Type: TagTypeLang, Value: TagLangDA}},
		"el": {{Type: TagTypeLang, Value: TagLangEL}},
		"en": {{Type: TagTypeLang, Value: TagLangEN}},
		"eo": {{Type: TagTypeLang, Value: TagLangEO}},
		"fa": {{Type: TagTypeLang, Value: TagLangFA}},
		"ga": {{Type: TagTypeLang, Value: TagLangGA}},
		"gu": {{Type: TagTypeLang, Value: TagLangGU}},
		"he": {{Type: TagTypeLang, Value: TagLangHE}},
		"hi": {{Type: TagTypeLang, Value: TagLangHI}},
		"ja": {{Type: TagTypeLang, Value: TagLangJA}},
		"ko": {{Type: TagTypeLang, Value: TagLangKO}},
		"ms": {{Type: TagTypeLang, Value: TagLangMS}},
		"sl": {{Type: TagTypeLang, Value: TagLangSL}},
		"sq": {{Type: TagTypeLang, Value: TagLangSQ}},
		"sr": {{Type: TagTypeLang, Value: TagLangSR}},
		"sv": {{Type: TagTypeLang, Value: TagLangSV}},
		"ur": {{Type: TagTypeLang, Value: TagLangUR}},
		"vi": {{Type: TagTypeLang, Value: TagLangVI}},
		"yi": {{Type: TagTypeLang, Value: TagLangYI}},
		"zh": {{Type: TagTypeLang, Value: TagLangZH}},
		// Language variants (not multi-language - these are specific dialects/scripts)
		// Traditional Chinese
		"ch-trad": {{Type: TagTypeLang, Value: TagLangZH}, {Type: TagTypeLang, Value: TagLangZHTrad}},
		// Simplified Chinese
		"ch-simple": {{Type: TagTypeLang, Value: TagLangZH}, {Type: TagTypeLang, Value: TagLangZHHans}},
		// Brazilian Portuguese
		"bra": {{Type: TagTypeLang, Value: TagLangPTBR}},

		// ============================================================================
		// YEAR MAPPINGS
		// ============================================================================
		// Note: Exact years (1970-2099) are handled dynamically in extractSpecialPatterns
		// Wildcard years for unknown/approximate dates (TOSEC convention)
		"19xx": {{Type: TagTypeYear, Value: TagYear19XX}}, "197x": {{Type: TagTypeYear, Value: TagYear197X}},
		"198x": {{Type: TagTypeYear, Value: TagYear198X}}, "199x": {{Type: TagTypeYear, Value: TagYear199X}},
		"20xx": {{Type: TagTypeYear, Value: TagYear20XX}}, "200x": {{Type: TagTypeYear, Value: TagYear200X}},
		"201x": {{Type: TagTypeYear, Value: TagYear201X}}, "202x": {{Type: TagTypeYear, Value: TagYear202X}},

		// ============================================================================
		// DEVELOPMENT STATUS MAPPINGS
		// ============================================================================
		"alpha":                {{Type: TagTypeUnfinished, Value: TagUnfinishedAlpha}},
		"beta":                 {{Type: TagTypeUnfinished, Value: TagUnfinishedBeta}},
		"beta-1":               {{Type: TagTypeUnfinished, Value: TagUnfinishedBeta1}},
		"beta-2":               {{Type: TagTypeUnfinished, Value: TagUnfinishedBeta2}},
		"beta-3":               {{Type: TagTypeUnfinished, Value: TagUnfinishedBeta3}},
		"beta-4":               {{Type: TagTypeUnfinished, Value: TagUnfinishedBeta4}},
		"beta-5":               {{Type: TagTypeUnfinished, Value: TagUnfinishedBeta5}},
		"preview":              {{Type: TagTypeUnfinished, Value: TagUnfinishedPreview}},
		"pre-release":          {{Type: TagTypeUnfinished, Value: TagUnfinishedPrerelease}},
		"wip":                  {{Type: TagTypeUnfinished, Value: TagUnfinishedWIP}},
		"proto":                {{Type: TagTypeUnfinished, Value: TagUnfinishedProto}},
		"prototype":            {{Type: TagTypeUnfinished, Value: TagUnfinishedProto}},
		"engineering-sample":   {{Type: TagTypeUnfinished, Value: TagUnfinishedProto}},
		"proto-1":              {{Type: TagTypeUnfinished, Value: TagUnfinishedProto1}},
		"proto-2":              {{Type: TagTypeUnfinished, Value: TagUnfinishedProto2}},
		"proto-3":              {{Type: TagTypeUnfinished, Value: TagUnfinishedProto3}},
		"proto-4":              {{Type: TagTypeUnfinished, Value: TagUnfinishedProto4}},
		"sample":               {{Type: TagTypeUnfinished, Value: TagUnfinishedSample}},
		"demo":                 {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo}},
		"playable-demo":        {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo}},
		"taikenban-sample-rom": {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo}},
		"location-test":        {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo}},
		"demo-1":               {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo1}},
		"demo-2":               {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo2}},
		"demo-auto":            {{Type: TagTypeUnfinished, Value: TagUnfinishedDemoAuto}},
		"demo-kiosk":           {{Type: TagTypeUnfinished, Value: TagUnfinishedDemoKiosk}},
		"demo-playable":        {{Type: TagTypeUnfinished, Value: TagUnfinishedDemoPlayable}},
		"demo-rolling":         {{Type: TagTypeUnfinished, Value: TagUnfinishedDemoRolling}},
		"demo-slideshow":       {{Type: TagTypeUnfinished, Value: TagUnfinishedDemoSlideshow}},
		"debug":                {{Type: TagTypeUnfinished, Value: TagUnfinishedDebug}},
		"competition":          {{Type: TagTypeUnfinished, Value: TagUnfinishedCompetition}},
		"final":                {{Type: TagTypeUnfinished, Value: TagUnfinishedFinal}},

		// ============================================================================
		// VERSION/REVISION MAPPINGS
		// ============================================================================
		// Note: Dotted versions (v1.0, v1.2.3) are handled dynamically in extractSpecialPatterns
		"rev":   {{Type: TagTypeRev, Value: TagRev1}},
		"rev-1": {{Type: TagTypeRev, Value: TagRev1}},
		"rev-2": {{Type: TagTypeRev, Value: TagRev2}},
		"rev-3": {{Type: TagTypeRev, Value: TagRev3}},
		"rev-4": {{Type: TagTypeRev, Value: TagRev4}},
		"rev-5": {{Type: TagTypeRev, Value: TagRev5}},
		"rev-a": {{Type: TagTypeRev, Value: TagRevA}},
		"rev-b": {{Type: TagTypeRev, Value: TagRevB}},
		"rev-c": {{Type: TagTypeRev, Value: TagRevC}},
		"rev-d": {{Type: TagTypeRev, Value: TagRevD}},
		"rev-e": {{Type: TagTypeRev, Value: TagRevE}},
		"rev-g": {{Type: TagTypeRev, Value: TagRevG}},
		"v":     {{Type: TagTypeRev, Value: TagRev1}},
		"v1":    {{Type: TagTypeRev, Value: TagRev1}},
		"v2":    {{Type: TagTypeRev, Value: TagRev2}},
		"v3":    {{Type: TagTypeRev, Value: TagRev3}},
		"v4":    {{Type: TagTypeRev, Value: TagRev4}},
		"v5":    {{Type: TagTypeRev, Value: TagRev5}},
		// Program revisions (NES-specific)
		"prg":  {{Type: TagTypeRev, Value: TagRevPRG}},
		"prg0": {{Type: TagTypeRev, Value: TagRevPRG0}},
		"prg1": {{Type: TagTypeRev, Value: TagRevPRG1}},
		"prg2": {{Type: TagTypeRev, Value: TagRevPRG2}},
		"prg3": {{Type: TagTypeRev, Value: TagRevPRG3}},
		"unl":  {{Type: TagTypeUnlicensed, Value: TagUnlicensed}}, // No-Intro unlicensed flag

		// ============================================================================
		// UNLICENSED/PIRATE MAPPINGS
		// ============================================================================
		"pirate":  {{Type: TagTypeUnlicensed, Value: TagUnlicensedPirate}},  // Pirate/unauthorized release
		"bootleg": {{Type: TagTypeUnlicensed, Value: TagUnlicensedBootleg}}, // Bootleg/counterfeit hardware copy

		// ============================================================================
		// ALTERNATE VERSION MAPPINGS
		// ============================================================================
		"alt": {{Type: TagTypeAlt, Value: TagAlt}}, // Generic alternate version

		// ============================================================================
		// VIDEO FORMAT MAPPINGS (TOSEC)
		// ============================================================================
		"cga":      {{Type: TagTypeVideo, Value: TagVideoCGA}},
		"ega":      {{Type: TagTypeVideo, Value: TagVideoEGA}},
		"hgc":      {{Type: TagTypeVideo, Value: TagVideoHGC}},
		"mcga":     {{Type: TagTypeVideo, Value: TagVideoMCGA}},
		"mda":      {{Type: TagTypeVideo, Value: TagVideoMDA}},
		"ntsc":     {{Type: TagTypeVideo, Value: TagVideoNTSC}},
		"ntsc-pal": {{Type: TagTypeVideo, Value: TagVideoNTSCPAL}},
		"pal":      {{Type: TagTypeVideo, Value: TagVideoPAL}},
		"pal-60":   {{Type: TagTypeVideo, Value: TagVideoPAL60}},
		"pal60":    {{Type: TagTypeVideo, Value: TagVideoPAL60}}, // "PAL60" without separator
		"pal-ntsc": {{Type: TagTypeVideo, Value: TagVideoPALNTSC}},
		"svga":     {{Type: TagTypeVideo, Value: TagVideoSVGA}},
		"vga":      {{Type: TagTypeVideo, Value: TagVideoVGA}},
		"xga":      {{Type: TagTypeVideo, Value: TagVideoXGA}},

		// ============================================================================
		// COPYRIGHT MAPPINGS (TOSEC)
		// ============================================================================
		"cw":   {{Type: TagTypeCopyright, Value: TagCopyrightCW}},  // Cardware
		"cw-r": {{Type: TagTypeCopyright, Value: TagCopyrightCWR}}, // Cardware (registered)
		"fw":   {{Type: TagTypeCopyright, Value: TagCopyrightFW}},  // Freeware
		"gw":   {{Type: TagTypeCopyright, Value: TagCopyrightGW}},  // Giftware
		"gw-r": {{Type: TagTypeCopyright, Value: TagCopyrightGWR}}, // Giftware (registered)
		"lw":   {{Type: TagTypeCopyright, Value: TagCopyrightLW}},  // Linkware
		"pd":   {{Type: TagTypeCopyright, Value: TagCopyrightPD}},  // Public domain
		"sw":   {{Type: TagTypeCopyright, Value: TagCopyrightSW}},  // Shareware
		"sw-r": {{Type: TagTypeCopyright, Value: TagCopyrightSWR}}, // Shareware (registered)

		// ============================================================================
		// DUMP INFO MAPPINGS (TOSEC)
		// ============================================================================
		// Note: "tr" (translated) is merged with Turkey region mapping above
		// Note: "v" (virus) is merged with version mapping below
		"cr": {{Type: TagTypeDump, Value: TagDumpCracked}},   // Cracked
		"f":  {{Type: TagTypeDump, Value: TagDumpFixed}},     // Fixed
		"h":  {{Type: TagTypeDump, Value: TagDumpHacked}},    // Hacked
		"m":  {{Type: TagTypeDump, Value: TagDumpModified}},  // Modified
		"p":  {{Type: TagTypeDump, Value: TagDumpPirated}},   // Pirated
		"t":  {{Type: TagTypeDump, Value: TagDumpTrained}},   // Trained
		"o":  {{Type: TagTypeDump, Value: TagDumpOverdump}},  // Overdump
		"u":  {{Type: TagTypeDump, Value: TagDumpUnderdump}}, // Underdump
		"b":  {{Type: TagTypeDump, Value: TagDumpBad}},       // Bad dump
		"a":  {{Type: TagTypeDump, Value: TagDumpAlternate}}, // Alternate
		"!":  {{Type: TagTypeDump, Value: TagDumpVerified}},  // Verified good dump
		"!p": {{Type: TagTypeDump, Value: TagDumpPending}},   // Pending verification (GoodTools)
		// Bad checksum but good dump (GoodTools Genesis)
		"c": {{Type: TagTypeDump, Value: TagDumpChecksumBad}},
		// Unknown checksum status (GoodTools Genesis)
		"x":    {{Type: TagTypeDump, Value: TagDumpChecksumUnknown}},
		"bios": {{Type: TagTypeDump, Value: TagDumpBIOS}}, // BIOS dump
		// Far East Copier hack
		"hffe": {{Type: TagTypeDump, Value: TagDumpHacked}, {Type: TagTypeDump, Value: TagDumpHackedFFE}},
		// "hi" is ambiguous: Hindi language vs hacked intro - handled in filename_parser.go
		// Hacked intro removed
		"hir": {{Type: TagTypeDump, Value: TagDumpHacked}, {Type: TagTypeDump, Value: TagDumpHackedIntroRemov}},
		// Intro removed with 00 fill
		"hir00": {{Type: TagTypeDump, Value: TagDumpHacked}, {Type: TagTypeDump, Value: TagDumpHackedIntroRemov}},
		// Intro removed with ff fill
		"hirff": {{Type: TagTypeDump, Value: TagDumpHacked}, {Type: TagTypeDump, Value: TagDumpHackedIntroRemov}},

		// ============================================================================
		// TOSEC SYSTEM-SPECIFIC MAPPINGS
		// ============================================================================
		// Nintendo handheld compatibility
		"gbc":           {{Type: TagTypeCompatibility, Value: TagCompatibilityGameboyColor}},
		"dsi":           {{Type: TagTypeCompatibility, Value: TagCompatibilityDSi}},
		"gb-compatible": {{Type: TagTypeCompatibility, Value: TagCompatibilityGameboy}},
		"sgb-enhanced":  {{Type: TagTypeCompatibility, Value: TagCompatibilityGameboySGB}},
		"sg-enhanced":   {{Type: TagTypeCompatibility, Value: TagCompatibilityPCEngineSupergrafx}},
		"cgbplussgb-enhanced": {
			{Type: TagTypeCompatibility, Value: TagCompatibilityGameboyColor},
			{Type: TagTypeCompatibility, Value: TagCompatibilityGameboySGB},
		},
		"sgb-enhanced-gb-compatible": {
			{Type: TagTypeCompatibility, Value: TagCompatibilityGameboySGB},
			{Type: TagTypeCompatibility, Value: TagCompatibilityGameboy},
		},
		// Apple II systems
		"iiplus": {{Type: TagTypeCompatibility, Value: TagCompatibilityApple2Plus}},
		"iie":    {{Type: TagTypeCompatibility, Value: TagCompatibilityApple2E}},
		// Memory requirements
		"3k":        {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory3K}},
		"4k":        {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory4K}},
		"8k":        {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory8K}},
		"16k":       {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory16K}},
		"19k":       {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory19K}},
		"64k":       {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory64K}},
		"128k":      {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory128K}},
		"48k-128k":  {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory48K128K}},
		"48-128k":   {{Type: TagTypeCompatibility, Value: TagCompatibilityMemory48K128K}}, // ZX Spectrum "48-128K"
		"a000":      {{Type: TagTypeCompatibility, Value: TagCompatibilityLoadA000}},      // VIC-20 load at $A000
		"basic":     {{Type: TagTypeCompatibility, Value: TagCompatibilityBasic}},         // Requires BASIC
		"pascal":    {{Type: TagTypeCompatibility, Value: TagCompatibilityPascal}},        // Requires Pascal
		"cpm":       {{Type: TagTypeCompatibility, Value: TagCompatibilityCPM}},           // Requires CP/M
		"rdos":      {{Type: TagTypeCompatibility, Value: TagCompatibilityRDOS}},          // Atari RDOS
		"os-b":      {{Type: TagTypeCompatibility, Value: TagCompatibilityOSB}},           // Atari OS-B
		"sedoric":   {{Type: TagTypeCompatibility, Value: TagCompatibilitySedoric}},       // Oric Sedoric
		"lnx":       {{Type: TagTypeMedia, Value: TagMediaLNX}},                           // C64 Lynx archive
		"k-file":    {{Type: TagTypeMedia, Value: TagMediaKFile}},                         // Atari K-File disk image
		"no-boot":   {{Type: TagTypeDump, Value: TagDumpNoBoot}},                          // Non-bootable dump
		"type-in":   {{Type: TagTypeDistribution, Value: TagDistributionTypeIn}},          // Magazine type-in
		"multipart": {{Type: TagTypeMedia, Value: TagMediaPart}},                          // Multi-part file
		// Amiga systems
		"plus2":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaPlus2}},
		"plus2a":                 {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaPlus2A}},
		"plus3":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaPlus3}},
		"130xe":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAtari130XE}},
		"a1000":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA1000}},
		"a1200":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA1200}},
		"a1200-a4000":            {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA1200A4000}},
		"a2000":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA2000}},
		"a2000-a3000":            {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA2000A3000}},
		"a2024":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA2024}},
		"a2500-a3000ux":          {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA2500A3000UX}},
		"a3000":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA3000}},
		"a4000":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA4000}},
		"a4000t":                 {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA4000T}},
		"a500":                   {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500}},
		"a500plus":               {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500Plus}},
		"a500-a1000-a2000":       {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500A1000A2000}},
		"a500-a1000-a2000-cdtv":  {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500A1000A2000CDTV}},
		"a500-a1200":             {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500A1200}},
		"a500-a1200-a2000-a4000": {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500A1200A2000A4000}},
		"a500-a2000":             {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500A2000}},
		"a500-a600-a2000":        {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA500A600A2000}},
		"a570":                   {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA570}},
		"a600":                   {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA600}},
		"a600hd":                 {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaA600HD}},
		"aga":                    {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaAGA}},
		"aga-cd32":               {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaAGACD32}},
		"aladdin-deck-enhancer":  {{Type: TagTypeAddon, Value: TagAddonLockonDeckenhancer}},
		"cd32":                   {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaCD32}},
		"cdtv":                   {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaCDTV}},
		"computrainer":           {{Type: TagTypeAddon, Value: TagAddonControllerComputrainer}},
		"doctor-pc-jr":           {{Type: TagTypeCompatibility, Value: TagCompatibilityIBMPCDoctorPCJr}},
		"ecs":                    {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaECS}},
		"ecs-aga":                {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaECSAGA}},
		"executive":              {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariExecutive}},
		"mega-st":                {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariMegaST}},
		"mega-ste":               {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariMegaSTE}},
		"ocs":                    {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaOCS}},
		"ocs-aga":                {{Type: TagTypeCompatibility, Value: TagCompatibilityAmigaOCSAGA}},
		"orch80":                 {{Type: TagTypeCompatibility, Value: TagCompatibilityMiscOrch80}},
		"osbourne-1":             {{Type: TagTypeCompatibility, Value: TagCompatibilityOsbourneOsbourne1}},
		"piano90":                {{Type: TagTypeCompatibility, Value: TagCompatibilityMiscPiano90}},
		"playchoice-10":          {{Type: TagTypeCompatibility, Value: TagCompatibilityNintendoPlaychoice10}},
		"plus4":                  {{Type: TagTypeCompatibility, Value: TagCompatibilityCommodorePlus4}},
		"primo-a":                {{Type: TagTypeCompatibility, Value: TagCompatibilityPrimoPrimoA}},
		"primo-a64":              {{Type: TagTypeCompatibility, Value: TagCompatibilityPrimoPrimoA64}},
		"primo-b":                {{Type: TagTypeCompatibility, Value: TagCompatibilityPrimoPrimoB}},
		"primo-b64":              {{Type: TagTypeCompatibility, Value: TagCompatibilityPrimoPrimoB64}},
		"pro-primo":              {{Type: TagTypeCompatibility, Value: TagCompatibilityPrimoProprimo}},
		"st":                     {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariST}},
		"ste":                    {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariSTE}},
		"ste-falcon":             {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariSTEFalcon}},
		"tt":                     {{Type: TagTypeCompatibility, Value: TagCompatibilityAtariTT}},
		"turbo-r-gt":             {{Type: TagTypeCompatibility, Value: TagCompatibilityMSXTurboRGT}},
		"turbo-r-st":             {{Type: TagTypeCompatibility, Value: TagCompatibilityMSXTurboRST}},
		"vs-dualsystem":          {{Type: TagTypeCompatibility, Value: TagCompatibilityNintendoVSDualsystem}},
		"vs-unisystem":           {{Type: TagTypeCompatibility, Value: TagCompatibilityNintendoVSUnisystem}},

		// ============================================================================
		// INPUT / CONTROL MAPPINGS
		// ============================================================================
		// Control-scheme qualifiers used in arcade (.mra) filenames, e.g.
		// "Jackal (W, Rotary)". Without these the control variant is dropped and
		// sibling arcade entries become indistinguishable.
		"rotary":     {{Type: TagTypeInput, Value: TagInputJoystickRotary}}, // rotary joystick
		"trackball":  {{Type: TagTypeInput, Value: TagInputTrackball}},      // trackball
		"paddle":     {{Type: TagTypeInput, Value: TagInputPaddle}},         // paddle
		"twin-stick": {{Type: TagTypeInput, Value: TagInputStickTwin}},      // twin/dual stick

		// ============================================================================
		// ARCADE AND SPECIAL HARDWARE MAPPINGS
		// ============================================================================
		"vs":       {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardNintendoVS}},   // VS System arcade
		"nss":      {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardNintendoNSS}},  // Nintendo Super System arcade
		"megaplay": {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaMegaplay}}, // MegaPlay arcade
		"mp":       {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaMegaplay}}, // MegaPlay (short form)
		// Arcade cabinet orientation.
		"upright":  {{Type: TagTypeCabinet, Value: TagCabinetUpright}},
		"cocktail": {{Type: TagTypeCabinet, Value: TagCabinetCocktail}},
		"cabaret":  {{Type: TagTypeCabinet, Value: TagCabinetCabaret}},
		"sitdown":  {{Type: TagTypeCabinet, Value: TagCabinetSitdown}},
		// Arcade copy-protection state (chip families handled by parseProtectionChip).
		"no-protection": {{Type: TagTypeProtection, Value: TagProtectionNone}},
		"encrypted":     {{Type: TagTypeProtection, Value: TagProtectionEncrypted}},
		"decrypted":     {{Type: TagTypeProtection, Value: TagProtectionDecrypted}},
		"mc-8123":       {{Type: TagTypeProtection, Value: TagProtectionMC8123}},
		"mc8123":        {{Type: TagTypeProtection, Value: TagProtectionMC8123}},
		// Sega System board shorthand used in MiSTer arcade MRA names, e.g. "(World, S16A)".
		"s16":  {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16}},  // Sega System 16
		"s16a": {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16A}}, // Sega System 16A
		"s16b": {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16B}}, // Sega System 16B
		"s16c": {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16C}}, // Sega System 16C
		"s18":  {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem18}},  // Sega System 18
		"s24":  {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem24}},  // Sega System 24
		"s32":  {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem32}},  // Sega System 32
		// Full-word forms of the same Sega System boards (e.g. "(World, System 16B)").
		"system-16":    {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16}},
		"system-16a":   {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16A}},
		"system-16b":   {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16B}},
		"system-16c":   {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem16C}},
		"system-18":    {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem18}},
		"system-24":    {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem24}},
		"system-32":    {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardSegaSystem32}},
		"cps-changer":  {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardCapcomCPSChanger}},
		"m72":          {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardIremM72}}, // Irem M72
		"m72-hardware": {{Type: TagTypeArcadeBoard, Value: TagArcadeBoardIremM72}}, // Irem M72 (full form)
		"pc10":         {{Type: TagTypeCompatibility, Value: TagCompatibilityNintendoPlaychoice10}},
		// "bs" is ambiguous: Bosnian language vs Satellaview - handled in filename_parser.go
		"satellaview": {{Type: TagTypeAddon, Value: TagAddonOnlineSatellaview}}, // Satellaview online service
		// "st" is ambiguous: Sufami Turbo vs other uses - handled in filename_parser.go
		"sufami-turbo": {{Type: TagTypeAddon, Value: TagAddonPeripheralSufami}}, // Sufami Turbo cartridge adapter
		// "np" is ambiguous: Nintendo Power vs other uses - handled in filename_parser.go
		"nintendo-power": {{Type: TagTypeAddon, Value: TagAddonOnlineNintendopower}}, // Nintendo Power kiosk service
		// J-Cart (Genesis controller ports)
		"j-cart":         {{Type: TagTypeEmbedded, Value: TagEmbeddedSlotJCart}},
		"sn":             {{Type: TagTypeAddon, Value: TagAddonOnlineSeganet}},         // Sega-Net online service
		"sega-net":       {{Type: TagTypeAddon, Value: TagAddonOnlineSeganet}},         // Sega-Net (full name)
		"sachen":         {{Type: TagTypeUnlicensed, Value: TagUnlicensedSachen}},      // Sachen unlicensed (NES)
		"rumble-version": {{Type: TagTypeEmbedded, Value: TagEmbeddedVibrationRumble}}, // Rumble built into cartridge
		// Roland MT-32 MIDI sound module
		"mt-32": {{Type: TagTypeAddon, Value: TagAddonMidiMT32}},
		"mt32":  {{Type: TagTypeAddon, Value: TagAddonMidiMT32}}, // Roland MT-32 (no dash)

		// ============================================================================
		// PLAYER COUNT MAPPINGS
		// ============================================================================
		// Maps player count tags from arcade filenames to canonical player count tags.
		// MiSTer Arcade MRA convention uses short form: "(2P)", "(4P)"
		// Other conventions use long form: "(2 Players)", "(4 Players)"

		// Short form: "2P", "4P" → normalized to "2p", "4p"
		"1p": {{Type: TagTypePlayers, Value: TagPlayers1}},
		"2p": {{Type: TagTypePlayers, Value: TagPlayers2}},
		"3p": {{Type: TagTypePlayers, Value: TagPlayers3}},
		"4p": {{Type: TagTypePlayers, Value: TagPlayers4}},
		"5p": {{Type: TagTypePlayers, Value: TagPlayers5}},
		"6p": {{Type: TagTypePlayers, Value: TagPlayers6}},
		"7p": {{Type: TagTypePlayers, Value: TagPlayers7}},
		"8p": {{Type: TagTypePlayers, Value: TagPlayers8}},
		// Long form: "2 Players", "4 Players" → normalized to "2-players", "4-players"
		"1-player":  {{Type: TagTypePlayers, Value: TagPlayers1}},
		"2-players": {{Type: TagTypePlayers, Value: TagPlayers2}},
		"3-players": {{Type: TagTypePlayers, Value: TagPlayers3}},
		"4-players": {{Type: TagTypePlayers, Value: TagPlayers4}},
		"5-players": {{Type: TagTypePlayers, Value: TagPlayers5}},
		"6-players": {{Type: TagTypePlayers, Value: TagPlayers6}},
		"7-players": {{Type: TagTypePlayers, Value: TagPlayers7}},
		"8-players": {{Type: TagTypePlayers, Value: TagPlayers8}},

		// ============================================================================
		// MULTICART AND COMPILATION MAPPINGS
		// ============================================================================
		"vol":   {{Type: TagTypeMultigame, Value: TagMultigameVol1}},
		"vol-1": {{Type: TagTypeMultigame, Value: TagMultigameVol1}},
		"vol-2": {{Type: TagTypeMultigame, Value: TagMultigameVol2}},
		"vol-3": {{Type: TagTypeMultigame, Value: TagMultigameVol3}},
		"vol-4": {{Type: TagTypeMultigame, Value: TagMultigameVol4}},
		"vol-5": {{Type: TagTypeMultigame, Value: TagMultigameVol5}},
		"vol-6": {{Type: TagTypeMultigame, Value: TagMultigameVol6}},
		"vol-7": {{Type: TagTypeMultigame, Value: TagMultigameVol7}},
		"vol-8": {{Type: TagTypeMultigame, Value: TagMultigameVol8}},
		"vol-9": {{Type: TagTypeMultigame, Value: TagMultigameVol9}},
		"menu":  {{Type: TagTypeMultigame, Value: TagMultigameMenu}}, // Multicart menu ROM

		// ============================================================================
		// SPECIAL EDITION AND BUNDLE MAPPINGS
		// ============================================================================
		"bundle":         {{Type: TagTypeReboxed, Value: TagReboxedBundle}},
		"md-bundle":      {{Type: TagTypeReboxed, Value: TagReboxedBundleGenesis}},
		"genesis-bundle": {{Type: TagTypeReboxed, Value: TagReboxedBundleGenesis}},

		// ============================================================================
		// SUPPLEMENT MAPPINGS
		// ============================================================================
		// Supplementary content types (DLC, updates, expansions)
		"dlc":    {{Type: TagTypeSupplement, Value: TagSupplementDLC}},
		"update": {{Type: TagTypeSupplement, Value: TagSupplementUpdate}},
		"patch":  {{Type: TagTypeSupplement, Value: TagSupplementUpdate}}, // Merged with update
		// For content expansions, not hardware peripherals
		"addon":  {{Type: TagTypeSupplement, Value: TagSupplementExpansion}},
		"theme":  {{Type: TagTypeSupplement, Value: TagSupplementTheme}},  // Visual themes (PS3/Vita/PSP)
		"avatar": {{Type: TagTypeSupplement, Value: TagSupplementAvatar}}, // Avatar items (PS3/Vita)

		// ============================================================================
		// DISTRIBUTION PLATFORM MAPPINGS
		// ============================================================================
		// Digital distribution platforms, online services, and sourced releases
		"virtual-console":               {{Type: TagTypeDistribution, Value: TagDistributionVirtualConsole}},
		"wii-virtual-console":           {{Type: TagTypeDistribution, Value: TagDistributionVirtualConsole}},
		"wii-u-virtual-console":         {{Type: TagTypeDistribution, Value: TagDistributionVirtualConsole}},
		"wii-and-wii-u-virtual-console": {{Type: TagTypeDistribution, Value: TagDistributionVirtualConsole}},
		"3ds-virtual-console":           {{Type: TagTypeDistribution, Value: TagDistributionVirtualConsole}},
		"wiiware":                       {{Type: TagTypeDistribution, Value: TagDistributionWiiWare}},
		"xblig":                         {{Type: TagTypeDistribution, Value: TagDistributionXBLIG}},
		"dsiware":                       {{Type: TagTypeDistribution, Value: TagDistributionDSiWare}},
		"gamecube":                      {{Type: TagTypeDistribution, Value: TagDistributionGameCube}},
		"switch-online":                 {{Type: TagTypeDistribution, Value: TagDistributionSwitchOnline}},
		"nintendo-switch":               {{Type: TagTypeDistribution, Value: TagDistributionSwitchOnline}},
		"disk-writer":                   {{Type: TagTypeDistribution, Value: TagDistributionDiskWriter}},
		"steam":                         {{Type: TagTypeDistribution, Value: TagDistributionSteam}},
		"sega-channel":                  {{Type: TagTypeDistribution, Value: TagDistributionSegaChannel}},
		"genesis-mini":                  {{Type: TagTypeDistribution, Value: TagDistributionGenesisMini}},
		"mega-drive-mini":               {{Type: TagTypeDistribution, Value: TagDistributionGenesisMini}},
		"genesis-mini-mega-drive-mini":  {{Type: TagTypeDistribution, Value: TagDistributionGenesisMini}},
		"sega-ages":                     {{Type: TagTypeDistribution, Value: TagDistributionSegaAges}},
		"sega-smash-pack":               {{Type: TagTypeDistribution, Value: TagDistributionSegaSmashPack}},
		"sega-smash-pack-2":             {{Type: TagTypeDistribution, Value: TagDistributionSegaSmashPack}},
		"wii":                           {{Type: TagTypeDistribution, Value: TagDistributionWii}},
		"club-nintendo":                 {{Type: TagTypeDistribution, Value: TagDistributionClubNintendo}},
		"gba-e-reader":                  {{Type: TagTypeDistribution, Value: TagDistributionGBAEReader}},

		// Digital compilation releases — ROMs sourced from named publisher compilation packages
		"castlevania-anniversary-collection": {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"castlevania-advance-collection":     {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"contra-anniversary-collection":      {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"mega-man-legacy-collection":         {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"mega-man-x-legacy-collection":       {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"disney-classic-games":               {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"the-disney-afternoon-collection":    {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"seiken-densetsu-collection":         {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"namcot-collection":                  {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"darius-cozmic-collection":           {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"bomberman-collection":               {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"sega-classic-collection":            {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"collection-of-mana":                 {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"collection-of-saga":                 {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},
		"arcade-classic-pak":                 {{Type: TagTypeDistribution, Value: TagDistributionCompilation}},

		// ============================================================================
		// MEDIA TYPE MAPPINGS
		// ============================================================================
		// Note: "Disc X of Y" format is handled specially in getTagsFromFileName()
		"disc":      {{Type: TagTypeMedia, Value: TagMediaDisc}},
		"disc-1":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc1}},
		"disc-2":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc2}},
		"disc-3":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc3}},
		"disc-4":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc4}},
		"disc-5":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc5}},
		"disc-6":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc6}},
		"disc-7":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc7}},
		"disc-8":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc8}},
		"disc-9":    {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc9}},
		"disc-10":   {{Type: TagTypeMedia, Value: TagMediaDisc}, {Type: TagTypeDisc, Value: TagDisc10}},
		"disk":      {{Type: TagTypeMedia, Value: TagMediaDisk}},
		"file":      {{Type: TagTypeMedia, Value: TagMediaFile}},
		"part":      {{Type: TagTypeMedia, Value: TagMediaPart}},
		"side":      {{Type: TagTypeMedia, Value: TagMediaSide}},
		"side-a":    {{Type: TagTypeMedia, Value: TagMediaSideA}}, // Cassette/disk side A
		"side-b":    {{Type: TagTypeMedia, Value: TagMediaSideB}}, // Cassette/disk side B
		"side-c":    {{Type: TagTypeMedia, Value: TagMediaSideC}}, // Cassette/disk side C
		"side-d":    {{Type: TagTypeMedia, Value: TagMediaSideD}}, // Cassette/disk side D
		"tape":      {{Type: TagTypeMedia, Value: TagMediaTape}},
		"cart":      {{Type: TagTypeMedia, Value: TagMediaCart}},      // Cartridge format
		"cartridge": {{Type: TagTypeMedia, Value: TagMediaCart}},      // Cartridge (full name)
		"n64dd":     {{Type: TagTypeMedia, Value: TagMediaN64DD}},     // Nintendo 64DD disk
		"fds":       {{Type: TagTypeMedia, Value: TagMediaFDS}},       // Famicom Disk System
		"e-reader":  {{Type: TagTypeMedia, Value: TagMediaEReader}},   // e-Reader card
		"mb":        {{Type: TagTypeMedia, Value: TagMediaMultiboot}}, // Multiboot ROM (GBA)
		"multiboot": {{Type: TagTypeMedia, Value: TagMediaMultiboot}}, // Multiboot (full name)
		// Disk-X-of-Y compound patterns (commonly found in TOSEC DATs)
		"disk-1-of-2": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc1},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal2},
		},
		"disk-2-of-2": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc2},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal2},
		},
		"disk-1-of-3": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc1},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal3},
		},
		"disk-2-of-3": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc2},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal3},
		},
		"disk-3-of-3": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc3},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal3},
		},
		"disk-1-of-4": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc1},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal4},
		},
		"disk-2-of-4": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc2},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal4},
		},
		"disk-3-of-4": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc3},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal4},
		},
		"disk-4-of-4": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc4},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal4},
		},
		"disk-1-of-5": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc1},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal5},
		},
		"disk-2-of-5": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc2},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal5},
		},
		"disk-3-of-5": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc3},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal5},
		},
		"disk-4-of-5": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc4},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal5},
		},
		"disk-5-of-5": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc5},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal5},
		},
		"disk-1-of-6": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc1},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal6},
		},
		"disk-2-of-6": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc2},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal6},
		},
		"disk-3-of-6": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc3},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal6},
		},
		"disk-4-of-6": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc4},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal6},
		},
		"disk-5-of-6": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc5},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal6},
		},
		"disk-6-of-6": {
			{Type: TagTypeMedia, Value: TagMediaDisk},
			{Type: TagTypeDisc, Value: TagDisc6},
			{Type: TagTypeDiscTotal, Value: TagDiscTotal6},
		},
		"adam": {{Type: TagTypeCompatibility, Value: TagCompatibilityColecoAdam}}, // ColecoVision ADAM

		// ============================================================================
		// EDITION MAPPINGS
		// ============================================================================
		// Edition markers (remaster, special, deluxe, etc.)
		"remaster":   {{Type: TagTypeEdition, Value: TagEditionRemaster}},
		"remastered": {{Type: TagTypeEdition, Value: TagEditionRemaster}},
		"enhanced":   {{Type: TagTypeEdition, Value: TagEditionRemaster}},

		// ============================================================================
		// LANGUAGE FULL-NAME ALIASES
		// ============================================================================
		// Full adjective forms of languages, absent from allTagMappings until now.
		// These match parenthesis groups like (German), (French), (Spanish) in filenames.
		// Keep these language-only: adjectives describe the text/audio language, not the release region.
		"english":    {{Type: TagTypeLang, Value: TagLangEN}},
		"french":     {{Type: TagTypeLang, Value: TagLangFR}},
		"german":     {{Type: TagTypeLang, Value: TagLangDE}},
		"spanish":    {{Type: TagTypeLang, Value: TagLangES}},
		"italian":    {{Type: TagTypeLang, Value: TagLangIT}},
		"japanese":   {{Type: TagTypeLang, Value: TagLangJA}},
		"dutch":      {{Type: TagTypeLang, Value: TagLangNL}},
		"swedish":    {{Type: TagTypeLang, Value: TagLangSV}},
		"norwegian":  {{Type: TagTypeLang, Value: TagLangNO}},
		"finnish":    {{Type: TagTypeLang, Value: TagLangFI}},
		"polish":     {{Type: TagTypeLang, Value: TagLangPL}},
		"portuguese": {{Type: TagTypeLang, Value: TagLangPT}},
		"russian":    {{Type: TagTypeLang, Value: TagLangRU}},
		"chinese":    {{Type: TagTypeLang, Value: TagLangZH}},
		"korean":     {{Type: TagTypeLang, Value: TagLangKO}},

		// ============================================================================
		// RELEASE / DISTRIBUTION STATUS
		// ============================================================================
		// Words that appear as unmatched paren groups in filenames and describe how a
		// game was distributed, not who made it. Mapping these here means they are
		// resolved before the credit-promotion fallback runs.
		"homebrew":       {{Type: TagTypeRelease, Value: TagReleaseHomebrew}},
		"promo":          {{Type: TagTypeRelease, Value: TagReleasePromo}},
		"not-for-resale": {{Type: TagTypeRelease, Value: TagReleaseNotForResale}},
		"kiosk":          {{Type: TagTypeRelease, Value: TagReleaseKiosk}},
		"aftermarket":    {{Type: TagTypeUnlicensed, Value: TagUnlicensedAftermarket}},
		"hack":           {{Type: TagTypeUnlicensed, Value: TagUnlicensedHack}},
		"unreleased":     {{Type: TagTypeRelease, Value: TagReleaseUnreleased}},
		"unpublished":    {{Type: TagTypeRelease, Value: TagReleaseUnreleased}},
		"public-domain":  {{Type: TagTypeRelease, Value: TagReleasePublicDomain}},

		// Japanese release/edition descriptors
		"reprint":            {{Type: TagTypeRelease, Value: TagReleaseReissue}},
		"re-release":         {{Type: TagTypeRelease, Value: TagReleaseReissue}},
		"fukkokuban":         {{Type: TagTypeRelease, Value: TagReleaseReissue}},
		"hb":                 {{Type: TagTypeRelease, Value: TagReleaseHomebrew}},   // arcade "hb" = homebrew
		"taikenban":          {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo}}, // Demo/trial version
		"shinsaku-taikenban": {{Type: TagTypeUnfinished, Value: TagUnfinishedDemo}}, // New demo/trial
		"ura":                {{Type: TagTypeAlt, Value: TagAlt}},                   // Alternate/secret version
	}
})
