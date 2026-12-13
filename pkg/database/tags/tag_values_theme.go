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

// themeNode is one theme with the source names that mean it. A node's own
// value is always one of its names; names lists the other spellings.
type themeNode struct {
	value    string
	names    []string
	children []themeNode
}

func th(value string, names ...string) themeNode {
	return themeNode{value: value, names: names}
}

func thc(value string, names []string, children ...themeNode) themeNode {
	return themeNode{value: value, names: names, children: children}
}

// themeTree is the theme vocabulary: what a work is about, apart from how it
// plays (genre) or looks (art). It is two levels deep like genre, and a child
// is always written with its parent. Spellings follow the hand-written rule:
// words run together.
var themeTree = sync.OnceValue(func() []themeNode {
	return []themeNode{
		thc("sports", []string{"Sports", "Sport"},
			th("soccer", "Football (Soccer)"), th("baseball"), th("basketball"),
			th("americanfootball", "Football (American)"), th("hockey", "Ice Hockey"),
			th("volleyball"), th("tennis"), th("golf"), th("cricket"), th("polo"), th("croquet"),
			th("bowling"), th("boxing"), th("wrestling"), th("martialarts", "Kung Fu"),
			th("swimming"), th("diving"), th("scubadiving"), th("surfing"), th("sailing"),
			th("rafting"), th("canoeing"), th("waterskiing"), th("watersports"),
			th("skiing", "Snow Skiing"), th("snowmobiling"), th("iceskating"), th("rollerskating"),
			th("rollerderby"), th("skateboarding"), th("skydiving", "Parachuting"),
			th("hanggliding"), th("climbing", "Mountain Climbing"), th("hunting"), th("fishing"),
			th("horseracing"), th("cycling", "Bicycle Racing", "Bicycling"), th("motocross"),
			th("demolitionderby"),
			th("racing", "Auto Racing", "Car Rally", "Motorcycle Racing", "NASCAR", "Kart Racing"),
			th("olympics", "Olympic Games", "Olympic Competition"),
			th("fitness", "Exercise", "Body Building"),
			th("outdoor", "Outdoor Activities", "Camping"),
		),
		thc("music", nil,
			th("rock"), th("metal", "Heavy Metal"), th("rockandroll", "Rock and Roll", "Rock 'n' Roll"),
			th("pop"), th("synthpop"), th("punk"), th("progressive"), th("blues"), th("jazz"),
			th("soul"), th("rap"), th("reggae"), th("country", "Country and Western"),
			th("electronic", "Electronic Music"), th("dance", "Dancing"), th("singing"), th("musicals", "Musical"),
			th("opera", "Operetta"), th("jukebox"), th("guitar", "Electric Guitars"),
		),
		thc("fantasy", nil,
			th("superheroes", "Superhero"), th("magic"), th("wizards"), th("witchcraft"),
			th("dragons"), th("fairytale", "Fairy Tale", "Fairy Tales"), th("unicorns", "Unicorn"),
			th("mermaids"),
		),
		thc("sciencefiction", []string{"Science Fiction", "Sci-Fi", "SciFi"},
			th("space", "Outer Space"), th("spacefantasy"), th("spaceage"),
			th("aliens", "Martians"), th("robots"), th("timetravel"), th("apocalyptic", "Post-Apocalyptic"),
			th("cyberpunk"), th("steampunk"),
		),
		thc("horror", nil,
			th("supernatural"), th("monsters"), th("zombies"), th("vampires"),
			th("occult", "Black Magic"), th("hauntedhouse", "Haunted House"),
		),
		thc("historical", []string{"History", "Historical Characters"},
			th("medieval"), th("knights"), th("american", "American History"),
			th("rome", "Roman History"), th("egypt", "Egyptology"), th("prehistoric"),
		),
		thc("western", []string{"American West"},
			th("nativeamericans"), th("canada", "Canadian West"), th("prospecting"), th("rodeo"),
		),
		thc("crime", nil,
			th("police", "Law Enforcement", "Cops and Robbers"), th("detective"), th("mobsters"),
			th("noir"),
		),
		th("espionage", "Spies", "Spy"),
		thc("warfare", []string{"War"},
			th("combat"), th("warriors"), th("ninja"),
		),
		thc("vehicles", []string{"Transportation", "Speeding"},
			th("cars"), th("motorcycles"), th("aircraft", "Aviation", "Pilots"),
			th("boats", "Nautical", "Ships", "Riverboat"), th("trains", "Railroad", "Tramways"),
			th("trucks", "Truck Driving"), th("monstertrucks", "Monster Truck Rally"), th("hotrods", "Hot Rod Culture"),
			th("roadtrip", "Road Trip", "Roap Trip"),
		),
		thc("animals", nil,
			th("dinosaurs"), th("wildlife"), th("cats", "Cat", "Feline Mischief"), th("farm", "Cow"),
			th("insects", "Flies"),
		),
		thc("nature", nil,
			th("underwater", "Aquatic"), th("water"), th("beach"), th("weather"), th("flowers"),
			th("mushrooms"), th("gardening"),
			th("farming", "Agriculture", "Rural Living", "Harvesters", "Tractors"),
			th("disasters", "Earthquake"),
		),
		thc("gambling", nil,
			th("cards", "Playing Cards"), th("poker"), th("dice", "Playing Dice"),
			th("slots", "Slotmachine", "Slot Machine"),
		),
		thc("games", nil,
			th("boardgames"), th("cards", "Solitaire"), th("chess"), th("dominoes"),
			th("tictactoe"), th("marbles", "Playing Marbles"), th("darts"), th("billiards"),
			th("arcade"), th("shootinggallery"), th("roleplaying"), th("puzzles"),
		),
		thc("places", []string{"World Places"},
			th("america", "American Places", "Nevada", "Hillbillies"), th("lasvegas"),
			th("hawaii"), th("mexico"), th("italy"), th("travel", "Vacationing"),
			th("worldculture", "Foreign Peoples"), th("landmarks"),
			th("city", "City Skyline", "City Scene", "City Living", "City Buildings"),
		),
		thc("entertainment", nil,
			th("circus", "Clowns"), th("carnival", "Funfair"), th("amusementpark"),
			th("rollercoasters"), th("waterparks", "Aquatic Parks"), th("showbusiness"),
			th("gameshow"), th("stunts"), th("pageants", "Pageantry"),
			th("fashion", "Fashion Show", "Glamour", "Modeling"), th("drivein", "Drive-In"),
			th("parades", "Majorettes"),
		),
		thc("holidays", []string{"Holiday"},
			th("christmas", "Caroling"), th("halloween"), th("oktoberfest"),
			th("celebration", "Festivities", "Party"),
		),
		thc("mythology", nil,
			th("norse", "Norse Mythology"), th("roman", "Roman Mythology"), th("legends", "Myth and Legend"),
			th("mysticism"),
			th("astrology"), th("fortunetelling"),
		),
		thc("exploration", []string{"Adventure"},
			th("pirates"), th("treasure"), th("jungle"), th("safari"),
		),
		thc("nightlife", nil,
			th("drinking", "Alcohol"), th("beer"), th("nightclubs"),
		),
		th("food"),
		thc("business", nil,
			th("money", "Affluence", "Meme Coin", "High Society"), th("stockmarket"),
			th("mining"), th("shopping"),
		),
		thc("kids", nil,
			th("nurseryrhymes", "Nursery Rhyme"), th("puppets"), th("games", "Children's Games"),
		),
		thc("comedy", nil, th("parody")),
		thc("thriller", nil, th("conspiracy")),
		thc("nonfiction", []string{"Non-fiction"},
			th("science", "Physics"), th("space", "Space Exploration", "Astronauts"),
			th("technology"),
		),
		th("action"),
		th("women"),
		thc("arts", nil, th("painting"), th("graffiti")),
		thc("emergency", nil, th("firefighting", "Fire Fighting"), th("rescue")),
		thc("school", nil, th("college", "College Life")),
		th("survival"),
		th("mystery"),
		th("romance"),
		th("erotic", "Adult", "Adults", "Erotica"),
		th("stealth"),
		th("drama"),
		th("sandbox"),
		th("openworld", "Open World"),
	}
})

// themeValues lists every theme value, each parent before its children.
var themeValues = sync.OnceValue(func() []TagValue {
	var out []TagValue
	for _, n := range themeTree() {
		out = append(out, TagValue(n.value))
		for _, c := range n.children {
			out = append(out, TagValue(n.value+":"+c.value))
		}
	}
	return out
})

// themeNames maps lookupKey(source name) to a theme value. Listed names come
// first and must not collide. Then each value's own name: top-level values,
// then children whose bare name no earlier entry took ("space" is the
// science-fiction child, "cards" the gambling one).
var themeNames = sync.OnceValue(func() map[string]TagValue {
	out := make(map[string]TagValue)
	add := func(name string, v TagValue) {
		if key := lookupKey(name); key != "" {
			if _, taken := out[key]; !taken {
				out[key] = v
			}
		}
	}
	for _, n := range themeTree() {
		for _, name := range n.names {
			add(name, TagValue(n.value))
		}
		for _, c := range n.children {
			for _, name := range c.names {
				add(name, TagValue(n.value+":"+c.value))
			}
		}
	}
	for _, n := range themeTree() {
		add(n.value, TagValue(n.value))
	}
	for _, n := range themeTree() {
		for _, c := range n.children {
			add(c.value, TagValue(n.value+":"+c.value))
		}
	}
	return out
})

// LookupTheme maps a source theme name onto a theme value. The caller writes
// the parent too; see WithThemeParent.
func LookupTheme(raw string) (value TagValue, ok bool) {
	value, ok = themeNames()[lookupKey(raw)]
	return value, ok
}

// WithThemeParent returns a theme value with its parent, parent first. A
// top-level value is returned alone.
func WithThemeParent(value TagValue) []TagValue {
	parent, _, found := strings.Cut(string(value), ":")
	if !found {
		return []TagValue{value}
	}
	return []TagValue{TagValue(parent), value}
}
