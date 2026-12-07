//go:build linux && !android

package esbase

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScrapers_RegisterGamelistAndMediaFolder(t *testing.T) {
	t.Parallel()

	scrapers := (&Platform{opts: testOptions()}).Scrapers(nil)

	require.Contains(t, scrapers, "gamelist.xml")
	require.Contains(t, scrapers, "media-folder")
	require.Contains(t, scrapers, "libretro-thumbnails")
	require.Contains(t, scrapers, "screenscraper")
	require.Contains(t, scrapers, "hasheous")
	require.Contains(t, scrapers, "gamedatabase")
	require.Contains(t, scrapers, "mame")
	require.Contains(t, scrapers, "arcadedb")
	require.Contains(t, scrapers, "launchbox")
	require.Contains(t, scrapers, "retroachievements")
	require.Contains(t, scrapers, "steamgriddb")
	require.Contains(t, scrapers, "vps")
	require.Contains(t, scrapers, "kodi")
	assert.NotNil(t, scrapers["kodi"].Scrape)
	require.Contains(t, scrapers, "jellyfin")
	assert.NotNil(t, scrapers["jellyfin"].Scrape)
	require.Contains(t, scrapers, "plex")
	assert.NotNil(t, scrapers["plex"].Scrape)
	assert.NotNil(t, scrapers["gamelist.xml"].Scrape)
	assert.NotNil(t, scrapers["media-folder"].Scrape)
	assert.NotNil(t, scrapers["libretro-thumbnails"].Scrape)
	assert.NotNil(t, scrapers["gamedatabase"].Scrape)
	assert.NotNil(t, scrapers["mame"].Scrape)
}
