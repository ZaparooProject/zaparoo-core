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

package launchbox

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/stretchr/testify/require"
)

// slug is a title's slug as the indexer makes it from a filename.
func slug(mediaType slugs.MediaType, title string) string {
	return slugs.Slugify(mediaType, filetitle.Parse(title, false, mediaType))
}

// member is one file of a test archive.
type zipMember struct {
	name string
	body string
}

// buildZip makes an archive of members, in order.
func buildZip(t testing.TB, members ...zipMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, m := range members {
		w, err := zw.Create(m.name)
		require.NoError(t, err)
		_, err = w.Write([]byte(m.body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func openZip(t testing.TB, data []byte) *zip.Reader {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	return zr
}

const (
	gameSMB = `<Game>
    <Name>Super Mario Bros.</Name>
    <ReleaseDate>1985-09-13T00:00:00-07:00</ReleaseDate>
    <ReleaseYear>1985</ReleaseYear>
    <Overview>A plumber saves a princess.</Overview>
    <MaxPlayers>2</MaxPlayers>
    <ReleaseType>Released</ReleaseType>
    <Cooperative>false</Cooperative>
    <DatabaseID>140</DatabaseID>
    <CommunityRating>4.52</CommunityRating>
    <CommunityRatingCount>120</CommunityRatingCount>
    <Platform>Nintendo Entertainment System</Platform>
    <WikipediaURL>https://en.wikipedia.org/wiki/Super_Mario_Bros.</WikipediaURL>
    <ESRB>E - Everyone</ESRB>
    <Genres>Platform; Action</Genres>
    <Developer>Nintendo</Developer>
    <Publisher>Nintendo</Publisher>
  </Game>`
	gameTetrisA = `<Game>
    <Name>Tetris</Name>
    <DatabaseID>2</DatabaseID>
    <Platform>Nintendo Entertainment System</Platform>
  </Game>`
	gameTetrisB = `<Game>
    <Name>Tetris</Name>
    <DatabaseID>3</DatabaseID>
    <Platform>Nintendo Entertainment System</Platform>
  </Game>`
	gameMegaMan = `<Game>
    <Name>Mega Man</Name>
    <DatabaseID>60</DatabaseID>
    <Platform>Nintendo Entertainment System</Platform>
    <Genres>Platform</Genres>
    <SteamAppId>0</SteamAppId>
  </Game>`
	gameSF2 = `<Game>
    <Name>Street Fighter II: The World Warrior</Name>
    <DatabaseID>50</DatabaseID>
    <Platform>Arcade</Platform>
    <Genres>Fighting</Genres>
    <Developer>Capcom</Developer>
  </Game>`
	gameOtherPlatform = `<Game>
    <Name>Super Mario Bros.</Name>
    <DatabaseID>900</DatabaseID>
    <Platform>Nintendo Game Boy</Platform>
  </Game>`
	altRockman = `<GameAlternateName>
    <AlternateName>Rockman</AlternateName>
    <DatabaseID>60</DatabaseID>
    <Region>Japan</Region>
  </GameAlternateName>`
	imageSMBUS = `<GameImage>
    <DatabaseID>140</DatabaseID>
    <FileName>aaaa-1111.png</FileName>
    <Type>Box - Front</Type>
    <Region>North America</Region>
    <CRC32>1111</CRC32>
  </GameImage>`
	imageSMBJP = `<GameImage>
    <DatabaseID>140</DatabaseID>
    <FileName>bbbb-2222.png</FileName>
    <Type>Box - Front</Type>
    <Region>Japan</Region>
    <CRC32>2222</CRC32>
  </GameImage>`
	imageSMBEvil = `<GameImage>
    <DatabaseID>140</DatabaseID>
    <FileName>../evil.png</FileName>
    <Type>Clear Logo</Type>
    <CRC32>3333</CRC32>
  </GameImage>`
	imageMegaManJP = `<GameImage>
    <DatabaseID>60</DatabaseID>
    <FileName>cccc-4444.png</FileName>
    <Type>Box - Front - Reconstructed</Type>
    <Region>Japan</Region>
    <CRC32>4444</CRC32>
  </GameImage>`
	imageOther = `<GameImage>
    <DatabaseID>900</DatabaseID>
    <FileName>dddd-5555.png</FileName>
    <Type>Box - Front</Type>
  </GameImage>`
)

func metadataXML(parts ...string) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" standalone=\"yes\"?>\n<LaunchBox>\n")
	for _, p := range parts {
		b.WriteString("  " + p + "\n")
	}
	b.WriteString("</LaunchBox>\n")
	return b.String()
}

// orderedMetadata is Metadata.xml in its usual order: games, then
// alternate names, then images.
func orderedMetadata() string {
	return metadataXML(
		gameSMB, gameTetrisA, gameTetrisB, gameMegaMan, gameSF2, gameOtherPlatform,
		altRockman,
		imageSMBUS, imageSMBJP, imageSMBEvil, imageMegaManJP, imageOther,
	)
}

// disorderedMetadata lists the same records out of order.
func disorderedMetadata() string {
	return metadataXML(
		imageSMBJP, altRockman, imageMegaManJP, gameSMB, imageSMBUS, gameTetrisA,
		gameMegaMan, imageSMBEvil, gameTetrisB, gameSF2, imageOther, gameOtherPlatform,
	)
}

const filesXML = `<?xml version="1.0" standalone="yes"?>
<Files>
  <File>
    <Platform>Arcade</Platform>
    <FileName>sf2</FileName>
    <GameName>Street Fighter II: The World Warrior (World 910522)</GameName>
  </File>
  <File>
    <Platform>Arcade</Platform>
    <FileName>unknown</FileName>
    <GameName>Not A Listed Game</GameName>
  </File>
</Files>
`

const mameXML = `<?xml version="1.0" standalone="yes"?>
<Mame>
  <ControllerSupport>
    <ControllerName>8-Way Joystick</ControllerName>
    <FileName>sf2</FileName>
  </ControllerSupport>
  <MameFile>
    <FileName>sf2</FileName>
    <Name>Street Fighter II: The World Warrior (World 910522)</Name>
    <Status>Good</Status>
    <Developer>Capcom</Developer>
    <Publisher>Capcom</Publisher>
    <Year>1991</Year>
    <CloneOf></CloneOf>
    <IsBootleg>false</IsBootleg>
    <IsHack>false</IsHack>
    <IsMature>false</IsMature>
    <Genre>Fighter / Versus</Genre>
    <PlayMode>2P sim</PlayMode>
    <Language>English</Language>
    <Series>Street Fighter</Series>
  </MameFile>
  <ControllerSupport>
    <ControllerName>Generic Mouse</ControllerName>
    <FileName>sf2</FileName>
  </ControllerSupport>
</Mame>
`

// sampleArchive is a complete archive in the usual order.
func sampleArchive(t testing.TB) []byte {
	t.Helper()
	return buildZip(t,
		zipMember{name: metadataFile, body: orderedMetadata()},
		zipMember{name: filesFile, body: filesXML},
		zipMember{name: mameFile, body: mameXML},
	)
}
