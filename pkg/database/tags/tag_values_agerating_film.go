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

// filmRatingCountry lists the film and TV ratings one country uses, under the
// board they are filed as. A country with a well-known board uses its name;
// any other uses its ISO code. levels is "level=Name|Name ; level=Name": each
// level with every spelling sources write for it, matched without case.
type filmRatingCountry struct {
	board  string
	levels string
}

// filmRatingCountries is built from Jellyfin's per-country rating lists,
// with each distinct rating kept apart where Jellyfin groups ratings of the
// same age. Not mapped: Jellyfin's TV-only and pre-1970 ratings that
// no current source writes (US Approved, TV-X, TV-AO; Australian 7+, 16+,
// 18+; New Zealand GY, GA, MA; Japanese A-D and Z, which are CERO's game
// ratings), and "exempt" and "not rated" anywhere.
var filmRatingCountries = sync.OnceValue(func() map[string][]filmRatingCountry {
	return map[string][]filmRatingCountry{
		"us": {
			{board: "mpa", levels: "g=G ; pg=PG ; pg-13=PG-13 ; r=R ; nc-17=NC-17"},
			{board: "ustv", levels: "y=TV-Y ; y7=TV-Y7 ; y7-fv=TV-Y7-FV|TV-Y7FV ; g=TV-G ; pg=TV-PG ; " +
				"14=TV-14 ; ma=TV-MA"},
		},
		"gb": {{board: "bbfc", levels: "u=U ; pg=PG ; 12a=12A|12PG ; 12=12 ; 15=15 ; 18=18 ; r18=R18"}},
		"de": {{board: "fsk", levels: fskLevels("0", "6", "12", "16", "18")}},
		"au": {{board: "acb", levels: "g=G ; pg=PG ; m=M ; ma15plus=MA15+|MA 15+|MA ; " +
			"r18plus=R18+|R 18+|R ; x18plus=X18+|X 18+|X18|X 18|X ; rc=RC"}},
		"br": {{board: "classind", levels: "l=L|AL|Livre ; 10=10|A10 ; 12=12|A12 ; 14=14|A14 ; " +
			"16=16|A16 ; 18=18|A18"}},
		"kr": {{board: "kmrb", levels: "a=ALL ; 12=12 ; 15=15 ; 18=18|19 ; restricted=Restricted Screening"}},
		"ph": {{board: "mtrcb", levels: "g=G ; pg=PG ; r-13=R-13 ; r-16=R-16 ; r-18=R-18 ; x=X"}},
		"sg": {{board: "mda", levels: "g=G ; pg=PG ; pg-13=PG13|PG-13 ; nc-16=NC16|NC-16 ; " +
			"m-18=M18|M-18 ; r21=R21|R-21"}},
		"ar": {{board: "incaa", levels: "atp=ATP|Apta para todo público ; 13=13|+13|SAM 13|SAM13 ; " +
			"16=16|+16|SAM 16|SAM16 ; 18=18|+18|SAM 18|SAM18 ; c=C|+18 C|SAM 18 C|SAM 18C|SAM18C"}},
		"za": {{board: "fpb", levels: "a=A ; pg=PG ; 7-9pg=7-9PG ; 10-12pg=10-12PG ; 13=13 ; 16=16 ; " +
			"18=18 ; x18=X18 ; xx=XX"}},
		"pt": {{board: "igac", levels: "all=Públicos|Para todos os públicos ; 3=M/3 ; 6=M/6 ; " +
			"12=M/12 ; 14=M/14 ; 16=M/16 ; 18=M/18 ; p=P"}},
		"be": {{board: "be", levels: "al=AL|KT|TOUS|ALL ; 6=6|MG6 ; 9=9 ; 12=12 ; knt=KNT|ENA ; " +
			"14=14 ; 16=16 ; 18=18"}},
		"bg": {{board: "bg", levels: "a=A ; b=B ; c=C ; d=D ; x=X"}},
		"ca": {{board: "ca", levels: "g=G ; pg=PG ; 14a=14A ; 18a=18A ; r=R ; a=A ; e=E ; c=C ; c8=C8 ; " +
			"13=13+ ; 14=14+ ; 16=16+ ; 18=18+"}},
		"cl": {{board: "cl", levels: "te=TE ; te7=TE+7|TE 7 ; 14=14 ; 18=18 ; 18v=18V ; 18s=18S"}},
		"co": {{board: "co", levels: "t=T ; 7=7 ; 12=12 ; 15=15 ; 18=18 ; x=X ; prohibited=Prohibited"}},
		"cz": {{board: "cz", levels: "u=U ; 12=12|12+ ; 15=15|15+ ; 18=18|18+"}},
		"dk": {{board: "dk", levels: "a=A ; f=F ; 7=7 ; 11=11 ; 12=12 ; 15=15 ; 16=16"}},
		"es": {{board: "es", levels: "a=A|APTA|TP|0+|A/fig ; ai=Ai|A/i|ERI|A/i/fig ; " +
			"7=7|7+|7i|7/i|7/fig|7/i/fig ; 12=12|12+|12/fig ; 16=16|16+|16/fig ; 18=18|18+|18/fig ; x=X"}},
		"fi": {{board: "fi", levels: "s=S|T ; 7=7|K7|K-7 ; 12=12|K12|K-12 ; 16=16|K16|K-16 ; " +
			"18=18|K18|K-18 ; kk=KK"}},
		"fr": {{board: "fr", levels: "u=U|TP|Tous Publics ; " + frLevels("10", "12", "16", "18")}},
		"gr": {{board: "gr", levels: "k=K ; 12=K12|K-12|12 ; 13=K13|K-13|13 ; 15=K15|K-15|15 ; " +
			"17=K17|K-17|17 ; 18=K18|K-18|18"}},
		"hu": {{board: "hu", levels: "kn=KN ; 6=6 ; 12=12 ; 16=16 ; 18=18 ; x=X"}},
		"id": {{board: "id", levels: "su=SU|Semua Umur ; 13=13+ ; 17=17+ ; 21=21+ ; p=P|P2+ ; " +
			"a=A|A7+ ; r=R|R13+ ; d=D|D18+"}},
		"ie": {{board: "ie", levels: "g=G ; pg=PG ; 12a=12A|12PG ; 12=12 ; 15a=15A|15PG ; 15=15 ; " +
			"16=16 ; 18=18"}},
		"in": {{board: "in", levels: "u=U ; ua=UA|U/A ; ua7=U/A 7+|UA 7+|UA7+ ; ua13=U/A 13+|UA 13+|UA13+ ; " +
			"ua16=U/A 16+|UA 16+|UA16+ ; a=A ; s=S"}},
		"it": {{board: "it", levels: "t=T|PT|Per tutti ; " + itLevels("6", "10", "12", "14", "18")}},
		"jp": {{board: "jp", levels: "g=G ; pg12=PG12|PG-12 ; r15=R15+|R15|R-15 ; r18=R18+|R18|R-18"}},
		"kz": {{board: "kz", levels: "k=K ; ba=БА ; b14=Б14 ; e16=E16|Е16 ; e18=E18|Е18|HA"}},
		"lt": {{board: "lt", levels: "v=V ; n7=N-7|N7 ; n13=N-13|N13 ; n16=N-16|N16 ; n18=N-18|N18"}},
		"mx": {{board: "mx", levels: "aa=AA ; a=A ; b=B ; b15=B-15|B15 ; c=C ; d=D"}},
		"nl": {{board: "nl", levels: "al=AL ; 6=6|MG6 ; 9=9 ; 12=12 ; 14=14 ; 16=16 ; 18=18"}},
		"no": {{board: "no", levels: "a=A ; " + noLevels("6", "7", "9", "11", "12", "15", "18")}},
		"nz": {{board: "nz", levels: "g=G ; pg=PG ; m=M ; r13=R13 ; r15=R15 ; r16=R16 ; r18=R18 ; " +
			"rp13=RP13 ; rp16=RP16 ; rp18=RP18 ; r=R"}},
		"pl": {{board: "pl", levels: "al=AL|b.o. ; 7=7|od 7 lat ; 12=12|od 12 lat ; 16=16|od 16 lat ; " +
			"18=18|od 18 lat"}},
		"ro": {{board: "ro", levels: "ag=AG ; ap=AP ; ap12=AP-12|AP12|12 ; n15=N-15|N15|15 ; " +
			"im18=IM-18|IM18|18 ; im18xxx=IM-18-XXX ; ic=IC"}},
		"ru": {{board: "ru", levels: "0=0+ ; 6=6+ ; 12=12+ ; 16=16+ ; 18=18+"}},
		"se": {{board: "se", levels: "btl=Btl|Barntillåten|Alla|0+ ; 7=7|7+|Från 7 år ; " +
			"11=11|11+|Från 11 år ; 15=15|15+|Från 15 år ; 18=18|18+|Bfj|Barnförbjuden"}},
		"sk": {{board: "sk", levels: "u=U ; 7=7 ; 12=12 ; 15=15 ; 18=18"}},
		"th": {{board: "th", levels: "p=P ; g=G ; 13=13 ; 15=15 ; 18=18|18+ ; 20=20 ; banned=Banned"}},
		"tr": {{board: "tr", levels: "genel=Genel İzleyici Kitlesi|Genel Izleyici Kitlesi ; 6a=6A ; 6=6+ ; " +
			"10a=10A ; 10=10+ ; 13a=13A ; 13=13+ ; 16=16+ ; 18=18+"}},
		//nolint:gosmopolitan // Taiwan's rating names as servers write them
		"tw": {{board: "tw", levels: "0=0+|普遍級|普 ; 6=6+|保護級|護 ; 12=12+|輔12級|輔導12歲級|輔導級 ; " +
			"15=15+|輔15級|輔導15歲級 ; 18=18+|限制級|限"}},
		"ua": {{board: "ua", levels: "0=0+ ; 12=12+ ; 16=16+ ; 18=18+"}},
	}
})

func fskLevels(ages ...string) string {
	parts := make([]string, 0, len(ages))
	for _, a := range ages {
		parts = append(parts, a+"="+a+"|FSK "+a+"|FSK-"+a+"|FSK"+a+"|ab "+a)
	}
	return strings.Join(parts, " ; ")
}

func frLevels(ages ...string) string {
	parts := make([]string, 0, len(ages))
	for _, a := range ages {
		parts = append(parts, a+"="+a+"|-"+a+"|–"+a+"|Interdit aux moins de "+a+" ans")
	}
	return strings.Join(parts, " ; ")
}

func itLevels(ages ...string) string {
	parts := make([]string, 0, len(ages))
	for _, a := range ages {
		parts = append(parts, a+"="+a+"+|VM"+a+"|VM "+a+"|VM-"+a+"|Vietato ai minori di "+a+" anni")
	}
	return strings.Join(parts, " ; ")
}

func noLevels(ages ...string) string {
	parts := make([]string, 0, len(ages))
	for _, a := range ages {
		parts = append(parts, a+"="+a+"|"+a+" år")
	}
	return strings.Join(parts, " ; ")
}

// filmRatingKey folds a rating's spelling for matching: lower case, single
// spaces.
func filmRatingKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// filmRatingTables holds each country's folded rating spellings, mapped to
// their board:level values (a country's boards are tried in order), and every
// board:level value.
type filmRatingTables struct {
	index  map[string]map[string]TagValue
	values []TagValue
}

// filmRatings builds the film rating tables on first use.
var filmRatings = sync.OnceValue(func() filmRatingTables {
	index := make(map[string]map[string]TagValue, len(filmRatingCountries()))
	var values []TagValue
	for country, boards := range filmRatingCountries() {
		names := make(map[string]TagValue)
		for _, b := range boards {
			for _, entry := range strings.Split(b.levels, " ; ") {
				level, spellings, found := strings.Cut(entry, "=")
				if !found {
					panic("tags: malformed film rating entry " + entry)
				}
				value := TagValue(b.board + ":" + level)
				values = append(values, value)
				for _, s := range strings.Split(spellings, "|") {
					names[filmRatingKey(s)] = value
				}
			}
		}
		index[country] = names
	}
	return filmRatingTables{index: index, values: values}
})

// LookupFilmRating resolves one film or TV rating within a country, given by
// ISO code or English name ("us", "Germany"). ok is false for a country or
// rating the table lacks.
func LookupFilmRating(country, rating string) (value TagValue, ok bool) {
	code, found := LookupCountry(country)
	if !found {
		return "", false
	}
	names := filmRatings().index[string(code)]
	key := filmRatingKey(rating)
	if code == "us" {
		key = trimUSTVDescriptors(key)
	}
	value, ok = names[key]
	return value, ok
}

// trimUSTVDescriptors drops a US TV rating's content letters: "tv-14-dlv" is
// tv-14.
func trimUSTVDescriptors(key string) string {
	if !strings.HasPrefix(key, "tv-") {
		return key
	}
	base, rest, found := strings.Cut(strings.TrimPrefix(key, "tv-"), "-")
	if !found || rest == "fv" || strings.Trim(rest, "dlsv") != "" {
		return key
	}
	return "tv-" + base
}

// ParseCertification reads a media server's certification string into
// age ratings. Kodi and its scrapers write "Rated PG-13", "PG-13",
// "TV-MA", "FSK 12", "Germany:12" or "US:PG-13 / DE:12"; Jellyfin writes
// "AU-MA 15+" or "GB-15". A rating with no country is read as US, the
// default certification country of both.
func ParseCertification(raw string) []TagValue {
	var out []TagValue
	for _, part := range strings.Split(raw, " / ") {
		part = strings.TrimSpace(part)
		if lower := strings.ToLower(part); strings.HasPrefix(lower, "rated ") {
			part = strings.TrimSpace(part[len("rated "):])
		}
		if part == "" {
			continue
		}
		country, rating := "us", part
		if c, r, found := strings.Cut(part, ":"); found {
			country, rating = strings.TrimSpace(c), strings.TrimSpace(r)
		} else if strings.HasPrefix(strings.ToLower(part), "fsk") {
			country = "de"
		}
		v, ok := LookupFilmRating(country, rating)
		if !ok && country == "us" {
			v, ok = lookupDashedRating(part)
		}
		if ok && !containsTagValue(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// lookupDashedRating reads a rating led by a two-letter country code and a
// dash, as "AU-M". It is tried only after the whole string fails as a US
// rating, since "PG-13" and "TV-MA" also start with country codes.
func lookupDashedRating(part string) (TagValue, bool) {
	country, rating, found := strings.Cut(part, "-")
	if !found || len(country) != 2 {
		return "", false
	}
	return LookupFilmRating(country, strings.TrimSpace(rating))
}

func containsTagValue(list []TagValue, v TagValue) bool {
	for _, have := range list {
		if have == v {
			return true
		}
	}
	return false
}
