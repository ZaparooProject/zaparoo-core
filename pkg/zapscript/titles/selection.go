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

package titles

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// SelectBestResult implements intelligent selection when multiple media match a slug.
// Returns the best result and a confidence score (0.0-1.0) based on match quality and tag match quality.
// matchQuality should be 1.0 for exact matches, or the similarity score (0.0-1.0) for fuzzy matches.
// launchers is used to prioritize file types based on launcher extension order (earlier = better).
func SelectBestResult(
	results []database.SearchResultWithCursor,
	tagFilters []zapscript.TagFilter,
	cfg *config.Instance,
	matchQuality float64,
	launchers []platforms.Launcher,
) (result database.SearchResultWithCursor, confidence float64) {
	return pickBestResult(&log.Logger, results, tagFilters, cfg, matchQuality, launchers)
}

// SelectDefaultVersion picks the version of one title a bare title launch
// would prefer, using the same priorities as SelectBestResult. It does not log
// each decision, so it suits callers that pick for many titles at once.
func SelectDefaultVersion(
	results []database.SearchResultWithCursor,
	cfg *config.Instance,
	launchers []platforms.Launcher,
) database.SearchResultWithCursor {
	nop := zerolog.Nop()
	result, _ := pickBestResult(&nop, results, nil, cfg, 1.0, launchers)
	return result
}

func pickBestResult(
	logger *zerolog.Logger,
	results []database.SearchResultWithCursor,
	tagFilters []zapscript.TagFilter,
	cfg *config.Instance,
	matchQuality float64,
	launchers []platforms.Launcher,
) (result database.SearchResultWithCursor, confidence float64) {
	if len(results) == 1 {
		// If there's only ONE match, that's what the user searched for - return it
		// Variant exclusion only decides between a variant and a main release
		tagConfidence := CalculateTagMatchConfidence(&results[0], tagFilters)
		confidence = matchQuality * tagConfidence
		logger.Info().Msgf("single result, confidence: %.2f (match: %.2f, tags: %.2f)",
			confidence, matchQuality, tagConfidence)
		return results[0], confidence
	}

	// A tie-break below may resolve across results that are not files of one game
	// but entirely different titles (e.g. a bare prefix match spanning "Street
	// Fighter II The World Warrior" and "...Champion Edition"). Whichever
	// priority settles it, that pick is a guess between different games, not a
	// found answer, and finalConfidence discounts it accordingly. Computed once,
	// upfront: filtering below only narrows the set, never adds a title back.
	ambiguousTitles := titlesSpanDifferentIDs(results)

	initialCount := len(results)
	logger.Info().Msgf("multiple results found (%d), picking best match", initialCount)

	// Priority 1: If user provided specific tags, filter by those first
	if len(tagFilters) > 0 {
		filtered := FilterByTags(results, tagFilters)
		if len(filtered) == 1 {
			tagConfidence := CalculateTagMatchConfidence(&filtered[0], tagFilters)
			confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
			logger.Info().Msgf(
				"selected result based on user-specified tags, confidence: %.2f (match: %.2f, tags: %.2f)",
				confidence, matchQuality, tagConfidence)
			return filtered[0], confidence
		}
		if len(filtered) > 0 {
			logger.Info().Msgf("tag filtering reduced candidates from %d to %d", len(results), len(filtered))
			results = filtered
		}
	}

	// Priority 2: Prefer main game over variants (exclude demos, betas, prototypes, hacks)
	// But only if user didn't explicitly request a variant via tags. A title that
	// exists only as variants keeps them all: every candidate is still the title
	// that was asked for, so the remaining priorities choose among them.
	if !hasVariantTagFilter(tagFilters) {
		mainGames := FilterOutVariants(results)
		if len(mainGames) == 1 {
			tagConfidence := CalculateTagMatchConfidence(&mainGames[0], tagFilters)
			confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
			logger.Info().Msgf("selected main game (filtered out variants), confidence: %.2f (match: %.2f, tags: %.2f)",
				confidence, matchQuality, tagConfidence)
			return mainGames[0], confidence
		}
		if len(mainGames) > 0 {
			results = mainGames
		} else {
			logger.Info().Msgf("all %d results are variants, choosing among them", len(results))
		}
	}

	// Priority 3: Prefer original releases (exclude re-releases, reboxed)
	originals := FilterOutRereleases(results)
	if len(originals) == 1 {
		tagConfidence := CalculateTagMatchConfidence(&originals[0], tagFilters)
		confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
		logger.Info().Msgf("selected original release, confidence: %.2f (match: %.2f, tags: %.2f)",
			confidence, matchQuality, tagConfidence)
		return originals[0], confidence
	}
	if len(originals) > 0 {
		results = originals
	}

	// Priority 4: Prefer configured regions
	preferredRegions := FilterByPreferredRegions(results, cfg.DefaultRegions())
	if len(preferredRegions) == 1 {
		tagConfidence := CalculateTagMatchConfidence(&preferredRegions[0], tagFilters)
		confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
		logger.Info().Msgf("selected preferred region, confidence: %.2f (match: %.2f, tags: %.2f)",
			confidence, matchQuality, tagConfidence)
		return preferredRegions[0], confidence
	}
	if len(preferredRegions) > 0 {
		results = preferredRegions
	}

	// Priority 5: Prefer configured languages
	preferredLanguages := FilterByPreferredLanguages(results, cfg.DefaultLangs())
	if len(preferredLanguages) == 1 {
		tagConfidence := CalculateTagMatchConfidence(&preferredLanguages[0], tagFilters)
		confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
		logger.Info().Msgf("selected preferred language, confidence: %.2f (match: %.2f, tags: %.2f)",
			confidence, matchQuality, tagConfidence)
		return preferredLanguages[0], confidence
	}
	if len(preferredLanguages) > 0 {
		results = preferredLanguages
	}

	// Priority 6: Prefer file types by launcher extension priority
	// Earlier position in launcher's Extensions array = higher priority
	if len(launchers) > 0 {
		preferredFiles := FilterByFileTypePriority(results, launchers)
		logger.Debug().
			Int("input_count", len(results)).
			Int("output_count", len(preferredFiles)).
			Msg("filtered by file type priority")
		if len(preferredFiles) == 1 {
			tagConfidence := CalculateTagMatchConfidence(&preferredFiles[0], tagFilters)
			confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
			logger.Info().Msgf("selected by file type priority, confidence: %.2f (match: %.2f, tags: %.2f)",
				confidence, matchQuality, tagConfidence)
			return preferredFiles[0], confidence
		}
		if len(preferredFiles) > 0 {
			results = preferredFiles
		}
	}

	// Priority 7: If still multiple, use quality-based tie-breaking heuristics
	// Considers: numeric suffix penalty, path depth, char density, name length
	selected := selectByQualityScore(results)
	tagConfidence := CalculateTagMatchConfidence(&selected, tagFilters)
	confidence = finalConfidence(matchQuality, tagConfidence, ambiguousTitles)
	logger.Info().Msgf(
		"multiple results (%d), selecting by quality score, confidence: %.2f (match: %.2f, tags: %.2f)",
		len(results), confidence, matchQuality, tagConfidence)
	return selected, confidence
}

// finalConfidence applies the ambiguous-title discount, if any, to an
// otherwise-computed confidence. Kept as one small multiplier rather than
// duplicated at each SelectBestResult return site.
func finalConfidence(matchQuality, tagConfidence float64, ambiguousTitles bool) float64 {
	confidence := matchQuality * tagConfidence
	if ambiguousTitles {
		confidence *= TitleAmbiguityDiscount
	}
	return confidence
}

// titlesSpanDifferentIDs reports whether results contains more than one
// distinct MediaTitleID - i.e. whether picking among them is a guess between
// different games, not just a choice of file for one game (region/language
// variants of a single title share one MediaTitleID by construction).
//
// A zero MediaTitleID means "unknown," not "same title": a few result-assembly
// paths don't populate it (mirroring allResultsHaveTitleIDs in mediadb), and
// every hand-written test fixture in this package leaves it unset. Treating
// zero as "same" would be the more dangerous failure - the discount is a safety
// net, so an unpopulated ID errs toward not applying it, at the cost of not
// applying it once in a rare case that also doesn't set it.
func titlesSpanDifferentIDs(results []database.SearchResultWithCursor) bool {
	if len(results) < 2 {
		return false
	}
	first := results[0].MediaTitleID
	if first == 0 {
		return false
	}
	for i := 1; i < len(results); i++ {
		id := results[i].MediaTitleID
		if id == 0 {
			return false
		}
		if id != first {
			return true
		}
	}
	return false
}

// FilterByTags filters results that match all specified tags
func FilterByTags(
	results []database.SearchResultWithCursor, tagFilters []zapscript.TagFilter,
) []database.SearchResultWithCursor {
	var filtered []database.SearchResultWithCursor

	for i := range results {
		if HasAllTags(&results[i], tagFilters) {
			filtered = append(filtered, results[i])
		}
	}

	return filtered
}

// HasAllTags checks if a result matches the specified tag filters
// Respects operator logic: AND (must have), NOT (must not have), OR (at least one)
// tagValueSets builds a lookup of a result's tags as type -> set of values. Multi-valued
// types (e.g. region:us,eu or lang:en,fr,de) keep every value rather than collapsing to a
// single last-write-wins value, so tag filters match against the full set.
func tagValueSets(result *database.SearchResultWithCursor) map[string]map[string]struct{} {
	sets := make(map[string]map[string]struct{}, len(result.Tags))
	for _, tag := range result.Tags {
		values, ok := sets[tag.Type]
		if !ok {
			values = make(map[string]struct{})
			sets[tag.Type] = values
		}
		values[tag.Tag] = struct{}{}
	}
	return sets
}

func HasAllTags(result *database.SearchResultWithCursor, tagFilters []zapscript.TagFilter) bool {
	if len(tagFilters) == 0 {
		return true
	}

	resultTags := tagValueSets(result)

	// Group filters by operator using shared logic
	andFilters, notFilters, orFilters := database.GroupTagFiltersByOperator(tagFilters)

	// Check AND filters: the result's value set for the type must contain the value.
	for _, requiredTag := range andFilters {
		values, exists := resultTags[requiredTag.Type]
		if !exists {
			// Tag type not present on result — can't evaluate.
			// Missing metadata is not a conflict, so skip rather
			// than rejecting results that simply lack this tag type.
			continue
		}
		if _, ok := values[requiredTag.Value]; !ok {
			return false
		}
	}

	// Check NOT filters: must NOT have ANY
	for _, excludedTag := range notFilters {
		if values, exists := resultTags[excludedTag.Type]; exists {
			if _, ok := values[excludedTag.Value]; ok {
				return false // Has a tag that should be excluded
			}
		}
	}

	// Check OR filters: AT LEAST ONE of every tag type's group
	for _, group := range database.GroupORFiltersByType(orFilters) {
		if !matchesAnyTag(resultTags, group) {
			return false
		}
	}

	return true
}

// matchesAnyTag reports whether the result carries at least one of filters.
// A credit filter also matches the developer and publisher roles, as it does
// in SQL.
func matchesAnyTag(resultTags map[string]map[string]struct{}, filters []zapscript.TagFilter) bool {
	has := func(tagType, value string) bool {
		_, ok := resultTags[tagType][value]
		return ok
	}
	for _, f := range filters {
		if has(f.Type, f.Value) {
			return true
		}
		if f.Type == string(tags.TagTypeCredit) &&
			(has(string(tags.TagTypeDeveloper), f.Value) || has(string(tags.TagTypePublisher), f.Value)) {
			return true
		}
	}
	return false
}

// FilterOutVariants removes demos, betas, prototypes, hacks, and other variants
func FilterOutVariants(results []database.SearchResultWithCursor) []database.SearchResultWithCursor {
	var filtered []database.SearchResultWithCursor

	for i := range results {
		if !IsVariant(&results[i]) {
			filtered = append(filtered, results[i])
		}
	}

	return filtered
}

// inTagFamily reports whether tag is family itself or one of its qualified
// members. Qualified values are always "family:suffix" (beta:1, demo:kiosk,
// translation:old), so a bare prefix test would also match an unrelated value
// that merely starts with the same letters.
func inTagFamily(tag string, family tags.TagValue) bool {
	name := string(family)
	return tag == name || strings.HasPrefix(tag, name+":")
}

// IsVariant checks if a result is a variant (demo, beta, prototype, hack, etc.)
func IsVariant(result *database.SearchResultWithCursor) bool {
	for _, tag := range result.Tags {
		switch tag.Type {
		case string(tags.TagTypeUnfinished):
			// Exclude demos, betas, prototypes, samples, previews, prereleases
			if inTagFamily(tag.Tag, tags.TagUnfinishedDemo) ||
				inTagFamily(tag.Tag, tags.TagUnfinishedBeta) ||
				inTagFamily(tag.Tag, tags.TagUnfinishedProto) ||
				inTagFamily(tag.Tag, tags.TagUnfinishedAlpha) ||
				inTagFamily(tag.Tag, tags.TagUnfinishedSample) ||
				inTagFamily(tag.Tag, tags.TagUnfinishedPreview) ||
				inTagFamily(tag.Tag, tags.TagUnfinishedPrerelease) {
				return true
			}
		case string(tags.TagTypeUnlicensed):
			// Exclude hacks, translations, bootlegs. Qualified members count
			// too: "translation:old" is what a [T-Fre] fan translation parses
			// to, and an exact-match test let every one of them through.
			if inTagFamily(tag.Tag, tags.TagUnlicensedHack) ||
				inTagFamily(tag.Tag, tags.TagUnlicensedTranslation) ||
				inTagFamily(tag.Tag, tags.TagUnlicensedBootleg) ||
				inTagFamily(tag.Tag, tags.TagUnlicensedClone) {
				return true
			}
		case string(tags.TagTypeDump):
			// Exclude bad dumps
			if inTagFamily(tag.Tag, tags.TagDumpBad) {
				return true
			}
		}
	}
	return false
}

// hasVariantTagFilter checks if the user explicitly requested a variant via tag filters
func hasVariantTagFilter(tagFilters []zapscript.TagFilter) bool {
	for _, filter := range tagFilters {
		// Only consider AND filters (not NOT filters)
		if filter.Operator != zapscript.TagOperatorNOT {
			if filter.Type == string(tags.TagTypeUnfinished) ||
				filter.Type == string(tags.TagTypeUnlicensed) {
				return true
			}
		}
	}
	return false
}

// FilterOutRereleases removes re-releases and reboxed versions
func FilterOutRereleases(results []database.SearchResultWithCursor) []database.SearchResultWithCursor {
	var filtered []database.SearchResultWithCursor

	for i := range results {
		if !IsRerelease(&results[i]) {
			filtered = append(filtered, results[i])
		}
	}

	return filtered
}

// IsRerelease checks if a result is a re-release
func IsRerelease(result *database.SearchResultWithCursor) bool {
	for _, tag := range result.Tags {
		switch tag.Type {
		case string(tags.TagTypeRerelease), string(tags.TagTypeReboxed):
			return true
		}
	}
	return false
}

// FilterByPreferredRegions prefers configured regions over others
func FilterByPreferredRegions(
	results []database.SearchResultWithCursor, preferredRegions []string,
) []database.SearchResultWithCursor {
	var preferred []database.SearchResultWithCursor
	var untagged []database.SearchResultWithCursor
	var others []database.SearchResultWithCursor

	for i := range results {
		regionMatch := getRegionMatch(&results[i], preferredRegions)
		switch regionMatch {
		case tagMatchPreferred:
			preferred = append(preferred, results[i])
		case tagMatchUntagged:
			untagged = append(untagged, results[i])
		case tagMatchOther:
			others = append(others, results[i])
		}
	}

	if len(preferred) > 0 {
		return preferred
	}
	if len(untagged) > 0 {
		return untagged
	}
	return others
}

type tagMatch int

const (
	tagMatchPreferred tagMatch = iota
	tagMatchUntagged
	tagMatchOther
)

// getRegionMatch checks if a result matches preferred regions
func getRegionMatch(result *database.SearchResultWithCursor, preferredRegions []string) tagMatch {
	hasRegionTag := false
	for _, tag := range result.Tags {
		if tag.Type == string(tags.TagTypeRegion) {
			hasRegionTag = true
			for _, preferred := range preferredRegions {
				if tag.Tag == preferred {
					return tagMatchPreferred
				}
			}
		}
	}
	if !hasRegionTag {
		return tagMatchUntagged
	}
	return tagMatchOther
}

// FilterByPreferredLanguages prefers configured languages over others
func FilterByPreferredLanguages(
	results []database.SearchResultWithCursor, preferredLangs []string,
) []database.SearchResultWithCursor {
	var preferred []database.SearchResultWithCursor
	var untagged []database.SearchResultWithCursor
	var others []database.SearchResultWithCursor

	for i := range results {
		langMatch := getLanguageMatch(&results[i], preferredLangs)
		switch langMatch {
		case tagMatchPreferred:
			preferred = append(preferred, results[i])
		case tagMatchUntagged:
			untagged = append(untagged, results[i])
		case tagMatchOther:
			others = append(others, results[i])
		}
	}

	if len(preferred) > 0 {
		return preferred
	}
	if len(untagged) > 0 {
		return untagged
	}
	return others
}

// getLanguageMatch checks if a result matches preferred languages
func getLanguageMatch(result *database.SearchResultWithCursor, preferredLangs []string) tagMatch {
	hasLangTag := false
	for _, tag := range result.Tags {
		if tag.Type == string(tags.TagTypeLang) {
			hasLangTag = true
			for _, preferred := range preferredLangs {
				if tag.Tag == preferred {
					return tagMatchPreferred
				}
			}
		}
	}
	if !hasLangTag {
		return tagMatchUntagged
	}
	return tagMatchOther
}

// TiebreakerScore represents a multi-component score for tie-breaking when all other
// selection criteria are exhausted. Components are compared in order (first to last).
// Lower values are preferred (better quality).
type TiebreakerScore struct {
	// NumericSuffix: Penalty for OS duplicate/copy markers like " (1)", " - Copy"
	// 0 = clean filename, 1 = has duplicate marker
	NumericSuffix int

	// PathDepth: Number of directory separators in path
	// Lower = more curated (files in root/organized folders)
	PathDepth int

	// CharDensity: Count of "messy" filename indicators (__, excessive dots, mixed separators)
	// Lower = cleaner filename
	CharDensity int

	// NameLength: Length of filename
	// Lower = simpler/cleaner name (after quality checks above)
	NameLength int
}

// Compare compares two TiebreakerScores. Returns:
// -1 if a is better (lower) than b
// 0 if a equals b
// 1 if a is worse (higher) than b
func (a TiebreakerScore) Compare(b TiebreakerScore) int {
	// Compare each component in priority order
	if a.NumericSuffix < b.NumericSuffix {
		return -1
	}
	if a.NumericSuffix > b.NumericSuffix {
		return 1
	}

	if a.PathDepth < b.PathDepth {
		return -1
	}
	if a.PathDepth > b.PathDepth {
		return 1
	}

	if a.CharDensity < b.CharDensity {
		return -1
	}
	if a.CharDensity > b.CharDensity {
		return 1
	}

	if a.NameLength < b.NameLength {
		return -1
	}
	if a.NameLength > b.NameLength {
		return 1
	}

	return 0 // Equal
}

// CalculateTiebreakerScore computes a quality score for a search result based on
// filename and path characteristics. Used as final tie-breaker when all other
// selection criteria are exhausted.
func CalculateTiebreakerScore(result *database.SearchResultWithCursor) TiebreakerScore {
	filename := filepath.Base(result.Path)
	normalizedPath := filepath.ToSlash(result.Path)

	return TiebreakerScore{
		NumericSuffix: checkNumericSuffix(filename),
		PathDepth:     strings.Count(normalizedPath, "/"),
		CharDensity:   calculateCharDensity(filename),
		NameLength:    len(filename),
	}
}

// Compile regex patterns once at package init time for efficiency
var (
	// Matches OS duplicate markers like " (1)", " (2)", " (99)", etc.
	numericSuffixRegex = regexp.MustCompile(`\s+\(\d+\)$`)
	// Matches copy indicators like " - Copy", " Copy", " - copy", " copy"
	copyIndicatorRegex = regexp.MustCompile(`\s+(-\s+)?[Cc]opy$`)
)

// checkNumericSuffix detects OS duplicate/copy markers in filenames.
// Returns 1 if found (penalty), 0 otherwise.
func checkNumericSuffix(filename string) int {
	// Remove extension for checking
	nameWithoutExt := strings.TrimSuffix(filename, filepath.Ext(filename))

	// Listing a page of games checks thousands of names, so the expressions
	// only run on the few that end the way a match must.

	// Check for OS duplicate markers: " (1)", " (2)", etc.
	if number, ok := strings.CutSuffix(nameWithoutExt, ")"); ok && number != "" &&
		number[len(number)-1] >= '0' && number[len(number)-1] <= '9' &&
		numericSuffixRegex.MatchString(nameWithoutExt) {
		return 1 // Penalty
	}

	// Check for copy indicators: " - Copy", " Copy", " - copy", " copy"
	if strings.HasSuffix(nameWithoutExt, "opy") && copyIndicatorRegex.MatchString(nameWithoutExt) {
		return 1 // Penalty
	}

	return 0 // Clean
}

// calculateCharDensity measures "messiness" of a filename.
// Higher values indicate messier filenames with excessive special characters.
func calculateCharDensity(filename string) int {
	density := 0

	// Count consecutive underscores (__)
	if strings.Contains(filename, "__") {
		density += strings.Count(filename, "__")
	}

	// Note: We intentionally do NOT penalize dots, as many valid game titles
	// use periods in abbreviations (e.g., "S.T.A.L.K.E.R.", "B.O.B.", "R.C. Pro-AM")

	// Check for mixed separators (has both - and _)
	hasDash := strings.Contains(filename, "-")
	hasUnderscore := strings.Contains(filename, "_")
	if hasDash && hasUnderscore {
		density += 2 // Penalty for inconsistent naming
	}

	return density
}

// selectByQualityScore selects the best result using tie-breaker quality heuristics.
// This replaces simple alphabetical sorting with intelligent quality-based selection.
func selectByQualityScore(results []database.SearchResultWithCursor) database.SearchResultWithCursor {
	if len(results) == 0 {
		return database.SearchResultWithCursor{}
	}

	best := results[0]
	bestScore := CalculateTiebreakerScore(&best)

	for i := range results[1:] {
		result := &results[i+1]
		score := CalculateTiebreakerScore(result)
		if score.Compare(bestScore) < 0 {
			best = *result
			bestScore = score
		}
	}

	return best
}

// CalculateTagMatchConfidence calculates a confidence score based on how well
// a result's tags match the requested tag filters.
// Only tag types present on the result are evaluated — missing tag types are
// skipped (neutral), not penalized. Each conflict carries a 0.2 penalty.
// Returns a value between 0.0 and 1.0, where:
// - 1.0 = all applicable filters match, or no applicable filters
// - 0.65 = result has no tags at all (moderate confidence)
// - <0.5 = tag conflicts exist
func CalculateTagMatchConfidence(result *database.SearchResultWithCursor, tagFilters []zapscript.TagFilter) float64 {
	// No tag requirements = perfect match
	if len(tagFilters) == 0 {
		return 1.0
	}

	// Build a lookup of the result's tags as type -> set of values.
	resultTags := tagValueSets(result)

	// If result has no tags at all, give moderate confidence (0.65)
	// This handles database entries with incomplete tag information
	if len(resultTags) == 0 {
		return 0.65
	}

	matched := 0
	conflicts := 0

	// Group filters by operator
	andFilters, notFilters, orFilters := database.GroupTagFiltersByOperator(tagFilters)

	// Check AND filters — only count filters where the tag type exists
	// on the result. Missing metadata is not a conflict.
	applicableAndFilters := 0
	for _, requiredTag := range andFilters {
		values, exists := resultTags[requiredTag.Type]
		if !exists {
			// Tag type not present — can't evaluate, skip.
			continue
		}
		applicableAndFilters++
		if _, ok := values[requiredTag.Value]; ok {
			matched++
		} else {
			conflicts++
		}
	}

	// Check NOT filters
	for _, excludedTag := range notFilters {
		values, exists := resultTags[excludedTag.Type]
		if _, has := values[excludedTag.Value]; exists && has {
			// Has a tag that should be excluded - major penalty
			conflicts += 2
		} else {
			// Correctly doesn't have the excluded tag
			matched++
		}
	}

	// Check OR filters: each tag type's group needs at least one match
	orGroups := database.GroupORFiltersByType(orFilters)
	for _, group := range orGroups {
		if matchesAnyTag(resultTags, group) {
			matched++
		} else {
			conflicts++
		}
	}

	// Each OR group counts as one requirement
	totalFilters := applicableAndFilters + len(notFilters) + len(orGroups)

	if totalFilters == 0 {
		return 1.0
	}

	// Calculate confidence: matched ratio minus conflict penalty
	matchRatio := float64(matched) / float64(totalFilters)
	conflictPenalty := float64(conflicts) * 0.2

	confidence := matchRatio - conflictPenalty
	if confidence < 0.0 {
		confidence = 0.0
	}
	if confidence > 1.0 {
		confidence = 1.0
	}

	return confidence
}

// FilterByFileTypePriority scores results by launcher extension priority.
// For each result, finds the position of its file extension in the launcher's Extensions array.
// Lower position = higher priority (earlier in array = preferred file type).
// Returns only results with the best (lowest) score.
//
// Example: Launcher.Extensions = [".mgl", ".vhd", ".img"]
//   - result1.Path = "game.mgl" → score = 0 (best)
//   - result2.Path = "game.vhd" → score = 1
//   - Returns: [result1]
//
// When multiple launchers exist for a system, each result is scored against ALL launchers
// and the best score across any launcher is used.
func FilterByFileTypePriority(
	results []database.SearchResultWithCursor,
	launchers []platforms.Launcher,
) []database.SearchResultWithCursor {
	if len(launchers) == 0 {
		return results
	}

	type scoredResult struct {
		result database.SearchResultWithCursor
		score  int
	}

	scored := make([]scoredResult, 0, len(results))
	for i := range results {
		result := &results[i]
		ext := strings.ToLower(filepath.Ext(result.Path))
		bestScore := 999999 // Default: no launcher match

		// Find best score across all launchers for this system
		for i := range launchers {
			for j, launcherExt := range launchers[i].Extensions {
				if strings.EqualFold(launcherExt, ext) {
					if j < bestScore {
						bestScore = j
					}
					break
				}
			}
		}

		scored = append(scored, scoredResult{result: *result, score: bestScore})
	}

	// Find minimum score
	minScore := 999999
	for i := range scored {
		if scored[i].score < minScore {
			minScore = scored[i].score
		}
	}

	// Return all results with minimum score
	var best []database.SearchResultWithCursor
	for i := range scored {
		if scored[i].score == minScore {
			best = append(best, scored[i].result)
		}
	}

	return best
}
