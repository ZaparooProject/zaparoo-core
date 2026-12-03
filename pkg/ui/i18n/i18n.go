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

// Package i18n translates the text Core draws on screen itself: the TUI, the
// on-device widgets and host-rendered UI events. API output is never
// translated here; clients translate it from its keys.
//
// Two kinds of entry share one catalog per language. Interface text uses its
// English source as the message ID, gettext style, so English needs no
// catalog. UI event keys (see pkg/api/models/ui_keys.go) are dotted
// snake_case keys whose English text the caller supplies.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"sync/atomic"

	"github.com/rs/zerolog/log"
	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
)

//go:embed catalogs/*.json
var catalogFS embed.FS

// Option is a language a user can pick.
type Option struct {
	// Tag is the value stored in the TUI config's language key.
	Tag string
	// Name is the language's own name for itself.
	Name string
}

// English is the default language and needs no catalog.
const English = "en"

// Options lists the selectable languages, English first. Each tag other than
// English has a catalog at catalogs/<tag>.json.
var Options = []Option{
	{Tag: English, Name: "English"},
	{Tag: "de", Name: "Deutsch"},
	{Tag: "es", Name: "Español"},
	{Tag: "fr", Name: "Français"},
	{Tag: "nl", Name: "Nederlands"},
	{Tag: "ja", Name: "日本語"}, //nolint:gosmopolitan // a language's own name
	{Tag: "ko", Name: "한국어"},
	{Tag: "zh-Hans", Name: "简体中文"}, //nolint:gosmopolitan // a language's own name
}

// message is one catalog entry: a single translation, or plural forms keyed
// by CLDR category ("zero", "one", "two", "few", "many", "other").
type message struct {
	forms map[string]string
	text  string
}

func (m *message) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &m.text); err == nil {
		return nil
	}
	if err := json.Unmarshal(data, &m.forms); err != nil {
		return fmt.Errorf("catalog entry is neither a string nor plural forms: %w", err)
	}
	return nil
}

// Localizer translates into one language.
type Localizer struct {
	messages map[string]message
	tag      language.Tag
}

var (
	current atomic.Pointer[Localizer]
	english = &Localizer{tag: language.English}
)

// active returns the Localizer of the current language, English until
// SetLanguage picks another.
func active() *Localizer {
	if localizer := current.Load(); localizer != nil {
		return localizer
	}
	return english
}

var matcher = func() language.Matcher {
	tags := make([]language.Tag, 0, len(Options))
	for _, option := range Options {
		tags = append(tags, language.MustParse(option.Tag))
	}
	return language.NewMatcher(tags)
}()

// Match returns the selectable language closest to a BCP 47 tag such as
// "de-DE" or "zh-CN", or English for an empty or unknown tag.
func Match(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return English
	}
	parsed, err := language.Parse(tag)
	if err != nil {
		return English
	}
	_, index, confidence := matcher.Match(parsed)
	if confidence == language.No {
		return English
	}
	return Options[index].Tag
}

// Load returns a Localizer for the selectable language closest to tag.
func Load(tag string) (*Localizer, error) {
	resolved := Match(tag)
	localizer := &Localizer{tag: language.MustParse(resolved)}
	if resolved == English {
		return localizer, nil
	}
	data, err := catalogFS.ReadFile(path.Join("catalogs", resolved+".json"))
	if err != nil {
		return nil, fmt.Errorf("read %s catalog: %w", resolved, err)
	}
	if err := json.Unmarshal(data, &localizer.messages); err != nil {
		return nil, fmt.Errorf("parse %s catalog: %w", resolved, err)
	}
	return localizer, nil
}

// LoadOrEnglish is Load that logs a catalog failure and returns English.
func LoadOrEnglish(tag string) *Localizer {
	localizer, err := Load(tag)
	if err != nil {
		log.Error().Err(err).Str("language", tag).Msg("failed to load language, using English")
		return english
	}
	return localizer
}

// SetLanguage makes tag the language of the package-level functions. A
// catalog that fails to load leaves English in place.
func SetLanguage(tag string) {
	localizer, err := Load(tag)
	if err != nil {
		log.Error().Err(err).Str("language", tag).Msg("failed to load language, using English")
		localizer = english
	}
	current.Store(localizer)
}

// Language returns the tag of the current language.
func Language() string {
	return active().Language()
}

// T translates English interface text.
func T(msgid string) string { return active().T(msgid) }

// Tf translates an English format string, then formats it. Translations may
// reorder arguments with explicit indexes such as %[2]s.
func Tf(format string, args ...any) string { return active().Tf(format, args...) }

// Tn picks the plural form of English text for n, translates it and formats
// it with args.
func Tn(singular, pluralText string, n int, args ...any) string {
	return active().Tn(singular, pluralText, n, args...)
}

// Key translates a UI event key, filling {name} placeholders from params.
// fallback is the English text and is returned when there is no translation.
func Key(key string, params map[string]string, fallback string) string {
	return active().Key(key, params, fallback)
}

// Language returns the tag of this Localizer's language.
func (l *Localizer) Language() string {
	return l.tag.String()
}

// T translates English interface text.
func (l *Localizer) T(msgid string) string {
	if entry, ok := l.messages[msgid]; ok && entry.text != "" {
		return entry.text
	}
	return msgid
}

// Tf translates an English format string, then formats it.
func (l *Localizer) Tf(format string, args ...any) string {
	return fmt.Sprintf(l.T(format), args...)
}

// Tn picks the plural form for n, translates it and formats it with args.
func (l *Localizer) Tn(singular, pluralText string, n int, args ...any) string {
	format := pluralText
	if n == 1 {
		format = singular
	}
	if entry, ok := l.messages[singular]; ok && len(entry.forms) > 0 {
		if form, found := entry.forms[pluralCategory(l.tag, n)]; found && form != "" {
			format = form
		} else if other, found := entry.forms["other"]; found && other != "" {
			format = other
		}
	}
	return fmt.Sprintf(format, args...)
}

// Key translates a UI event key, filling {name} placeholders from params.
func (l *Localizer) Key(key string, params map[string]string, fallback string) string {
	entry, ok := l.messages[key]
	if key == "" || !ok || entry.text == "" {
		return fallback
	}
	if len(params) == 0 {
		return entry.text
	}
	// One pass, so a parameter value that contains "{name}" is left as is.
	pairs := make([]string, 0, len(params)*2)
	for name, value := range params {
		pairs = append(pairs, "{"+name+"}", value)
	}
	return strings.NewReplacer(pairs...).Replace(entry.text)
}

func pluralCategory(tag language.Tag, n int) string {
	if n < 0 {
		n = -n
	}
	switch plural.Cardinal.MatchPlural(tag, n, 0, 0, 0, 0) {
	case plural.Zero:
		return "zero"
	case plural.One:
		return "one"
	case plural.Two:
		return "two"
	case plural.Few:
		return "few"
	case plural.Many:
		return "many"
	default:
		return "other"
	}
}
