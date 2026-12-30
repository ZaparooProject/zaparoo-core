# Scraper Subsystem

The scraper subsystem enriches existing MediaDB records with metadata from external sources. The filesystem scanner owns record creation; scrapers update records that already exist.

Current scraper implementations:

- `gamelist.xml` imports EmulationStation metadata such as developer, publisher, genre, rating, player count, descriptions, artwork paths, videos, manuals, and ScreenScraper game IDs. It also reads `<folder>` entries and `<game>` entries whose path is a directory.
- `media-folder` imports image paths from EmulationStation-style `media/` folders under each system folder. It does not read `gamelist.xml`, download assets, or write non-image metadata. Indexed directories also match artwork named after themselves, whether or not they collapse to a launch target. Directory image properties use stable `(system, path)` identities and each successfully completed system atomically replaces its prior directory snapshot, removing stale folder artwork. A force run (re-scrape) also deletes stale media image properties whose paths match the same local media-folder convention and whose replacement file is no longer found.
- `mister-docs` imports locally installed MiSTer Downloader artwork, screenshots, title screens, manuals, game metadata, and English synopses from `docs/<system>/` directories. It is registered only on MiSTer and never downloads source assets itself.
- `mister-arcade` imports the MiSTer arcade catalog's metadata onto indexed `.mra` rows, keyed by the MAME set name declared inside each descriptor. It is registered on MiSTer and MiSTeX, reads the catalog those platforms already cache and embed, and runs automatically after arcade indexing.
- `libretro-thumbnails` downloads box art, screenshots and title screens from the libretro thumbnail server (`https://thumbnails.libretro.com`, or a mirror set with `[scraper.libretro_thumbnails] base_url`), the source RetroArch uses, for systems with a libretro playlist. A file matches its thumbnail by name, after libretro's rule of replacing ``&*/:`<>?\|`` with `_`: an arcade set archive by the game MAME names it (`dkong.zip` by "Donkey Kong (US set 1)", from `pkg/database/arcadenames`) and then its own name, a ScummVM launch file by ScummVM's title for its game ID (`pkg/database/scummvmnames`) and then its own name, any other file by its own name. Failing that it matches by its indexed title slug, ranked by shared region, then clean No-Intro names over dump flags, pre-release builds and TOSEC dates. Images and each playlist's name index (refreshed weekly) are kept in the image folder (`[media] image_dir`, `images` under Core's data directory by default) as `libretro/<playlist>/<kind>/`, and recorded as `image-boxart`, `image-screenshot` and `image-titleshot` media properties holding a path relative to that folder, `images://libretro/<playlist>/<kind>/<name>.png`, so the folder can be moved by changing the setting. Core never copies or moves images when the setting changes: copy the folder yourself, or let a fill-missing run download what is absent. A PNG dropped into a `<kind>` folder is matched like a downloaded one. Before each download the run checks the image folder's free space and stops, reporting the reason in the scrape status, when less than 500 MB would be left. Older versions kept these files in `libretro-thumbnails/` under the data directory; Core moves that folder into the image folder once on startup when the two share a filesystem, and leaves it in place otherwise. It downloads from a public server, so it never runs automatically after indexing. It is registered on every platform.
- `screenscraper` fetches game metadata, images, videos and manuals from [ScreenScraper](https://www.screenscraper.fr) for every system it covers. It needs developer credentials built into Core. A ScreenScraper account saved with `settings.auth.login` is optional and raises the request limits; see [ScreenScraper Behavior](#screenscraper-behavior). It talks to a public server, so it never runs automatically after indexing. It is registered on every platform.
- `hasheous` looks a file's hashes up on [Hasheous](https://hasheous.org) for its publisher, year, regions, languages and its IDs in other game databases. With the client key built into Core it also reads the game's IGDB data and artwork through the Hasheous IGDB proxy, and finds files their hashes do not link to IGDB by exact title. See [Hasheous Behavior](#hasheous-behavior). It talks to a public server, so it never runs automatically after indexing. It is registered on every platform.
- `gamedatabase` fills in game facts from an embedded copy of [PigSaint's GameDataBase](https://github.com/PigSaint/GameDataBase): genre, players, controls, save and add-on hardware, franchise, ports, compilation contents, release year, developer and publisher. It matches console titles by title slug and arcade sets by MAME set name, never by file hash, needs no network, and runs automatically after indexing. It is registered on every platform.
- `mame` fills in what MAME's own machine list says about arcade sets, from data embedded with the arcade set names: players, controls and button count, vertical screens, the set a clone belongs to and MAME's driver status. It matches set archives and MiSTer `.mra` descriptors by MAME set name only, needs no network, runs automatically after indexing, and is registered on every platform.
- `arcadedb` fetches arcade facts and artwork from [ArcadeDB](https://adb.arcadeitalia.net) by motoschifo: genre, series, players, controls, rating, languages, the history text from [arcade-history.com](https://www.arcade-history.com), and screenshots, title screens, marquees, flyers, cabinet photos and gameplay videos. It matches set archives and MiSTer `.mra` descriptors by MAME set name only. It talks to a public server, so it runs only when asked and is registered on every platform. See [ArcadeDB Behavior](#arcadedb-behavior).
- `launchbox` fetches game facts and artwork from the [LaunchBox Games Database](https://gamesdb.launchbox-app.com): release year, developer, publisher, genre, players, release type, ESRB rating, community rating, description, Steam and Wikipedia links, and box, screenshot, logo, fanart, disc, banner, flyer, marquee, cabinet and poster images. It downloads the whole database as one archive and matches rows by exact title on the system's LaunchBox platform; arcade rows also match by MAME set name. It talks to a public server, so it runs only when asked and is registered on every platform. See [LaunchBox Behavior](#launchbox-behavior).
- `retroachievements` fetches game facts and artwork from [RetroAchievements](https://retroachievements.org) with the user's own web API key: whether the file has an achievement set, with the set's achievement count and points, publisher, developer, genre, release year, and box, title screen and gameplay images. It matches files by the hash RetroAchievements emulators compute, else by exact title on the system. It talks to a public server and needs a saved login, so it runs only when asked and is registered on every platform. See [RetroAchievements Behavior](#retroachievements-behavior).
- `steamgriddb` fetches game artwork from [SteamGridDB](https://www.steamgriddb.com) with the user's own API key: posters, banners, hero backgrounds and logos. It matches rows by Steam app ID, then by a stored SteamGridDB ID, then by exact title on the system. It talks to a public server and needs a saved key, so it runs only when asked and is registered on every platform. See [SteamGridDB Behavior](#steamgriddb-behavior).
- `vps` fetches table facts and art from the [Virtual Pinball Spreadsheet](https://virtualpinballspreadsheet.github.io) for `Pinball` media: year, manufacturer, players, machine type, board, designers and themes, VPS and IPDB IDs, and backglass and playfield images. It downloads the whole database as one file and matches rows by a stored VPS ID, then by the name, manufacturer and year in the file name, then by title, year and developer. It talks to a public server, so it runs only when asked and is registered on every platform. See [VPS Behavior](#vps-behavior).
- `pinup-popper` imports PinUP Popper's own table metadata (year, manufacturer, player count, type, category, theme, notes) and wheel, playfield, backglass and flyer images for `Pinball` media indexed by the PinUP Popper launcher. It is registered only on Windows when a PinUP Popper installation is available, and reads `PUPDatabase.db` and the emulator media folders in place.
- `playnite` imports Playnite's own game metadata (release year, developers, publishers, genres, description) and cover and background images for media indexed by the Playnite launcher, on every system Playnite files games under. It is registered only on Windows when Playnite is installed or its Zaparoo extension is connected, and reads the library through that extension, so Playnite has to be running.
- `jellyfin` imports a Jellyfin server's film, TV and music metadata and artwork for items indexed by the Jellyfin launchers. It is registered wherever those launchers are and runs automatically after an index that read the Jellyfin library. See [Jellyfin Behavior](#jellyfin-behavior).
- `plex` imports a Plex server's film, TV and music metadata and artwork for items indexed by the Plex launchers. It is registered wherever those launchers are and runs automatically after an index that read the Plex library. See [Plex Behavior](#plex-behavior).
- `romm` imports a RomM server's metadata (release year, developers, publishers, genres, players, rating, regions, languages, summary) and cover and screenshot images, for games indexed from that server and for the device's own copies of games the server holds. It is registered on every platform and runs automatically after indexing while a RomM server is configured.

## Code Layout

| Path | Purpose |
|---|---|
| `pkg/database/scraper/` | Shared scrape types (`ScrapeOptions`, `ScrapeUpdate`), sentinel helper, and small channel startup helper |
| `pkg/database/scraper/gamelistxml/` | EmulationStation `gamelist.xml` scraper loop, matcher, mapper, and companion-entry handling |
| `pkg/database/scraper/localmedia/` | EmulationStation `media/` folder image-path importer |
| `pkg/database/scraper/misterdocs/` | MiSTer installed artwork/manual database discovery, parsing, matching, and importing |
| `pkg/database/scraper/libretrothumbs/` | libretro thumbnail server index, name matching, and image downloader |
| `pkg/database/scraper/screenscraper/` | ScreenScraper client, quota pacing, match ladder, field mapping and media downloader |
| `pkg/database/scraper/hasheous/` | Hasheous client, hash lookup, IGDB proxy reads and title search, field mapping and media downloader |
| `pkg/database/scraper/filehash/` | Scrape-time file hashing and the stored `hash-*` properties, shared by downloading scrapers |
| `pkg/database/scraper/mediastore/` | Downloaded media files: naming, reuse, scaling, free-space checks and cleanup, shared by downloading scrapers |
| `pkg/database/scraper/pinuppopper/` | PinUP Popper library metadata and media-folder image importer for Popper-launched tables |
| `pkg/database/scraper/playnitelib/` | Playnite library metadata and image importer for Playnite-launched games |
| `pkg/database/scraper/rommlib/` | RomM server metadata and artwork importer, by ROM ID and by file name |
| `pkg/database/scraper/libraryserver/` | Shared run loop, write builder and artwork downloader for media library servers (Kodi, Jellyfin, Plex) |
| `pkg/database/scraper/kodilib/` | Kodi library film, TV and music metadata and artwork importer, by library ID |
| `pkg/database/scraper/jellyfinlib/` | Jellyfin library film, TV and music metadata and artwork importer, by item ID |
| `pkg/database/scraper/plexlib/` | Plex library film, TV and music metadata and artwork importer, by rating key |
| `pkg/database/scraper/misterarcade/` | MiSTer arcade catalog reader, field mapping, and control-vocabulary normalisation |
| `pkg/database/scraper/launchbox/` | LaunchBox Games Database archive download and streaming reader, title and set-name matching, field mapping and image downloader |
| `pkg/database/scraper/retroachievements/` | RetroAchievements Web API client, stored game lists, rcheevos-compatible file and disc hashing, hash and title matching, field mapping and image downloader |
| `pkg/database/scraper/vps/` | Virtual Pinball Spreadsheet database download and stored copy, ID, file name and title matching, field and theme mapping, image choice and downloader |
| `pkg/database/scraper/steamgriddb/` | SteamGridDB API client, Steam ID, SteamGridDB ID and title matching, image choice and downloader |
| `pkg/database/scraper/mra/` | Shared MiSTer arcade descriptor set-name reader |
| `pkg/database/scraper/gamedatabase/` | GameDataBase tag grammar, vocabulary tables, title and set-name matching, and write mapping |
| `pkg/database/gamedatabase/` | Embedded GameDataBase bundles, one per platform, and their streaming reader |
| `scripts/gamedatabase/` | Generator for the embedded bundles from a pinned upstream commit |
| `pkg/database/scraper/mame/` | MAME machine-list mapping and set-name matching for arcade archives and descriptors |
| `pkg/database/arcadenames/` | Embedded arcade set names and MAME machine details, keyed by set name |
| `scripts/arcadenames/` | Generator for the embedded arcade data from a MAME release's machine list |
| `pkg/platforms/mister/arcade_scraper.go` | MiSTer/MiSTeX catalog and set-name-cache adapters for `mister-arcade` |
| `pkg/platforms/shared/esmedia/` | Shared EmulationStation media-folder path resolver |
| `pkg/platforms/*` | Platform scraper registration through `Platform.Scrapers` |
| `pkg/database/mediadb/sql_scraper.go` | MediaDB scraper read/write helpers, property/blob helpers, and metadata graph queries |
| `pkg/api/methods/media_scrape.go` | JSON-RPC scrape start/status/cancel/resume handlers and scraper listing |
| `pkg/api/methods/media_meta.go` | JSON-RPC metadata graph lookup for media rows |
| `pkg/api/methods/media_image.go` | JSON-RPC image lookup from scraped properties |

## Registration And API Lifecycle

Platforms expose available scrapers with:

```go
Scrapers(*config.Instance) map[string]platforms.Scraper
```

`platforms.Scraper` carries `ID`, `Name`, `SupportedSystemIDs`, optional `CustomOpts`, and a `Scrape` callback. The callback receives context, config, platform, filesystem, database, shared scrape options, custom options, and an update channel.

`media.scrape` looks up the requested `scraperId` from `env.Platform.Scrapers(env.Config)`, rejects the request if media indexing or another scrape is active, creates an app-scoped cancelable context, starts the scraper in the background, tracks it as a MediaDB background operation, and publishes `media.scraping` notifications.

`media.scrape.status` returns the latest in-memory status snapshot plus a fresh scraped-count query. `media.scrape.cancel` durably cancels current and queued scrape work, including jobs waiting for optimization. A persistence failure is returned as an error, not acknowledged as successful cancellation. `media.scrape.resume` resumes the shared scrape pauser. Scraping and indexing are mutually exclusive.

### Ordinary Jobs After Indexing

A request made with `queue` while the media database is busy waits in `mediaWork` (`pkg/api/methods/media_queue.go`) instead of the stored scrape jobs, which the running worker owns and rewrites. The service watcher takes it from there once the write lease is free: one waiting index first, then waiting scrapes, which join the stored jobs ahead of the fill-missing ones. A waiting index makes a running scrape step aside, and a requested scrape does the same to a fill-missing run. Stepping aside ends the worker as a shutdown does, with the job left pending and its run markers kept, so it resumes as the same run. What waits is stored in the user database (`DeviceStateKeyQueuedMediaWork`), not the media database: an index holds that one's write lock, takes its uncommitted writes with it when cancelled, and may replace the file.

A scraper can declare `SupportsFillMissing` and bind `AutoScrapeLaunchers` to selected launcher IDs. PinUP Popper, Playnite, `mister-arcade` and the library-server scrapers (`kodi`, `jellyfin`, `plex`) opt in. A scraper that is not tied to particular launchers sets `AutoScrapeAllLaunchers` instead, so every indexed system it supports queues it; `mister-docs` does, because it only reads packs already on the card and skips a system that has none, `gamedatabase` does, because its data is keyed by title and set name whichever launcher found the file, and `mame` does for the same reason. The remaining scrapers are manual. Both filesystem launchers and custom scanners can supply eligible contributions. Empty, failed, unavailable or unrelated sources do not request a job, and failed/cancelled indexes do not submit their summary.

Index jobs run in each scraper's `AutoScrapeOrder`, lowest first, then by scraper ID. They only fill what is missing, so the order decides which source keeps a single-valued field two of them offer:

| Order | Constant | Scrapers |
|---|---|---|
| 100 | `scraper.AutoOrderDevice` | `mister-arcade`, `pinup-popper`, `playnite`, the Android apps scraper: sources that describe this device's own library |
| 150 | `scraper.AutoOrderLibraryServer` | `romm`, `kodi`, `jellyfin`, `plex`: library servers the user runs, curated by their owner |
| 175 | `scraper.AutoOrderReference` | `mame`: the reference general catalogs copy their arcade hardware facts from |
| 200 | `scraper.AutoOrderCatalog` | `gamedatabase`: a general catalog matched by name or set name |
| 300 | `scraper.AutoOrderDocuments` | `mister-docs`: documents and artwork that also carry some game facts |

On MiSTer that is `mister-arcade`, then `mame`, then `gamedatabase`, then `mister-docs`. The order is read from the registered scrapers each time jobs are queued, never stored with a job, and jobs already waiting are sorted together with new ones: a job left from an earlier index cannot run ahead of a scraper that should precede it. Jobs a user requested keep their order and run before index jobs.

The sequence is **index → existing optimization → ordinary scraping**. Successful indexing persists eligible jobs before its final notification. The existing service recovery watcher starts them after optimization releases its write lease; there is no separate automatic-job worker. All jobs use the same scrape pauser, gameplay throttling, progress notifications and executor.

The config-backed operation record holds one current job and an ordered pending list, bounded to 64 total jobs. Identical pending scopes/policies are deduplicated. A new manual request receives a conflict rather than overwriting pending work. Versioned records carry authoritative status; legacy records are readable and upgraded when resumed. Unknown versions fail closed.

Orderly shutdown drains source execution but retains unfinished jobs and run markers. Restart resumes those options and skips committed row work; `mister-docs` writes no run markers on a run over whole systems and restarts the system it was on, which its batched fill-missing writes make cheap. Advancement is persisted before the previous job's markers are removed. Ordinary source failures allow unrelated pending jobs to continue; persistence failures stop advancement, and database corruption uses existing recovery. A failed final job is not retried indefinitely by the watcher.

Indexing is only a trigger, not a durable parent workflow: use `media.scrape.cancel` after indexing finishes, not `media.generate.cancel`. A crash between successful indexing and queue persistence can require another index or manual request. Once accepted into the queue, a job survives restart.

### Fill-Missing Policy

Index-triggered jobs only fill missing metadata. A property is missing when no row of that type exists—not when its text is empty or its artwork file has disappeared. Existing exclusive tag values remain; additive tags may gain values. Nothing is automatically replaced or deleted.

A few additive types hold value families that state one fact, so a fill-missing write treats each family as one value: `search:tate:*` (which way the screen turns) and `input:buttons:*` (the button count). A row that already holds a value of the family gains no other, and within a batch the first offer wins. Sources disagree on these (GameDataBase and MAME give 1942 opposite rotations), and two values would answer filters for both. The families are listed in `tags.SingleValueFamily`. Manual and force writes do not apply this rule.

These checks and inserts share the existing single/batch scrape transaction. A batch is written with multi-row statements under either policy: a fill-missing batch reads which rows already hold a value for each exclusive tag type once, inserts tag links with `INSERT OR IGNORE` and properties with `ON CONFLICT DO NOTHING`, and stores what the one-target-at-a-time policy stores for the same targets in the same order (the first target to offer a shared title's field wins it). Fill-missing runs reconsider rows carrying a permanent scraper sentinel, so later indexes can fill newly available fields. Per-run markers still skip committed work within a resumed job. Popper orders targets by media path to make shared-title fills deterministic. Manual non-force and force write policies remain unchanged.

### Metadata-Only Runs

`media.scrape` accepts `skipImages` for scrapers that set `SupportsSkipImages`: `gamelist.xml`, `mister-docs`, PinUP Popper, Playnite, `kodi`, `jellyfin` and `plex`. Scrapers that only supply art, or only metadata, reject it, and `scrapers` reports the flag per scraper as `supportsSkipImages`. The flag is stored with the operation and its queued jobs, so a resumed or queued run keeps it.

Art means `property:image-*`, `property:video` and `property:manual`. A metadata-only run builds none of them, so it does not stat art files, and the write path drops any that reach it (`ScrapeWrite.SkipImages`). Tags, descriptions and other metadata properties are written under the usual force or fill-missing policy, and art already stored is never touched: `mister-docs` skips its force cleanup of stale image and manual properties.

A metadata-only write leaves out the scraper sentinel, and the run does not store an unchanged-system fingerprint. A later run without `skipImages`, manual or index-triggered, therefore still reaches those rows and adds their art. Those rows do not count towards `totalScraped`. Without a sentinel, a resumed metadata-only run without `force` writes the rows it already reached again. A forced run skips them through its run marker, except a `mister-docs` run over whole systems, which marks rows only on scoped runs.

### Unchanged Systems

A fill-missing run reconsiders a system only when something it depends on moved. Every scraper that runs after an index (`mister-docs`, `mister-arcade`, `gamedatabase`, `mame`, PinUP Popper, `kodi`, `jellyfin`, `plex` and the Android apps scraper) stores a fingerprint per system in `DBConfig` (`ScrapeFingerprint:<scraper>:<system>`) when they complete it, on a fill-missing or forced run over whole systems. An ordinary run passes over rows the scraper already wrote, so it records nothing: otherwise the next fill-missing run would skip those rows after the source changed. It joins the state of the scraper's source with the system's library revision.

The library revision (`LibraryRevision:<system>` in `DBConfig`, read with `MediaDBI.LibraryRevision`) is a counter the index reconcile bumps, in its own transaction, when it inserted or renamed a title, inserted or changed a media row, flagged media missing, or added or removed a tag link for that system. Indexing a system whose files did not change leaves it where it was. Reading it is one keyed lookup, which matters on SD-card storage where even an index-only count of a large system takes minutes at background priority.

For `mister-docs` the source state is one listing of names per pack folder serving the system: each TSV's size and modification time, plus the count of the other files and a digest of their names. For `mister-arcade` it is a digest of the catalog. For `gamedatabase` it is the upstream commit the embedded data was built from and the bundles that serve the system, which only a new build of Core changes. For `mame` it is the MAME release the embedded data was built from. For PinUP Popper it is Popper's own library as read from its database, plus a listing digest of every emulator's screen folders. For `kodi`, `jellyfin` and `plex` it is a digest of the server's replies for every item of the system. The Android apps scraper has no source state: icons come from the host per package and fill-missing never replaces one already stored, so it compares the library revision alone, and it does not record a system in which the host could not supply an icon, so that system is tried again. An index-triggered run that finds the stored fingerprint unchanged reports the system and moves on without parsing a pack, reading a media row or writing anything.

A manual or force run never consults the fingerprint and always does the full work, then stores a fresh one. That is also the way out when a source changed in a way the fingerprint cannot see, or when another tool removed metadata the scraper had filled. Truncating a system, or the whole database, deletes the fingerprints of the rows it removes, so rebuilt rows are always scraped again.

### Post-Write Work

Title disambiguation reads only media-level tags of the types in `database.ZapScriptTagTypes`, so a write recomputes it only for the titles of targets that carry such a tag. A batch of artwork, title metadata and sentinels recomputes nothing. Each batch logs where its time went (`begin`, `duration` for its statements, `commit`, `change_tracking`, `disambiguation`) with its row counts at debug level, and `scraper.ApplyTargets`, the write loop `mister-docs`, `mister-arcade` and PinUP Popper share, logs how long a system's batches spent waiting on the pauser against writing.

## Scoped Runs

`media.scrape` accepts an optional [scope](./api/methods.md#scope): a media ID, an exact system/file path, or a system-bound directory subtree. Existing `systems` requests retain their behavior.

The handler resolves scope while holding the media-write lease and persists `database.ScrapeScope` with the operation. An item pins its ID, system, and canonical path; a subtree pins its system and lexical directory boundary. Restart recovery validates the stored scope and never substitutes an entire system. These additive fields live in the existing `DBConfig` operation JSON, not a new database table.

`GetScrapeMedia` and `GetScopedScrapeMediaIDs` query only selected media, titles, and sentinel/run markers. `ScrapeOptions.SystemIDs()` makes the normalized scope authoritative. Every scraper that accepts a scope propagates it to its selection queries and restrict force cleanup to selected media and their titles. Shared title updates remain visible on sibling ROMs.

Scoped gamelist matching requires a selected path, a verified container/CD reference, or a Companion `.slug` title reference. It does not use unrestricted slug-only or basename-only fallback, which could make an unrelated source record appear unambiguous after narrowing the index. Container resolution consults full directory context without loading every system row, so selecting one file does not invent a single-game folder.

Scoped progress counts selected media rather than source records. The shared scoped writer validates target identities and deduplicates writes. Source XML/docs files may still require parsing, but selection does not load whole-system media/title lists. Library-wide `totalScraped` status counts are unchanged.

## Run Loop

There is no generic source-record scrape loop. `pkg/database/scraper/run.go` only provides a small helper for wrapping callback/channel startup. The `gamelist.xml` implementation owns its loop in `GamelistXMLScraper.scrapeLoop`.

For each system, the normal loop:

1. Resolves target systems from indexed MediaDB systems and platform launcher paths.
2. Runs ZaparooCompanion processing first. This is a special path; see [ZaparooCompanion Entries](#zaparoocompanion-entries).
3. Loads eligible indexed titles for slug matching (`force=true` loads all titles; otherwise titles without the scraper sentinel are loaded).
4. Loads indexed media rows for the system.
5. With `force=false`, removes media rows that already have sentinel tag `scraper.gamelist.xml:scraped` from path fallback candidates.
6. Loads `gamelist.xml` from each ROM root.
7. Resolves each `<game>` path under its ROM root.
8. Computes the same display-name slug used by the original scraper and prefers that title match.
9. Uses the resolved path to select the concrete Media row for the slug-matched title when possible; otherwise falls back to the first Media row for that title.
10. If slug matching fails, falls back to case-insensitive path matching so otherwise missed records can still scrape.
11. Maps XML fields to media-level tags/properties plus title-level shared tags/properties.
12. Queues the write and writes queued records through `MediaDB.ApplyScrapeResults`, `scraper.WriteBatchSize` at a time, after `scraper.BatchInterval`, or before the run stops for a pause, so a system costs one transaction per batch rather than per record.
13. Writes the scraper sentinel tag to the selected Media row after its metadata inside the same transaction.
14. Emits progress updates and a final done update. A record counts as matched once its batch commits.

The sentinel tag format is `scraper.<id>:scraped`, for example `scraper.gamelist.xml:scraped`. Writing it last is intentional: if a normal record write fails, the transaction rolls back and the missing sentinel leaves that media row eligible for retry.

Force scrapes also persist a run ID and write `scraper-run.<id>:<run-id>` to each media row completed in that operation. If Core restarts mid-force-scrape, resume reuses that run ID and skips rows already marked for the same run while still refreshing older rows that only had the normal sentinel. Run markers are removed after durable completion/advancement or cancellation. Unfinished and failed work retains its markers; a completed job's markers are not cleared before its durable queue position changes.

In the gamelist loop, per-record write failures are non-fatal: when a batch fails, its records are written one at a time, and a record that still fails increments `Skipped` and emits `Err` while the rest are written. A cancelled run still writes the records it queued, as it did when each committed on its own. `media-folder` and the Android apps scraper batch their rows the same way; a `media-folder` force run withdraws art whose file has gone in the same write (`ScrapeWrite.DropStaleArt`), only while the row still stores that exact path. A `gamelist.xml` that exists but cannot be read or parsed (invalid XML, over the size or entry limit) is also non-fatal: it emits `Err` as a `scraper.SourceError` naming the file, the run continues with the system's other roots, and the API layer turns the collected source errors into one inbox warning when the job ends. A `<game>` or `<folder>` entry whose numeric or boolean field does not parse is dropped on its own and counted as `skipped_entries` in the load log line; the rest of the file still imports. The size limit is per platform: platforms reporting `ResourceConstrained`, such as MiSTer, keep a 16 MB limit because every decoded entry is held for the length of the scrape, while other platforms allow 128 MB. A library too large for its device imports through media folders instead. Popper instead treats write failures as fatal so partially committed fill-missing work cannot be reported as successfully completed. Fatal setup/load/database errors end the run with a terminal update unless caused by context cancellation.

## Tags And Properties

The DB supports tags/properties at both media and title scope. Normal `gamelist.xml` scraping writes per-ROM `region`/`lang` tags and shared title metadata.

| Storage | Scope | Current normal `gamelist.xml` use |
|---|---|---|
| `MediaTags` | ROM-level variant metadata | region, lang, scraper sentinel |
| `MediaTitleTags` | Title-level shared metadata | developer, publisher, year, rating, genre, players, arcadeboard, search (franchise), multigame (compilation classification) |
| `MediaTitleProperties` | Title-level shared static content | description, XML game ID, GameDataBase identity and raw compilation member IDs |
| `MediaProperties` | ROM-level static content | artwork paths, video path, manual path for normal `gamelist.xml` entries |

A user can edit a title's name, description and common tags and a file's images by hand (`media.meta.update`). Those values live in UserDB (`MediaUserFields`) and are copied into the same tables, with a `property:user-fields` marker on the title or file listing which fields hold one. Scraper write paths do not look at the marker: a scrape may overwrite a user value, and `database.ReapplyMediaUserFields` puts it back when the run ends, as it does after every index.

Tag exclusivity is controlled by `TagTypes.IsExclusive`. Exclusive types replace existing values for that type; additive types accumulate distinct values. The scraper write path groups tags by type and applies that behavior in `upsertTags`.

### Tag ownership

An additive tag a source stops reporting would otherwise stay forever, so MediaDB records which source wrote each tag link. `ScrapeSources` names the sources; `MediaTagWriters` holds one row per media tag link and source, and `MediaTitleTagWriters` one row per title tag link, source and media row, because several files of one title can each carry the same title tag from the same source. Writer rows cascade away with their link, their media row or their source.

A write that sets `ScrapeWrite.TagSource` and is not fill-missing replaces that source's earlier tags on its media row and title (`applyWithScrapeTagClaims` in `mediadb/scrape_tag_writers.go`). In the same transaction it releases the source's previous claims, applies the write, claims every tag link the write carries, then deletes each previous link that no source claims any more. A media link is only deleted while `Scraped = 1`. Withdrawing a disambiguating tag such as `region` recomputes the title's disambiguation. The `scraper.<id>` sentinel and `scraper-run.<id>` markers are never claimed.

A write can name tag types it did not look at in `KeepMediaTagTypes`; the source keeps its earlier claims on those media tags. ScreenScraper uses this for `region` and `lang` when it matched by ID and has no file record. On one-value tag types, applying a write deletes the row's other value, so every source's claims on those types are read first and restored for links the write kept. A scanner write that stages a link a scraper added takes the link over (`Scraped = 0`), so no scrape withdraws a tag the file name carries.

Ownership is opt-in and only for writes that describe the whole match. Scrapers set `TagSource` on a matched write: `screenscraper`, `hasheous` when IGDB data was read (a free-only run would otherwise withdraw an earlier keyed run's IGDB tags) and the file was hashed, unless the platform never hashes, `gamelist.xml` when the record is safe to write at media level, `gamedatabase`, `mame`, `mister-arcade`, `retroachievements` when the game's details were read, `romm`, `kodi`, `jellyfin`, `plex`, `playnite`, `pinup-popper`, and `mister-docs` when a record's metadata reached the write and its pack's `gameinfo.tsv` loaded. Misses, errors, key-only writes and fill-missing writes withdraw nothing.

Links nobody owns are never withdrawn: scanner tags (`Scraped = 0`), tags written before ownership was recorded, and tags from a write without `TagSource`. A source that writes a tag someone else already linked claims it only if another source already owns it. A manual edit hands the link to the user: adding a tag through `UpdateMediaTags` or `SetMediaTagMembership` deletes every scraper claim on that link, and a title tag type the user set through `media.meta.update` drops the scraper claims of that type on the title. Tags written before this table existed have no owner, so no scrape withdraws them and an ordinary index keeps them. Only a rebuild (`media.generate` with `rebuild: true`) clears them.

A forced run (`force: true`) re-scrapes every row, so it clears a source's stale tags from every row that still gets a complete match. A row the forced run misses or fails on gets no write, so it keeps its tags. An ordinary run only revisits rows without a sentinel, so it withdraws stale tags only from the rows it writes.

Title properties other than art follow the same rules through `MediaTitlePropertyWriters`, one row per title property, source and media row (`titlePropClaims` in `mediadb/scrape_title_property_writers.go`). A title holds one value per property type, so a property is deleted only once no source claims it, and a source claims a property nobody owned only when its write changes the stored value: a description, trailer or ID written before ownership was recorded stays until a source rewrites it. A description the user set through `media.meta.update` drops the scraper claims on it and is never withdrawn.

Art has no writer rows; its stored path says who wrote it. A scraper that keeps its files under its own `images://<folder>/` can set `ScrapeWrite.DropOwnArt` to that folder (`mediastore.Store.Folder`). `ScrapeWrite.DropOwnArtTypes` names the art property types the write speaks for. The write then deletes the media row's properties of those types under that folder that it does not carry (`dropScrapeOwnArt` in `mediadb/sql_scraper.go`), so art from other sources, art the user set and art of kinds the write did not check stay. MediaDB refuses anything but a single top-level `images://` folder and any type that is not an image, video or manual property; a write with no types drops nothing. Fill-missing and skip-images writes drop nothing. `steamgriddb` and `retroachievements` set it on a miss, with every kind they store, and on a match, with the kinds the match checked: the wanted kinds the game has no image for, the images stored and the images the server no longer has. A kind whose download failed, or whose file was unusable, is not checked, so its earlier art stays. They pass the row's stored properties to `mediastore.Store.Dropping`, so the run's `CleanDirs` also sweeps the folders the dropped files were in and removes the ones no property names any more.

### Tag rules

Tags are meant to be as stable as practical: a filter written today must mean the same thing next year, on every device, whichever source the metadata came from. So a scraper does not decide what tags exist. Every tag type has a rule in `pkg/database/tags/rules.go` (`TagRules`), and every type is exactly one of three kinds:

| Kind | Types | What a value must be |
|---|---|---|
| Closed list | every type not listed below, including `genre`, `region`, `lang`, `arcadeboard`, `players`, `input`, `search` | one of the type's values in `CanonicalTagDefinitions` |
| Strict format | `year`, `builddate`, `rating`, `criticrating`, `disc`, `disctotal`, `track`, `season`, `episode`, `issue`, `volume`, `set`, `alt`, `rev`, `patch`, `extension`, `mameparent`, `user`, and the `scraper.<id>` / `scraper-run.<id>` bookkeeping types | a value matching the type's rule, such as a year from 1950 to 2099, a real `YYYY-MM-DD` date, a rating from 0 to 100, a positive disc number, or a listed patch label with an optional version |
| Free text | `developer`, `publisher`, `credit`; `designer`, `director`, `writer`, `cast`, `composer`, `producer`, `artist`, `albumartist`, `album`, `collection`, `musicstyle` | a company name in the form `NormalizeCompanyName` produces, or for the others a name in the form `NormalizePersonName` produces: lower-case words joined by single dashes, accents folded. `NormalizePersonName` keeps a leading article, so `The Who` is `the-who` |

Two closed types have structure of their own. `theme` is two levels like `genre` (`theme:horror:zombies`), and a writer always adds the parent with the child (`tags.WithThemeParent`). `agerating` holds `board:level` (`esrb:t`, `pegi:12`, `cero:a`) with no bare board value; boards and levels are listed in `tag_values_agerating.go` and looked up with `tags.LookupAgeRating`, and a scraper keeps only the last rating a source gives per board. Neither type is part of a file's scanner identity.

Film, TV and music types are closed too, except the names. `filmgenre` holds the film and TV genres of the big film databases (`science-fiction`, `talk-show`); a combined source genre such as `Action & Adventure` writes both halves. `musicgenre` holds AllMusic's 21 genres (`pop-rock`, `r-and-b`) and anything else a file calls its genre is a free-text `musicstyle`. `musicmood` and `musictheme` hold AllMusic's moods and themes. Film and TV certificates are `agerating` values too, under their country's board (`mpa:pg-13`, `ustv:ma`, `bbfc:12a`, `fsk:12`; `tags.ParseCertification`). `country` is a lower-case ISO 3166-1 code, or the ISO 3166-3 code of a country that no longer exists (`suhh` for the Soviet Union, `yucs` Yugoslavia, `cshh` Czechoslovakia, `ddde` East Germany, `csxx` Serbia and Montenegro). A file's streams are media tags: `resolution` holds one of `sd`, `720p`, `1080p`, `4k`, `8k`; `hdr` the HDR formats; `videocodec` the picture's codec (`h264`, `hevc`, `av1`); `audiochannels` one layout per sound track (`2-0`, `2-1`, `3-0`, `5-1`, `7-1`); `audiocodec` each sound track's codec (`aac`, `eac3`, `dtshd`, `truehd`); `showstatus` whether a show is `continuing`, `ended`, `cancelled` or `upcoming`; `albumtype` an album's MusicBrainz release group types (`album`, `single`, `ep`, `compilation`, `live`, `soundtrack` and the rest of MusicBrainz's list); `audiolang` each sound track's language and `subtitle` each subtitle's, both as `lang` values. None of these types is part of a file's scanner identity.

Names are the only free text because they are the only values that cannot be listed: companies, people, artists, albums, collections, and music styles, which file tags spell any way they like. Adding a free-text type is a design change, not a scraper detail; `TestFreeTextTypesAreOnlyNames` exists to make that visible.

What this means for a scraper:

- **Keep identifiers out of user-facing tags.** External catalog IDs and file hashes belong in properties, not identity tag types. Source IDs are `property:<source>-id` (`screenscraper-id`, `hasheous-id`, `igdb-id`, `retroachievements-id`, `steamgriddb-id`, `vps-id`, `ipdb-id`, `launchbox-id`, `thegamesdb-id`, `giantbomb-id`, `mobygames-id`, `steam-id`, `gog-id`, `epic-id`), a Wikipedia article is `property:wikipedia` holding its URL, and file hashes `property:hash-<kind>` (`hash-crc32`, `hash-md5`, `hash-sha1`, with `hash-stat` recording the size and modification time they were computed for). GameDataBase stores title identity in `property:gamedatabase-id` and compilation member IDs as a JSON string array in `property:gamedatabase-contains`. Members retain raw source spelling and order, with duplicates removed and malformed IDs reported and dropped. No game-name vocabulary or alias mapping is maintained for membership. The user-facing classification remains `multigame:compilation`; individual members are not tags.
- **Map or drop.** A scraper maps its source's wording onto an existing canonical value, through a table in its package or a shared lookup (`tags.LookupRegionWord`, `LookupLanguageWord`, `LookupArcadeBoard`, `LookupFranchise`). A source value with no mapping is dropped, never stored as it was written. Genres follow the GameDataBase taxonomy (`shmup:v`, `action:platformer`, `parlor:pinball`), series are `search:franchise:<name>`, and boards are `arcadeboard:<vendor>:<board>`.
- **Say what was dropped.** Record each dropped value with `scraper.UnmappedValues.Note` and call `LogSummary` once at the end of a run. The summary is logged at info with counts and examples per tag type, so the mapping tables can be grown from what real sources contain.
- **No labels on shared values.** A closed or format value is one row shared by every title that carries it, so it has no per-source display name. Only free-text tags keep the source's spelling as a label (`t-and-e-soft` labelled `T&E Soft`).
- **Adding a value** means adding a `TagValue` constant to `tag_values.go` and listing it under its type in `CanonicalTagDefinitions`, then mapping to it. Tests assert that every listed value satisfies its type's rule and that every declared tag type has a rule.

MediaDB enforces the rules on every write path — scrape writes, `UpsertMediaTags`/`UpsertMediaTitleTags`, the scanner's staging, user flags and deck membership, and the legacy `InsertTag`/`InsertTagType` — so a value that slips past a scraper is refused and logged at warn rather than stored. When the vocabulary changes between releases, the next index run's seeding pass removes stored types and values the new rules refuse, together with every link to them (`sqlPruneOffVocabularyTags`).

Each scraper's tests call `scrapertest.RequireValidWrite` on every write they build, and the MiSTer arcade catalog tests fail when the pinned catalog snapshot holds a category, platform or series that nothing maps, so refreshing the snapshot forces the new values to be curated. The `gamedatabase` tests do the same against the whole embedded dataset.

Property rows are keyed by entity and property type tag. Re-scraping the same property type updates the row in place and preserves row DBID.

Path-backed properties persist their text path and optional `BlobDBID`; the property tables do not persist the `ContentType` computed by the mapper for path values. Blob-backed properties expose content type from `MediaBlobs`. API responses infer path-backed content type and extension from the stored path when DB content type is empty.

Normal gamelist artwork is media-level so regional or language variants can carry different image paths while sharing one title. `media.image` checks media-level properties before title-level properties. If an older scrape left title-level artwork behind, run a force scrape to refresh media-level artwork; no migration removes old title properties.

## Media-level Sentinel Invariant

Normal `gamelist.xml` entries prefer slug/title matching, then use path matching to select the concrete Media row when possible. If no slug match exists, path-only fallback can still select a Media row. The sentinel is written to the same Media row that receives ROM-level tags such as `region` and `lang` plus ROM-level file properties such as artwork.

Title metadata remains shared by `MediaTitleDBID`, so multiple ROM variants can write the same title-level tags/properties. Rewrites are idempotent: exclusive title tags replace same-type values, additive tags are inserted-or-ignored, and properties upsert by type. Media-level properties upsert per concrete Media row, preventing regional artwork variants from overwriting each other.

## gamelist.xml Behavior

`GamelistXMLScraper` scans each system ROM root for `gamelist.xml`. Regular `<game>` entries are resolved to absolute paths under the system ROM root. The scraper first matches the entry to an existing title by the original display-name slug behavior, then uses the resolved path to choose the concrete Media row for that title when possible. If slug matching finds a title but the path does not identify a Media row for that title, only title-level metadata is written. If no known title slug exists, it falls back to case-insensitive path matching. Scrapers do not create `Media` or `MediaTitle` rows.

Path handling for `<game><path>` stays strict:

| Input | Behavior |
|---|---|
| `./relative` or `relative` | Resolved under the system ROM root and rejected if it escapes that root |
| `~/...` | Resolved under the current user's home directory, then rejected unless still under the system ROM root |
| Absolute path | Cleaned and rejected unless under the system ROM root |

Asset path handling for artwork/video/manual uses the same root-bound behavior by default. On MiSTer and MiSTeX only, absolute or `~/...` asset paths may also resolve under platform root directories from `RootDirs(cfg)`, covering SD, USB, CIFS, network, and configured index roots. This applies only to file-backed asset fields; game paths remain bound to the ROM root. Path traversal outside the ROM root or approved platform roots is rejected. The MiSTer arcade set-name fallback below can also interpret a ROM path as an identity without accessing that path; it does not broaden asset access.

Zip-as-directory paths are supported for matching XML entries such as `./Japan/Game.zip` to indexed media stored under that zip path, while nested artwork paths such as `./media/images/Japan/Game.png` remain resolved as asset paths.

Source fields are cleaned before mapping: HTML entities are unescaped, tab/newline/carriage-return characters become spaces, and surrounding whitespace is trimmed.

### Field Mapping

| ES field | Destination | Notes |
|---|---|---|
| `lang` | `MediaTags: lang` | CSV split; each code or name mapped with `tags.LookupLanguageWord`, additive |
| `region` | `MediaTags: region` | CSV split; ScreenScraper codes (`wor`, `eur`, `jpn`, `asi`, `sp`) mapped locally, anything else with `tags.LookupRegionWord`; `ss` is not a region and is dropped. Additive |
| `developer` | `MediaTitleTags: developer` | Exclusive |
| `publisher` | `MediaTitleTags: publisher` | Exclusive |
| `releasedate` | `MediaTitleTags: year` | First four characters when present |
| `rating` | `MediaTitleTags: rating` | Normalized from `0..1` style ratings to `0..100` text |
| `genre`, `genreid` | `MediaTitleTags: genre` | Additive. The text goes through the shared ScreenScraper genre table (`scraper/ssgenre`), compound values split and each part mapped, with the parent written beside a subgenre. Recalbox's numeric `genreid` (its `Genres.h` enum) is mapped first when present |
| `players` | `MediaTitleTags: players` | Highest player count from ranges/lists, when it is a listed count |
| `arcadesystemname` | `MediaTitleTags: arcadeboard` | Exclusive, through `tags.LookupArcadeBoard` |
| `family` | `MediaTitleTags: search` | `franchise:<name>`, through `tags.LookupFranchise` |
| `desc` | `MediaTitleProperties: property:description` | Plain text |
| ScreenScraper game ID | `MediaTitleProperties: property:xml-game-id` | From XML attribute or element value |
| `image` | `MediaProperties: property:image-image` | XML path or filesystem fallback |
| `thumbnail` | `MediaProperties: property:image-thumbnail` | Cover/thumbnail path in most ES forks |
| `boxart2d` | `MediaProperties: property:image-boxart` | XML path or filesystem fallback |
| `boxart3d` | `MediaProperties: property:image-boxart3d` | XML path or filesystem fallback |
| `screenshot` | `MediaProperties: property:image-screenshot` | XML path or filesystem fallback |
| `video` | `MediaProperties: property:video` | Filesystem path |
| `marquee` | `MediaProperties: property:image-marquee` | XML path or filesystem fallback |
| `logo` / `wheel` | `MediaProperties: property:image-wheel` | `logo` takes priority over `wheel`; XML path or filesystem fallback |
| `fanart` | `MediaProperties: property:image-fanart` | XML path or filesystem fallback |
| `titlescreen` / `titleshot` | `MediaProperties: property:image-titleshot` | `titlescreen` takes priority over `titleshot`; XML path or filesystem fallback |
| `map` | `MediaProperties: property:image-map` | XML path or filesystem fallback |
| `manual` | `MediaProperties: property:manual` | PDF path |

Filesystem fallback searches known subdirectories under `<systemRootPath>/media/` when an XML path is absent. For games in subfolders, it searches the mirrored ROM-relative path before the flat filename; for example `./Japan/Game.nes` checks `media/images/Japan/Game.png` before `media/images/Game.png`. Side/back box art are filesystem-fallback only.

### Media Subfolders

Both the `gamelist.xml` filesystem fallback and `media-folder` search these subfolders of `<systemRootPath>/media/`, in order, for each image type. Folder names match case-insensitively, and each file is tried as `.png`, `.jpg`, `.jpeg`, then `.webp`. The list is `ArtworkDirCandidates` in `pkg/platforms/shared/esmedia/artwork.go`.

| `media.image` type | Property | Subfolders searched |
| :-- | :-- | :-- |
| `image` | `property:image-image` | `image`, `images`, `miximages`, `custom` |
| `boxart` | `property:image-boxart` | `boxart`, `boxart2d`, `box2d`, `boxart2dfront`, `box2dfront`, `cover`, `covers`, `boxarts`, `box`, `named_boxarts` |
| `boxart3d` | `property:image-boxart3d` | `boxart3d`, `3dbox`, `3dboxes` |
| `boxartside` | `property:image-boxartside` | `boxart2dside` |
| `boxartback` | `property:image-boxartback` | `boxart2dback`, `backcover`, `backcovers` |
| `screenshot` | `property:image-screenshot` | `screenshot`, `screenshots`, `snap`, `snaps`, `named_snaps` |
| `thumbnail` | `property:image-thumbnail` | `thumbnail`, `thumbnails`, `box2dfront`, `boxart2dfront`, `supporttexture` |
| `marquee` | `property:image-marquee` | `marquee`, `marquees` |
| `wheel` | `property:image-wheel` | `wheel`, `wheels`, `logo`, `logos` |
| `fanart` | `property:image-fanart` | `fanart`, `fanarts` |
| `titleshot` | `property:image-titleshot` | `titleshot`, `titleshots`, `titlescreen`, `titlescreens`, `screenshottitle`, `title`, `titles`, `named_titles` |
| `map` | `property:image-map` | `map`, `maps` |

A directory's own `image` artwork is searched in `folders` and `folder` before the `image` subfolders above. Those two are only used for directories, never for a game file.

### Directory Entries

Both `<folder>` entries and `<game>` entries whose `<path>` resolves to a directory are matched to the single media row that directory collapses to, using the rule browse starts from to show a disc folder as one game. Browse also leaves a one-game folder that is not named after its game as a folder; a gamelist entry for that folder still matches the game. A directory qualifies when it has no nested media and its direct contents are one file, one `.m3u` plus its discs, one `.cue` plus its companion tracks, or at least two supported disc-image files that all share one positive `MediaTitleDBID`. Supported shared-title disc extensions are `.cue`, `.chd`, `.iso`, `.bin`, `.img`, and `.pbp`; mixed title IDs or other extensions remain ambiguous.

This covers the two common EmulationStation layouts for multi-disc games: a `<folder>` entry describing a per-game folder, and the ES-DE convention of naming that folder with a ROM extension so it reads as one game and gets an ordinary `<game>` entry.

`<folder>` entries carry a smaller field set than games: `name`, `desc`, `image`, `thumbnail`, `video`, and `marquee`. They are processed after that file's `<game>` entries, so a real game entry pointing at the same media row always wins. Folders that do not collapse are skipped, because there is no row to carry their metadata; ordinary collections stay plain browseable directories.

A directory entry only ever resolves through the container rule, whichever kind it is, so use a `<folder>` entry only for a directory that collapses. A `<game>` entry naming a directory that holds media in subdirectories no longer matches the single row underneath it, because resolving a directory by scanning for indexed paths beneath it is only unambiguous until an earlier entry has claimed one of them, and switching it to a `<folder>` entry does not help: that is skipped for the same reason. For any directory that does not collapse, point the `<game>` entry at the media file itself.

Artwork for a directory entry is looked up under the directory's own name, matching where EmulationStation stores art for a folder it shows as one game. Only a disc extension (`.cue`, `.m3u`, `.chd`, `.iso`, `.bin`, `.img`, `.pbp`) is stripped from that name before the search; any other dot is treated as part of the folder name, so a folder called `Sonic 3.0` does not pick up `Sonic 3`'s artwork.

## media-folder Directory Artwork

For every present indexed media row, `media-folder` considers each ancestor directory below its system ROM root. It searches the usual artwork categories under `<systemRoot>/media/`, first at the mirrored ROM-relative location and then by flat directory basename. For example, directory `RPGs/Final Fantasy VII` checks `media/boxart/RPGs/Final Fantasy VII.png` before `media/boxart/Final Fantasy VII.png`. System root itself is excluded. Directories are also matched in `media/folders/` and `media/folder/`, which are searched first for the `image` type and are never used for a game file's artwork.

Folder artwork does not change browse structure. Arbitrary collections remain `type: "directory"`; only existing container rules add launch metadata. `media.browse` reports `hasCover: true` when a directory image property exists for one of that entry's systems, and `media.image` accepts the directory's `(system, path)` to return it.

Directory properties are collected in memory for one system and committed as a complete snapshot only after all its directories finish. Cancellation or failure before replacement preserves that system's previous snapshot. A completed empty snapshot removes stale directory rows. Rebuilding `BrowseDirs` does not affect these properties because they are keyed by stable system DBID and canonical path rather than browse-cache DBID.

By default, only `<ROM root>/gamelist.xml` files are loaded. Nested files such as `<ROM root>/Japan/gamelist.xml` are not read.

An additional metadata bundle can be configured independently of ROM storage:

```toml
[scraper.gamelist_xml]
custom_path = "/path/to/gamelists"
```

For each indexed system, the scraper also checks `<custom_path>/<system ID>/gamelist.xml`. Game paths in this file resolve against the system's first ROM root; asset paths resolve against the custom system directory. Custom bundle image references are optional: only files present during scraping are stored, and missing references fall back to `media/` artwork under the custom directory and then the system's ROM roots. Run the scraper again after installing more bundle artwork. Regular ROM-root gamelists are processed first and take precedence over matching custom entries.

Custom gamelists enrich existing indexed records; they do not create systems, titles, or media rows. For systems that index virtual or non-file-backed entries (where the stored media path does not correspond to a real file), `<path>` must match the exact path the indexer stored for that media row.

The libretro thumbnail server can be swapped for a mirror or a local copy with the same layout (`<base>/<playlist>/<kind>/` listings and `<name>.png` images):

```toml
[scraper.libretro_thumbnails]
base_url = "http://192.168.1.10:8080"
```

It must be an `http` or `https` URL with a host; a trailing `/` is dropped, and an empty or invalid value falls back to `https://thumbnails.libretro.com` (an invalid one with a warning in the log).

When the server gives nothing for the first system asked about, the run looks at its front page. One that cannot be read or lists no playlist is an outage: the rest of the run only uses images already on disk, and if there are none it fails with `scraper.ErrUnavailable`, which the API reports as `errorCategory: "unavailable"`. A playlist the server lacks, on a server that has others, is an ordinary "no art".

`gamelist.xml` deliberately does not scrape user-state fields such as favorite, hidden, or kidgame. It also does not overwrite filename-parser-owned fields such as disc and track.

## MiSTer Arcade Gamelists

MiSTer indexes launchable `.mra` descriptors under `_Arcade`, not MAME ROM ZIPs. A gamelist authored by Skraper against `pacman.zip` therefore cannot identify `Pac-Man (Midway).mra` by its filesystem path alone.

On MiSTer and MiSTeX, the `gamelist.xml` scraper can bridge these identities using the `<setname>` stored inside each indexed MRA:

- A `<game><path>` ending in `.zip` or `.7z`, or containing a bare set name, supplies the set-name key. Keys are case-insensitive; they contain letters, digits, underscores, or hyphens, up to 128 characters.
- The matching MRA must be live and uniquely identified within the system currently being scraped. Already-scraped MRAs still count when checking uniqueness; force and resume cannot make a duplicate set appear unique.
- Multiple MRAs with the same set name are skipped, including alternate-core variants and duplicates sharing one title. Use an exact MRA path to choose a variant instead of relying on ROM-set matching.
- Entries that name the row directly take precedence: an indexed path, or a slug match the entry's own path confirms. A set name outranks a record that only guessed the row from its title, in either XML order, because arcade clone sets routinely share one display name. Unknown set names retain existing slug matching. A known ambiguous set does not fall back to guessing by title.
- A unique match receives title metadata and media-level artwork. Artwork filename fallback uses the source set name in any supported artwork extension, such as `media/images/pacman.png` or `media/images/pacman.jpg`, rather than the MRA's display filename.

### Exporting A Scraper Bundle

To keep metadata outside `_Arcade`, export or copy the gamelist and its referenced images together into a custom bundle:

```text
/media/fat/metadata/
└── Arcade/
    ├── gamelist.xml
    └── images/
        └── pacman.png
```

```toml
[scraper.gamelist_xml]
custom_path = "/media/fat/metadata"
```

Example `Arcade/gamelist.xml`:

```xml
<gameList>
  <game>
    <path>./pacman.zip</path>
    <name>Pac-Man</name>
    <desc>Metadata exported by your scraper.</desc>
    <image>./images/pacman.png</image>
  </game>
</gameList>
```

Index the MRAs first, then run `gamelist.xml` for `Arcade`. For a granular arcade system such as `CPS1`, use a `CPS1` bundle directory and scrape that indexed system; those systems are classified out of `_Arcade` rather than scanned from a folder of their own, so an installed bundle is what makes them scrapable at all. Existing arcade classification determines system membership; the scraper neither creates MRA entries nor guesses membership from catalog titles.

A gamelist in `_Arcade` also supports these ROM/set-name references. Core does **not** automatically discover arbitrary nested gamelists: place one in a configured ROM root, or use the custom bundle layout above.

### MiSTer Companion ZapScraper

On MiSTer and MiSTeX only, `Arcade` also auto-discovers `games/mame/gamelist.xml` beside each configured `_Arcade` root (`<root>/games/mame/gamelist.xml`), with no configuration needed. This is where MiSTer Companion's ZapScraper writes its Arcade output, keyed by MAME ZIP name rather than by MRA path, with artwork under `games/mame/media/`. It is matched purely through the `<setname>` fallback above: like a foreign or sibling ROM ZIP path in an ordinary or custom-bundle gamelist, its entries do not resolve under `_Arcade`. Its images are optional, only mapped when present at scrape time, the same as a custom bundle's. It does not apply to granular arcade systems (`CPS1` etc.), which have no `games/mame` root of their own; use a custom bundle for those. Among competing set-name matches for the same MRA, an `_Arcade` gamelist's or a configured custom bundle's own match wins over one discovered here. Like any set name, a `games/mame` match still outranks a slug-only guess from another source for that row, per the rule above — it is only lowest precedence among identity matches, not below every write a higher-priority source could make.

Regular set-name entries may retain absolute or sibling ROM ZIP paths from the scraper machine, including Windows paths. Core extracts only the basename identity; it never opens or launches those source ZIP paths. Image, video, and manual references keep the existing asset-root restrictions. Custom images must exist at scrape time. Relative Companion ZIP child references also support unique set-name matching; existing Companion path validation and parent metadata behavior remain unchanged.

Unreadable or malformed MRA descriptors, and those repeating `<setname>` in their header, are not identity sources. Only the descriptor header up to its first `<rom>` element is read, so the embedded ROM payload of a large MRA costs nothing and does not disqualify it. No MRA, ROM archive, or launcher configuration is rewritten. AmigaVision `games.txt` and `demos.txt` integration is separate from arcade matching.

## MiSTer Installed Docs Databases

The MiSTer-only `mister-docs` scraper indexes assets already installed by MiSTer Downloader or Update All. Downloader remains responsible for downloading, verifying, updating, and placing third-party content. Core performs no online database enumeration and does not edit Downloader configuration.

Example artwork sources:

```ini
[chipster6502/artworkdb-snes]
db_url = https://raw.githubusercontent.com/chipster6502/artworkdb-nintendo-consoles/db/snes_box2d.json.zip

[chipster6502/artworkdb-genesis]
db_url = https://raw.githubusercontent.com/chipster6502/artworkdb-sega/db/genesis_box2d.json.zip

[chipster6502/artworkdb-arcade]
db_url = https://raw.githubusercontent.com/chipster6502/artworkdb-arcade/db/arcade_box2d.json.zip
```

Game manuals can be selected through Update All's **Game Manuals (EN)** settings or installed through compatible Downloader database sections. These collections are large; Core intentionally does not mirror or bulk-download them.

### Discovery

Core derives `docs` roots from MiSTer's configured SD, USB, network/CIFS, and custom index roots, and also probes `/media/usb6` and `/media/usb7`, which artwork packs may be installed to but MiSTer's games-folder list does not reach. It recognizes content by installed format rather than repository name, following the [MiSTer Artwork Pack format](https://github.com/chipster6502/MiSTer_artwork_pack/blob/main/PACK_FORMAT.md):

- Artwork: `docs/<System>/Artwork/` holding one `<key>.jpg` per game, normally with an `index.tsv` beside them that maps every known dump to its key. `<System>` is the MiSTer `games/` folder name. A directory with images and no index still resolves games filed under their exact key.
- Screenshots and title screens: `docs/<System>/Screenshots/` and `docs/<System>/Titles/`, separate packs in the same layout with one `<key>.png` per game and an `index.tsv` of their own. Each folder is resolved independently, since the keys that carry a file differ between packs.
- Optional title metadata: `gameinfo.tsv` beside the images. Games it lists without an image still receive their metadata.
- Optional description: `synopsis_<lang>.tsv` beside the images. Which languages a pack ships varies per system, so Core reads whichever files exist and picks the first match from `media.default_langs`, then English, then the first available language.
- Manuals: direct PDF files in a child directory whose name contains `manual`, for example `docs/SNES/Manuals/` or `docs/NES/Famicom Disk System Manuals/`.

Every pack ships the same `gameinfo.tsv` and synopsis files, so Core reads them from one image folder per system: `Artwork/` when it is installed, otherwise `Screenshots/`, otherwise `Titles/`.

This format-based discovery means future compatible databases need no Core update. A fill-missing `mister-docs` run is queued after every successful index for the systems that were indexed, so newly installed packs are picked up by the next index; it only adds properties a game does not have yet, and it leaves a system alone when neither its packs nor its indexed rows changed since the last completed run (see [Unchanged Systems](#unchanged-systems)). Run `mister-docs` by hand after Downloader installs or updates content to import it sooner or to replace what is stored. Normal runs rescan installed records idempotently; force runs additionally delete stale box-art, screenshot, title-screen and manual properties whose old paths are proven to belong to a discovered MiSTer docs convention.

Metadata files are treated as untrusted input. Core bounds their size and record count, rejects symlink/path escapes and non-regular assets, skips ambiguous matches, and continues past malformed optional sources where possible.

### Matching And Fields

`index.tsv` maps catalogued dump names to artwork keys: No-Intro names for cartridges, Redump names for CD systems, and MAME parent setnames for arcade. Core resolves each pack entry to installed media in the pack format's order, stopping at the first hit:

1. The catalogued name as a media basename, at media scope.
2. For arcade, the `<setname>` inside each installed `.mra`, at media scope. MRA filenames are titles, so the setname is the only handle an arcade key has; Core reads it from the MRA only for systems that have an arcade artwork source.
3. A media basename whose trailing parenthesised tag is itself a pack key, such as `Shock Troopers (set 1) (shocktro)`, at media scope.
4. A unique bare-title match, at title scope. This step is skipped when the stripped title is not unique among the pack's keys or among the library's titles, and it is only available to index rows: images the index does not mention resolve by exact name alone.

CRC and size columns are not used because hashing every installed ROM would impose substantial MiSTer I/O; the pack format treats that step as optional.

| Source | Destination |
|---|---|
| `Artwork/` image | `property:image-boxart` at media scope for exact matches, title scope for unique slug fallback |
| `Screenshots/` image | `property:image-screenshot`, same scopes |
| `Titles/` image | `property:image-titleshot`, same scopes |
| `gameinfo.tsv` year | title tag `year` |
| `gameinfo.tsv` genre | title tags `genre`, through the shared ScreenScraper genre table; a hierarchy such as `Shoot'em Up / Vertical` writes both `shmup:v` and `shmup` |
| `gameinfo.tsv` developer | title tag `developer` |
| `gameinfo.tsv` players | title tag `players` using highest numeric value, when it is a listed count |
| `synopsis_<lang>.tsv` synopsis | title property `property:description` |
| Manual PDF | title property `property:manual` |

Manual filenames are matched with the same game-title slug normalization used by MediaDB, including leading/trailing article handling. Basenames with no matching title, or whose slug collision remains ambiguous after normalized-name matching, are left unmatched. Category-like names such as system manuals, overlays, or charts are not filtered separately.

Base-system sources enrich their variants, such as SNES MSU-1, Genesis MSU, and the granular arcade systems. On top of that, Core applies the pack format's shared-catalogue rules: Game Boy and Game Boy Color each fall back to the other, Super Game Boy reads both, and FDS falls back to NES but never the reverse. Systems the pack catalogues separately do not fill each other's gaps, so SG-1000 never receives ColecoVision art and Neo Geo Pocket Color never receives Neo Geo Pocket art, even though the general system fallbacks allow it.

If multiple docs roots provide the same property, MiSTer root order decides which source wins. As with other scrapers, running a different scraper later may replace exclusive tags or same-type properties.

## ZaparooCompanion Entries

`gamelist.xml` has a special path for entries marked with `source="ZaparooCompanion"` as either a `source` attribute or `<source>` element.

Companion records are split into:

- Parent entries: have an ID attribute and no path. They carry shared title metadata.
- Child entries: have `parentid` and path. They reference parent metadata.

Child matching:

- Paths ending in `.slug` match an existing title by slug, then use the first Media row for that title as the write target.
- Other child paths first try an exact case-insensitive media path lookup.
- If exact lookup fails, the scraper falls back to filename suffix matching with `FindMediaBySystemAndPathSuffix`.
- Ambiguous suffix matches are skipped instead of updating multiple same-basename media rows.

For matched children, parent metadata is written onto the child title, child `region` and `lang` are written to the child Media row as media-level tags, and the scraper sentinel is written to that child Media row. These writes use `ApplyScrapeResult`, so title metadata, child tags, and the sentinel are committed together.

Current caveats:

- Companion processing still runs before normal title filtering.
- With `force=false`, child media rows that already have the `scraper.gamelist.xml:scraped` sentinel are skipped.
- Companion processed/matched/skipped counts contribute to run counters, but companion entries do not have a separate total in status updates.

These caveats document current behavior, not necessarily desired long-term behavior.

## API Surface

JSON-RPC methods:

| Method | Purpose |
|---|---|
| `scrapers` | Lists registered scrapers with ID, name, supported systems, and whether they accept `skipImages` |
| `media.scrape` | Starts a scraper run as a background operation |
| `media.scrape.status` | Returns latest in-memory scraper status plus current DB scraped count |
| `media.scrape.cancel` | Cancels the active scraper run |
| `media.scrape.resume` | Resumes a paused scraper run |
| `media.meta` | Returns tags and metadata-only properties for one or more media rows and their titles |
| `media.image` | Returns the best matching image property as base64 data for one media row, including thumbnail art |
| `media.clean.orphans` | Removes missing media rows and orphaned related data |

`media.scrape` params:

```json
{
  "scraperId": "gamelist.xml",
  "systems": ["snes", "nes"],
  "force": false,
  "skipImages": false
}
```

Progress is queryable with `media.scrape.status` and broadcast as `media.scraping` notifications:

```json
{
  "scraperId": "gamelist.xml",
  "systemId": "snes",
  "processed": 42,
  "total": 100,
  "matched": 38,
  "skipped": 4,
  "totalScraped": 1000,
  "scraping": true,
  "done": false,
  "paused": false,
  "state": "running",
  "totalSteps": 2,
  "currentStep": 1,
  "currentStepDisplay": "Super Nintendo Entertainment System",
  "currentSystem": {
    "systemId": "snes",
    "systemName": "Super Nintendo Entertainment System",
    "processed": 42,
    "total": 100,
    "matched": 38,
    "skipped": 4
  }
}
```

`totalScraped` is derived from scraper sentinel tags in the database, not from the current run's `matched` count, so records written by a metadata-only run are not counted. Status and notifications carry `skipImages: true` while such a run is active. Existing flat fields stay for compatibility; new UIs should use `currentSystem` for current-system progress and `totalSteps`/`currentStep`/`currentStepDisplay` for whole-run system-step progress.

Only one scraper can run at a time, and scraping is mutually exclusive with media indexing.

`media.meta` returns the metadata graph for media rows: media-level tags and properties, title-level tags and properties, and stored system identity. Single requests accept `mediaId` or `system`/`path` and keep the single-response shape; batch requests use `items` and return per-item results. Binary property bytes are not included; clients should use `media.image` for image data. A `system`/`path` request for a directory resolves only when its direct contents collapse to one logical launch target, which also covers zip containers on platforms that treat zips as directories.

`media.image` accepts one media ref plus image type preferences such as `image`, `boxart`, `boxart3d`, `screenshot`, `wheel`, `titleshot`, `map`, `marquee`, and `fanart`. These resolve to canonical image property tags; for example `boxart` becomes `property:image-boxart` and `image` becomes `property:image-image`. Media-level properties are preferred over title-level properties for the same type. On platforms that treat zips as directories, zip container aliases are checked as media-level fallbacks, so artwork attached to a direct single-game target or its zip can be found from either path. For stale image properties in these canonical tags, such as missing file paths for `property:image-boxart` or `property:image-image`, `media.image` logs the stale property in memory only and does not delete DB rows; lookup falls through to the next available source.

## Useful Focused Tests

```bash
go test ./pkg/database/scraper/...
go test ./pkg/database/mediadb/ -run 'Scrape|Property|Blob|Sentinel|MediaImage'
go test ./pkg/api/methods/ -run 'Scrape|MediaImage|MediaMeta'
go test ./pkg/platforms/mister/ -run 'Arcade'
go test ./pkg/database/gamedatabase/ ./scripts/gamedatabase/
go test ./pkg/database/arcadenames/ ./scripts/arcadenames/
```

## MiSTer Arcade Catalog Behavior

MiSTer and MiSTeX download, verify and cache the upstream
[`MiSTer-devel/ArcadeDatabase_MiSTer`](https://github.com/MiSTer-devel/ArcadeDatabase_MiSTer) catalog under Core's
`assets` directory, and ARM builds embed a copy as a fallback. `mister-arcade` reads that catalog and joins it to
indexed `.mra` rows.

An MRA filename is a display title, so the join key is the `<setname>` inside the descriptor. MiSTer already reads
every set name while classifying granular arcade systems and keeps the result in a size/mtime-validated cache, so
the platform hands the scraper a lookup into that cache and only descriptors it cannot answer are read. MiSTeX has
no granular classification, so every descriptor it indexes is an `Arcade` row and is read on demand. Reads are
bounded to the descriptor header and stop at the ROM payload, so a multi-megabyte MRA costs nothing.

The scraper is registered for `Arcade` and, on MiSTer, for each granular arcade system. It binds those launchers
with `AutoScrapeLaunchers`, so an index that walked `_Arcade` queues a fill-missing job without any user action. A
missing or unreadable catalog fails the run rather than writing an empty result; because fill-missing runs
reconsider rows carrying the permanent sentinel, a later index fills them once the catalog is cached.

A descriptor whose set name the catalog does not list is counted as skipped. The catalog omits hundreds of sets,
nearly all of them under `_Arcade/_alternatives`.

### Field Mapping

Shared facts about the game go to the title, so every regional variant carries them. Facts about the individual
romset go to the media row.

| Catalog column | Destination | Notes |
|---|---|---|
| `year` | `MediaTitleTags: year` | Exclusive; four digits only |
| `manufacturer` | `MediaTitleTags: developer` | Exclusive, company-name normalized. `credit` is the union query type, so a value written to `developer` answers both `developer:` and `credit:` filters |
| `category` | `MediaTitleTags: genre` | Additive; mapped by a table covering every category in the bundled catalog, with the parent beside a subgenre (`Shooter - Flying Vertical` → `shmup:v`, `shmup`) |
| `series`, `parent_title` | `MediaTitleTags: search` | `franchise:<name>` through `tags.LookupFranchise`; `parent_title` is used only for a game with no series and only when it names a listed franchise |
| `platform` | `MediaTitleTags: arcadeboard` | Exclusive, through `tags.LookupArcadeBoard` |
| `players` | `MediaTitleTags: players` | Additive; a range writes every listed count in it, plus `simultaneous` or `alt` |
| `move_inputs`, `special_controls` | `MediaTitleTags: input` | Additive; normalized through a fixed phrase table |
| `num_buttons` | `MediaTitleTags: input` as `buttons:N` | Zero buttons writes nothing; a count the input list lacks is dropped |
| `resolution` | `MediaTitleTags: video` as `15khz`/`31khz` | |
| `rotation` | `MediaTitleTags: search` as `tate:cw`/`tate:ccw` | A horizontal monitor is the default and writes nothing |
| `flip` | `MediaTitleTags: search` as `keyword:flip` | |
| `homebrew` | `MediaTitleTags: release` as `homebrew` | |
| `setname` | `MediaProperties: property:mame-setname` | The romset identity, so callers need not re-read descriptors |
| `region` | `MediaTags: region` | Additive; multi-region cells split. A cell reading `bootleg` states a provenance and becomes `unlicensed:bootleg` |
| `version` | `MediaTags`, routed | `YYMMDD` → `builddate`; `Rev A` → `rev:a`; `Set 1` → `set:1`; `Prototype` → `unfinished:proto`; `bootleg`/`hack` → `unlicensed`; a protection chip family → `protection` |
| `alternative` | `MediaTags: alt` | |
| `bootleg` | `MediaTags: unlicensed` as `bootleg` | |

The catalog's `name` is not imported: arcade titles come from the descriptor filename, which the indexer owns.
`linebreak1` and `linebreak2` are upstream layout spacers and are always empty.

Catalog text is treated as untrusted: values are HTML-unescaped, whitespace-collapsed, and checked against the
several spellings upstream uses for "not applicable". The control columns are free text with inconsistent case and
two separators; each phrase the catalog uses is listed explicitly. A phrase that names a control family without the
detail its canonical value needs — a `2-way` joystick with no axis, a bare `stick`, `positional` with no position
count — is logged at debug and dropped rather than resolved to the nearest guess.

Every category, platform and series value in the catalog either maps onto the tag vocabulary or sits in an
explicit, commented skip set in `misterarcade/vocabulary.go` (a BIOS entry, a CPU name rather than a board, a
licence line rather than a series). The catalog itself is downloaded at build time from a moving upstream, so the
coverage tests read a pinned snapshot of its distinct values, `misterarcade/testdata/arcade_catalog_values.tsv`,
and fail on any value that is in neither, and on any skip entry that has since become mappable. When upstream adds
values, devices drop them and name them in the scraper's unmapped-values log line; refreshing the snapshot from the
new catalog makes the tests list exactly what needs curating. Board names map through `tags.LookupArcadeBoard`, which the
`gamelist.xml` scraper shares, so both sources agree on `capcom:cps2` however they spell it.

Writing media-level tags of scanner-owned types changes the `MediaIdentity` fingerprint for rows that lacked them,
as `gamelist.xml`'s media-level `region`/`lang` writes already do. `property:mame-setname` is not scanner-owned and
never affects it.

How much a fill-missing run changes depends on the type. An **exclusive** type is written only when the row has no
value of that type at all, so the MRA filename parser's build date, revision and bootleg normally stand. An
**additive** type is always written, so a row can gain a second value of a type it already had. The two that move
in practice:

- `alt` is new to most rows. The catalog marks a majority of its romsets as alternates and an MRA filename almost
  never says so, so a first run re-fingerprints the bulk of an arcade library — measured against a real `_Arcade`
  corpus, 1748 of 3274 rows, of which 5 had a filename that already said `alt`.
- `region` is additive, so a row whose filename states a territory can gain the catalog's broader value beside it.
  On the same corpus 43 rows ended up carrying `world` next to a specific territory, because the catalog describes
  the romset's release while the filename describes which dump this is.

## GameDataBase Behavior

`pkg/database/gamedatabase` embeds [PigSaint's GameDataBase](https://github.com/PigSaint/GameDataBase) (CC BY 4.0), the dataset Core's tag vocabulary is modelled on. `scripts/gamedatabase` builds it from a checkout of the upstream commit pinned in the script: it keeps each row's title, title screen, ID, region, release date, developer, publisher and tags, drops the native-script title and file-hash columns, merges the eight arcade manufacturer files into one bundle, and writes one zstd-compressed tab-separated bundle per platform plus `data/VERSION`. Refreshing the data is a change to the pinned commit and the regenerated files. A scrape decodes only the bundles of the system it is on.

### Systems

| Bundle | Systems |
|---|---|
| `nes`, `fds`, `sufami`, `virtualboy`, `pcfx`, `mastersystem`, `megacd`, `sega32x`, `saturn`, `laseractive` | `NES`, `FDS`, `Sufami`, `VirtualBoy`, `PCFX`, `MasterSystem`, `MegaCD`, `Sega32X`, `Saturn`, `LaserActive` |
| `snes` and `satellaview` | `SNES`, `SNESMSU1` |
| `n64` and `n64dd` | `Nintendo64` |
| `gameboy`, then `gameboycolor` | `Gameboy`, `Gameboy2P`, `SuperGameboy`, `SGBMSU1` |
| `gameboycolor`, then `gameboy` | `GameboyColor` |
| `gba` | `GBA`, `GBA2P` |
| `pcengine` | `TurboGrafx16`, `SuperGrafx` |
| `pcenginecd` | `TurboGrafx16CD` |
| `sg1000` | `SG1000`, `Multivision` |
| `megadrive` | `Genesis`, `GenesisMSU`, `GenesisPlus` |
| `gamegear` | `GameGear`, `GameGear2P` |
| `neogeopocket` | `NeoGeoPocket`, `NeoGeoPocketColor` |
| `arcade` | every system `arcadenames.IsArcadeSystem` accepts |

A bundle listed after "then" is read only for titles the system's own bundles did not match: a Game Boy Color folder also holds Game Boy cartridges.

### Matching

Console titles are matched on slug. Each row's title and title-screen name go through the same filename-title parser and slug pipeline the indexer uses, and a row is kept when one of its keys equals a library title's slug. Upstream writes Japanese long vowels with macrons ("Bishōjo") where dump names spell them out ("Bishoujo"), so each name is also keyed with its long vowels spelled out, and the row's ID, which is upstream's own spelled-out form of the title, is a key too. One title usually has several rows, one per regional release, so the scraper picks one:

1. Rows that are not the original retail release (`#unfinished`, `#unlicensed`, `#alt`, `#reboxed`, `#rerelease`) are passed over when an original row exists.
2. Rows for a region the title's own files carry are kept. When the files carry exactly one region, that settles the region.
3. Otherwise the first region in `[media] default_regions` that any remaining row has is used.
4. If the rows left are releases of more than one game (different upstream IDs), the title is skipped: a slug two games share does not say which one the library holds.
5. The earliest release wins, a fully dated one before a bare year in the same year, then upstream row order.

Arcade files are matched on MAME set name: the archive's own name, or for a MiSTer `.mra` the set name inside it, read through the platform's set-name cache when it has one. A set match names one release outright, so no region choice is made. An arcade file with no set match falls back to the title match above.

Every present file of a matched title gets the scraper's sentinel. The first, in path order, carries the title's tags.

### Field Mapping

A tag `#type:sub>child` becomes the Core value `sub:child` of the same type. Values Core names differently (`valueRenames`), upstream mistakes with one obvious reading (`tokenRecoveries`, `valueRecoveries`, `idRecoveries`) and mistakes without one (the skip lists) are tables in `gamedatabase/vocabulary.go`. `TestEveryEmbeddedValueIsCovered` reads every embedded row against them: a refresh that brings a value Core lacks fails until the value is added to the vocabulary or listed, and a table entry the data no longer needs fails too.

| GameDataBase | Destination | Notes |
|---|---|---|
| `ID` | `MediaTitleProperties: gamedatabase-id` | The game a title is, shared by its regional releases and its releases on other platforms. Invalid dataset IDs are dropped |
| Release date | `MediaTitleTags: year` | Exclusive. The year the date opens with |
| Developer, Publisher | `MediaTitleTags: developer`, `publisher`, `credit` | Cells join several companies with `/`. The first takes the role; the rest are stored as `credit` |
| `#genre` | `MediaTitleTags: genre` | The family beside the genre (`sports` and `sports:tennis`) |
| `#players`, `#input`, `#addon`, `#embedded`, `#save`, `#compatibility`, `#based`, `#search`, `#port` | `MediaTitleTags` of the same type | Additive |
| `#arcadeboard` | `MediaTitleTags: arcadeboard` | Exclusive. The first value, the most specific upstream gives |
| `#compilation:id:id` | `MediaTitleTags: multigame:compilation`, `MediaTitleProperties: gamedatabase-contains` | JSON array of unique raw member IDs in source order. Malformed IDs are reported and dropped |
| `#mamerom:parent>set` | `MediaProperties: mame-setname`, `MediaTags: mameparent` | On the file the set matched. A parent set gets no `mameparent` |
| Region, `#lang`, `#rev`, `#set`, `#alt`, `#disc`, `#unfinished`, `#unlicensed`, `#reboxed`, `#rerelease` | not imported | They describe one release or dump. A title match cannot know which one a file is; the filename parser can |

## MAME Behavior

`pkg/database/arcadenames` embeds two tables built from the machine list published with a MAME release (`mameNNNNlx.zip`): `names.tsv.zst`, which indexing uses to name arcade sets, and `details.tsv.zst`, which this scraper reads. `scripts/arcadenames` regenerates both from a newer release and leaves a file alone when its contents did not change. Both record the MAME version on their first line; the version is the scraper's source state, so a build with newer data reconsiders every arcade system once.

The scraper covers every system `arcadenames.IsArcadeSystem` accepts. A `.zip` or `.7z` matches by its file name; an `.mra` by the set name inside it, read through the MiSTer and MiSTeX set-name cache when the platform keeps one. A file whose set the data does not list is skipped. Files are matched in path order; when several files share a title, the title's tags come from the parent set if one of them is it, otherwise from the first file, and every file of the title carries the same title tags so none withdraws them.

| MAME | Destination | Notes |
|---|---|---|
| Set name | `MediaProperties: mame-setname` | On the file the set matched |
| `cloneof` | `MediaTags: mameparent` | A parent set gets none |
| `driver status` | `MediaTags: mamestatus` | Exclusive: `good`, `imperfect` or `preliminary`. Only on set archives: a `.mra` runs on a MiSTer core, whose accuracy MAME's driver status says nothing about |
| `input players` | `MediaTitleTags: players` | The count, when above zero |
| `control type` and `ways` | `MediaTitleTags: input` | A joystick by its ways (`joystick:16`, `joystick:8`, `joystick:5` for half-8, `joystick:4`, `joystick:3` for half-4, `joystick:2h`, `joystick:2v`), a twin stick adds `joystick:double`; stick, paddle, dial, trackball, lightgun, pedal (`pedals:1`), `positional`, mouse and mahjong, hanafuda and gambling panels (`keyboard:mahjong`, `keyboard:hanafuda`, `keyboard:gambling`) have values of their own. 16-way is MAME's any-combination joystick (dance pads, LCD handheld direction buttons). Strange2 (two directions that are not opposite) writes a plain `joystick`; 1-way (a single direction, as guitar, drum and gear-lever games read) writes none |
| `control buttons` | `MediaTitleTags: input:buttons:N` | The most buttons any player control has, leaving out keyboard-like panels (mahjong, hanafuda, gambling) |
| `display rotate` | `MediaTitleTags: search:tate:cw`, `search:tate:ccw` | 90 is clockwise and 270 anticlockwise; 0 and 180 are not vertical (180 is a horizontal monitor mounted upside down) |

The scraper runs before `gamedatabase` after an index, so its rotation and button count are the ones a title keeps when the two disagree (see Fill-Missing Policy).

Category, series and player-mode lists (catver, series, nplayers) are not part of MAME's machine list and are not embedded.

## PinUP Popper Behavior

The PinUP Popper launcher indexes tables as `popper://<GameID>/<name>` virtual paths, so the scraper needs no name matching: it reads the Popper library once, resolves each `Pinball` media row's GameID to its `Games` row and emulator, and writes the result. Rows already carrying `scraper.pinup-popper:scraped` are left out unless the scrape is forced; rows whose GameID no longer exists in Popper are counted as skipped. Images are looked up as `<Emulators.DirMedia>\<screen>\<GameName>.<png|jpg|jpeg>`, falling back to `POPMedia\<EmuName>` when the emulator has no media directory. Videos, audio and the remaining screens are not imported.

| Popper field | Destination | Notes |
|---|---|---|
| `GameYear` | `MediaTitleTags: year` | Exclusive, when greater than zero |
| `Manufact` | `MediaTitleTags: developer` | Exclusive, company-name normalized |
| `NumPlayers` | `MediaTitleTags: players` | When it is a listed count |
| (every table) | `MediaTitleTags: genre` | `parlor:pinball` and `parlor`: every Popper table is a pinball table |
| `GameTheme` | `MediaTitleTags: search` | `feature:<name>` only when a theme names a listed feature exactly; other themes are dropped |
| `GameType`, `Category` | not imported | Table technology and Popper's own grouping, not genres |
| `Notes` | `MediaTitleProperties: description` | Whitespace collapsed |
| `Wheel` image | `MediaProperties: image-wheel` | |
| `PlayField` image | `MediaProperties: image-screenshot` | |
| `BackGlass` image | `MediaProperties: image-marquee` | The backglass is the pinball counterpart of a marquee |
| `GameInfo` image | `MediaProperties: image-image` | Flyer or info card |

## Playnite Behavior

The Playnite launcher indexes games as `playnite://<game ID>/<name>` virtual paths, so the scraper needs no name matching: it asks the Zaparoo extension for the library once, with details, and resolves each media row's game ID to its Playnite game. Only the systems Playnite games are filed under are visited. Rows already carrying `scraper.playnite:scraped` are left out unless the scrape is forced; rows whose game no longer exists in Playnite are counted as skipped. Write failures are fatal, as for Popper.

| Playnite field | Destination | Notes |
|---|---|---|
| `ReleaseDate` | `MediaTitleTags: year` | Exclusive, the year only |
| `Developers` | `MediaTitleTags: developer` | Company-name normalized |
| `Publishers` | `MediaTitleTags: publisher` | Company-name normalized |
| `Genres` | `MediaTitleTags: genre` | Mapped through the shared genre name table; names with no mapping are dropped and counted |
| `Description` | `MediaTitleProperties: description` | HTML reduced to plain text, at most 4000 characters |
| `CoverImage` | `MediaProperties: image-boxart` | Only when Playnite holds the file locally |
| `BackgroundImage` | `MediaProperties: image-fanart` | Only when Playnite holds the file locally |
| `Icon`, tags, features, series, scores | not imported | |

### Frontend Ownership Boundary

Popper uses one application-local `pinup.Integration` object for launch attempts, process observations and worker shutdown. Windows supplies that object through existing `Launcher.Scanner`, `Launch`, `Kill`, availability and startup/shutdown hooks. Registration does not start Popper or polling workers. This is the pattern for later frontend integrations: keep mutable state local and connect existing callbacks, rather than requiring a shared lifecycle framework.

Table stop uses Popper's frontend exit command and bounded observation/retries, including its loading period. Core does not take ownership of a foreign emulator process for generic child reaping or tree killing. Popper does not provide a session-fenced stop token: an external frontend replacement can race an unconditional exit request. Local attempt guards prevent stale Core retries/publications but cannot make that frontend protocol globally atomic.

## RomM Behavior

The RomM launcher indexes the server's games as `romm://<ROM ID>/<name>` virtual paths. The scraper lists the server's ROMs once per system and matches each media row: a `romm://` row by its ROM ID, any other row by its file name, ignoring case, and then by its name without the extension against RomM's `fs_name_no_ext`, so the device's own copy of a game the server holds is described too. A name two ROMs on the server share matches neither. Rows already carrying `scraper.romm:scraped` are left out unless the scrape is forced. A fill-missing run skips a system whose ROM list (each ROM's ID and `updated_at`) and library revision are as its last completed run left them.

A server that cannot be reached, or refuses the stored token, ends the run with a source error rather than a fatal one: indexing queues this scraper whenever a server is configured, and a server that is switched off is not a fault in Core. Database failures are fatal.

| RomM field | Destination | Notes |
|---|---|---|
| `metadatum.first_release_date` | `MediaTitleTags: year` | Milliseconds since the epoch; the year only |
| `metadatum.developers` | `MediaTitleTags: developer` | Company-name normalized |
| `metadatum.publishers` | `MediaTitleTags: publisher` | Company-name normalized |
| `metadatum.genres` | `MediaTitleTags: genre` | Mapped through the shared genre name table; names with no mapping are dropped and counted |
| `metadatum.player_count` | `MediaTitleTags: players` | The highest number in the text, so `1-4` is `4` |
| `metadatum.average_rating` | `MediaTitleTags: rating` | Rounded, 0-100 |
| `regions` | `MediaTags: region` | Through the filename region table; unknown words are dropped and counted |
| `languages` | `MediaTags: lang` | Through the filename language table; unknown words are dropped and counted |
| `summary` | `MediaTitleProperties: description` | Whitespace collapsed, at most 4000 characters |
| `path_cover_large`, else `path_cover_small` | `MediaProperties: image-boxart` | Downloaded |
| first of `merged_screenshots` | `MediaProperties: image-screenshot` | Downloaded |

Images are kept in the image folder as `romm/<server>/<ROM ID>/cover.<ext>` and `screenshot.<ext>`, where `<server>` is a digest of the server URL, since ROM IDs are only unique on one server, and recorded as `images://romm/...` paths. Only PNG, JPEG, WebP and GIF files are kept, judged by their content, and each is at most 16 MiB. A stored image is reused unless the scrape is forced. Before each download the run checks the image folder's free space; once less than 500 MB would be left it stops downloading images for the rest of the run, and keeps writing the text fields.

## ScreenScraper Behavior

`screenscraper` is a manual, downloading scraper. It supports fill-missing and metadata-only runs.

### Credentials

Every request carries Core's developer ID and password, injected at build time from CI secrets (`-X` ldflags on `devID`/`devPassword`). A build from source has none: the scraper refuses to start with `ErrNoDevCredentials`. The user's own account is saved with `settings.auth.login` (provider `screenscraper`), which checks it against the server first; it is stored in `auth.toml` under the base URL and cleared with `settings.auth.unlink`. Without an account the scraper still runs, with one thread at the default pace.

The server echoes every credential in its replies and in each media link. Core never stores, logs or returns a ScreenScraper URL: errors name the endpoint only, and media links are rebuilt (see Media).

`[scraper.screenscraper] base_url` points the scraper at another server, such as a test fake. It must be `http` or `https`; the login is looked up under it.

### Pacing And Quota

The run starts with `ssuserInfos`, which reports the account's threads, requests per minute and daily allowance. Rows are worked by that many threads (at most 16), and every counted request waits its turn so the per-minute limit holds. Each lookup reply refreshes the allowance. When the day's requests or the day's unrecognised-file allowance is used up, the run stops and says so; both reset at midnight in France. Rate-limited and busy replies are retried three times with a growing backoff. A refused login, refused developer credentials, a closed API and a refused Core version end the run. The last quota and error are kept for `settings.auth.status`.

Media downloads are not counted against the per-minute pace; they run inside the same bounded threads.

### Matching

Each row walks a ladder and stops at the first hit:

1. A stored `property:screenscraper-id`, then a gamelist `property:xml-game-id`, looked up by game ID.
2. The file itself: name, size, type (`rom`, or `dossier` for a directory) and system, with CRC32, MD5 and SHA1 when Core hashed it.
3. A disc serial from `property:hash-gameid`, with the file name.
4. A title search on the system, taking a result only when exactly one game on that system has the row's title slug.

Files are hashed during the scrape, never during indexing, and only up to 128 MB. Hashes are stored as properties and reused while the file's size and modification time match. Resource-constrained platforms (MiSTer) skip hashing and match by name and size.

A row with no match is marked done, so later runs do not spend the daily unrecognised-file allowance on it again; a forced run retries it. A row that fails for any other reason stays pending.

### Field Mapping

| Source | Stored as | Notes |
|---|---|---|
| `dates` | `year` | Earliest year |
| `developpeur`, `editeur` | `developer`, `publisher` | `NormalizeCompanyName` |
| `genres` | `genre`, `theme`, `players:mmo`, `multigame:compilation` | Through `ssgenre`; MMO is `players:mmo` and Compilation `multigame:compilation`, and any other genre with no genre mapping is tried as a theme. Demo (viewing software) is `notagame:demoscene`; Family, Casual Game and Various are dropped |
| `notgame` | `genre:notagame` | When true |
| `styles`, `themes` | `theme` | By English name |
| `joueurs`, `modes` | `players` | Highest player count; co-op, versus, split screen, simultaneous and MMO from modes |
| `note` (out of 20) | `rating` | ×5 |
| `classifications` | `agerating` | Last rating per board; ScreenScraper's own `SS` and SEGA codes are not mapped |
| `familles` | `search:franchise:<name>` | `tags.LookupFranchise`; unlisted families are dropped |
| `rotation` 90 / 270 | `search:tate:cw` / `search:tate:ccw` | |
| `rom.romregions`, `rom.romlangues` | media `region`, `lang` | Only when the file itself matched |
| `rom` `beta`, `demo`, `proto`, `trad`, `hack`, `unl`, `retroachievement` | media `unfinished:beta`, `unfinished:demo`, `unfinished:proto`, `unlicensed:translation`, `unlicensed:hack`, `unlicensed`, `achievements:retroachievements` | Only when the file itself matched, for each flag that is set |
| `synopsis` | `property:description` | Preferred language, 4000 characters at most |
| `id` | `property:screenscraper-id` | Media level |

Region and language preference is the file name's own tags, then `[media] default_regions` / `default_langs`, then world, the server's default, US, Europe, Japan, and English.

### Media

`[scraper] media` (or `[scraper.screenscraper] media`) lists what is downloaded; the default is box art, screenshot, title screen and wheel. Images are scaled by the server to `[scraper] max_image_size` (1280 pixels by default).

| Kind | ScreenScraper types, best first | Property |
|---|---|---|
| `boxart` | `box-2D` | `image-boxart` |
| `boxart3d` | `box-3D` | `image-boxart3d` |
| `boxartback` | `box-2D-back` | `image-boxartback` |
| `boxartside` | `box-2D-side` | `image-boxartside` |
| `screenshot` | `ss` | `image-screenshot` |
| `titleshot` | `sstitle` | `image-titleshot` |
| `wheel` | `wheel-hd`, `wheel` | `image-wheel` |
| `marquee` | `screenmarquee`, else `screenmarqueesmall` | `image-marquee` |
| `fanart` | `fanart` | `image-fanart` |
| `map` | `maps` | `image-map` |
| `physical` | `support-2D` | `image-physical` |
| `bezel` | `bezel-16-9`, `bezel-4-3` | `image-bezel` |
| `mix` | `mixrbv2`, `mixrbv1` | `image-mix` |
| `video` | `video-normalized`, `video` | `video` |
| `manual` | `manuel` | `manual` |

Within a type the preferred region wins, and disc art prefers the first disc. The server's media link is never fetched as sent: Core keeps only its endpoint (one of the three media endpoints) and its system, game and media selectors, and sends the request to the configured server with its own credentials. A reply shorter than 64 bytes (`NOMEDIA`, `CRCOK`) or of an unexpected file type is skipped. Images are capped at 16 MB, videos and manuals at 256 MB.

Files are stored under the image folder as `screenscraper/<system ID>/<game ID>/<kind>-<digest>-<size>.<ext>`, named after the server's MD5 for the file and, for images, the `max_image_size` it was fetched at, and recorded as `images://screenscraper/...`. Videos and manuals have no size part. A file already on disk is reused unless the run is forced. Each file must be the format its kind expects: an image for image kinds, a video for `video` and a PDF for `manual`. Two rows for one game can use different files, such as region-specific box art, so older files are not removed when a new one arrives. Once a system's rows are saved, the run removes the files no stored property names from the game folders it downloaded into. Downloads stop when the image folder would drop below 500 MB free. `media.asset` serves `images://` manuals from the image folder only.

## Hasheous Behavior

`hasheous` is a manual, downloading scraper. It supports fill-missing and metadata-only runs. Data from IGDB is shown through the Hasheous IGDB proxy; IGDB requires that it be credited as the source ("Data from IGDB").

### Client Key

The hash lookup is free and needs no key. IGDB data needs Core's Hasheous client key, injected at build time from a CI secret (`-X` ldflag on `clientKey`). A build from source has none and gets the hash lookup only. The key is sent only in the `X-Client-API-Key` header, only to the configured server's IGDB proxy, never to an image request and never on a redirect to another host. Errors name the endpoint only and never hold the key or a request URL. If the server refuses the key, the run logs one warning, turns IGDB off for the rest of the run and keeps the free data.

`[scraper.hasheous] base_url` points the scraper at another server, such as a test fake. It must be `http` or `https`. A server set there receives the client key.

### Pacing

Requests go one at a time, one second apart, inside the server's default limit of 60 a minute. A rate-limited reply is retried three times, waiting as long as `Retry-After` asks (at most a minute, five seconds when it does not say); a fourth refusal ends the run. A first scrape of a game with IGDB data takes about eight requests, fewer once company, franchise and age rating names are cached for the run.

### Matching

1. The file's MD5, SHA1 and CRC32, computed during the scrape as for `screenscraper` (never during indexing, up to 128 MB, reused while size and modification time match).
2. The IGDB game is the one the hash match names, else a stored `property:igdb-id` from an earlier run.
3. When neither names a game, including when the hashes matched nothing or the platform does not hash (MiSTer), an IGDB title search on the system's IGDB platform, taking a result only when exactly one game on that platform has the row's title slug. Two different games with the same title are no match.

On a resource-constrained platform with no client key there is nothing to look up, and the scraper refuses to start with `ErrNothingToDo`. A row with no match is marked done; a forced run retries it. A row that fails for any other reason keeps its hashes and stays pending.

### Field Mapping

| Source | Stored as | Notes |
|---|---|---|
| hash match `publisher` | `publisher` | `NormalizeCompanyName` |
| signature `year`, IGDB `release_dates`, else `first_release_date` | `year` | Earliest. IGDB's year is the earliest release on the file's platform, else its first release on any platform. The year is a title tag shared by a title's regional files, so the file's region does not pick it |
| signature countries, languages | media `region`, `lang` | From the first of No-Intro, Redump, TOSEC, MAME, FBNeo and WHDLoad that has a match; the country name is tried before its code, since Hasheous writes Asia as `AS` |
| hash match `id` | `property:hasheous-id` | Media level |
| mapped cross IDs | `property:<source>-id`, `property:wikipedia` | Media level; Libretro IDs, IDs with unexpected characters and non-Wikipedia URLs are dropped |
| IGDB `id` | `property:igdb-id` | Media level |
| IGDB `involved_companies` | `developer`, `publisher` | `NormalizeCompanyName` |
| IGDB `genres` | `genre`, `release` | By ID. Hack and slash/Beat 'em up is `brawler` from a side view, `action:hackandslash` in third person or isometric, otherwise `action`. Tactical is `rpg:s` when the game is also an RPG, otherwise dropped. Indie is `release:indie`, Arcade `genre:arcade`. MOBA is `sim:strategy` |
| IGDB `themes` | `theme`, `genre` | By English name through `tags.LookupTheme`; Action, Educational, Party and 4X are genres |
| IGDB `game_modes` | `players`, `genre` | Single player `1`, co-op `coop`, split screen `splitscreen`, MMO `mmo`, battle royale `shooting:battleroyale`; plain multiplayer adds nothing |
| IGDB `player_perspectives` | `perspective`, `search:vr` | |
| IGDB `rating` | `rating` | Rounded |
| IGDB `aggregated_rating` | `criticrating` | Rounded |
| IGDB `age_ratings` | `agerating` | Last rating per board; `RP` and testing ratings are skipped |
| IGDB `franchises`, `franchise`, `collections` | `search:franchise:<name>` | `tags.LookupFranchise`; unlisted franchises are dropped. Collections (IGDB's series) come expanded in the game reply and cost no request |
| IGDB `summary`, else `storyline` | `property:description` | 4000 characters at most. Keywords, alternative names, game engines and other websites are not stored; a VIMM manual attribute is not downloaded, since vimm.net blocks automated downloads |

AI-written descriptions and tags in the hash reply are not used.

### Media

`[scraper] media` (or `[scraper.hasheous] media`) lists what is downloaded; the default is box art, screenshot, title screen and wheel. IGDB images come at their original size and are scaled down to `[scraper] max_image_size` after download.

| Kind | Source | Property |
|---|---|---|
| `boxart` | IGDB cover | `image-boxart` |
| `screenshot` | first IGDB screenshot | `image-screenshot` |
| `fanart` | first IGDB artwork | `image-fanart` |
| `wheel` | Hasheous logo | `image-wheel` |

The logo comes with the free hash lookup, so a build without a client key still downloads a wheel. Images are capped at 16 MB and stored under the image folder as `hasheous/<system ID>/<Hasheous ID or igdb-<IGDB ID>>/<kind>-<image ID>-<size>.<ext>`, recorded as `images://hasheous/...`. A file already on disk is reused unless the run is forced. Once a system's rows are saved, the run removes the files no stored property names from the game folders it downloaded into. Downloads stop when the image folder would drop below 500 MB free.

## ArcadeDB Behavior

`arcadedb` is a manual, downloading scraper backed by [ArcadeDB](https://adb.arcadeitalia.net), run by motoschifo. Game histories come from [arcade-history.com](https://www.arcade-history.com); the credit ArcadeDB sends with each history is kept at the end of the description. It supports fill-missing and metadata-only runs and covers the same systems as `mame`.

`[scraper.arcadedb] base_url` points the scraper at another server, such as a test fake. It must be `http` or `https`.

### Requests

The service answers one set per request (`service_scraper.php?ajax=query_mame&game_name=<set>`). Requests go one at a time, half a second apart. A rate-limited or maintenance reply is retried three times, waiting as long as `Retry-After` asks (at most a minute, five seconds when it does not say); a fourth refusal ends the run. Each set is asked about once per run, so the sets of several files share one request. A downloaded file must come from the configured server's host over the same scheme or stronger; a reply linking anywhere else is ignored. Errors name the endpoint only.

### Matching

A `.zip` or `.7z` matches by its file name; an `.mra` by the set name inside it, read through the MiSTer and MiSTeX set-name cache when the platform keeps one. Set names must be 1 to 32 lower-case letters, digits or underscores; anything else is not sent. A row with no set name, or whose set the service does not know, is marked done; a forced run asks again.

### Field Mapping

| ArcadeDB | Stored as | Notes |
|---|---|---|
| Set name | `MediaProperties: mame-setname` | |
| `year` | `MediaTitleTags: year` | A plain four-digit year only; `19xx` is dropped |
| `manufacturer` | `MediaTitleTags: developer` | The first maker named, without MAME's licence note (`Capcom (Romstar license)` is Capcom); bootleg and unknown makers are dropped. `NormalizeCompanyName` |
| `genre` (catver category) | `MediaTitleTags: genre`, `theme:erotic` | Through a category table aligned with the MiSTer arcade catalog's; `* Mature *` adds `theme:erotic`, and the plug-and-play dressing and fashion categories write `theme:fashion`. Unlisted categories are reported as unmapped |
| `serie` | `MediaTitleTags: search:franchise:<name>` | `tags.LookupFranchise`. ArcadeDB's series are MAME's `series.ini` (progetto-SNAPS); every series of three or more parent sets is a franchise, or is skipped on purpose (gambling, hardware and generic groupings), which `TestArcadeSeriesAreMappedOrSkipped` checks against a pinned snapshot. Smaller series the list lacks are dropped |
| `nplayers`, `players` | `MediaTitleTags: players` | Each count and its play mode (`alt`, `simultaneous`) from the nplayers modes, else the plain player count |
| `input_controls` | `MediaTitleTags: input` | Joysticks by their ways, as for `mame`, a twin stick adds `joystick:double`; stick, paddle, dial, trackball, lightgun, pedal, positional, keyboard, keypad, mouse and mahjong, hanafuda and gambling panels have values of their own |
| `input_buttons` | `MediaTitleTags: input:buttons:N` | When above zero |
| `screen_resolution` rotation | `MediaTitleTags: search:tate:cw`, `search:tate:ccw` | 90 is clockwise and 270 anticlockwise; 0, 180 and a vertical screen with no rotation write nothing |
| `rate` | `MediaTitleTags: rating` | 1 to 100; 0 means unrated and is skipped |
| `history` | `MediaTitleProperties: description` | The opening "… published N years ago" line is dropped, as its age goes stale, and so is the "CONTRIBUTE" section, which only links to the edit page; cut to 4000 characters at most at a paragraph or word break, then the history credit |
| `cloneof` | `MediaTags: mameparent` | A parent set gets none |
| `languages` | `MediaTags: lang` | |
| `status` | `MediaTags: mamestatus` | Only on set archives, as for `mame`. `TEST` and `UNKNOWN` are not mapped |

Button labels and colours, the YouTube video ID, the short title and the icon are not used.

### Media

`[scraper] media` (or `[scraper.arcadedb] media`) lists what is downloaded; the default is box art, screenshot, title screen and wheel, of which ArcadeDB has screenshots and title screens. The service has no logo, box art, bezel or manual images.

| Kind | Source | Property |
|---|---|---|
| `screenshot` | `url_image_ingame` | `image-screenshot` |
| `titleshot` | `url_image_title` | `image-titleshot` |
| `marquee` | `url_image_marquee` | `image-marquee` |
| `flyer` | `url_image_flyer` | `image-flyer` |
| `cabinet` | `url_image_cabinet` | `image-cabinet` |
| `video` | `url_video_shortplay`, else `url_video_shortplay_hd` | `video` |

Images come at their original size, capped at 16 MB, and are scaled down to `[scraper] max_image_size`; videos are capped at 256 MB. Files are stored under the image folder as `arcadedb/<system ID>/<set>/<kind>-<set>[-<size>].<ext>`, recorded as `images://arcadedb/...`. A file already on disk is reused unless the run is forced. Once a system's rows are saved, the run removes the files no stored property names from the folders it downloaded into. Downloads stop when the image folder would drop below 500 MB free.

## LaunchBox Behavior

`launchbox` is a manual, downloading scraper backed by the [LaunchBox Games Database](https://gamesdb.launchbox-app.com). It supports fill-missing and metadata-only runs and covers every system with a LaunchBox platform.

`[scraper.launchbox] base_url` points the database download at another server and `images_url` the image downloads, such as a test fake. Both must be `http` or `https`.

### Database Archive

The whole database is one archive, `Metadata.zip`, holding `Metadata.xml` and the optional `Files.xml` and `Mame.xml`. It is kept as `launchbox/Metadata.zip` in Core's data folder with its ETag, and each run asks the server whether it changed; an unchanged archive is not downloaded again. A download is capped at 2 GB, must leave 500 MB free, and is written beside the archive and checked to be a zip holding `Metadata.xml` before it replaces it. When the server cannot be reached or the download fails, a stored archive is used as it is. A stored archive that cannot be read loses its ETag, so the next run downloads it again. A download that stops sending data for a minute fails. On a platform marked as short on storage, the archive is deleted after each run.

The archive is read as a stream, keeping only the records of the platforms and titles the run's rows need; a single element over 16 MB ends the run.

### Matching

Each system maps onto one LaunchBox platform, and a few onto an extra one (`Nintendo 64` also reads `Nintendo 64DD`, `SNES` reads `Nintendo Satellaview`, `SG-1000` reads `Sega SC-3000`, `PC` reads `Windows 3.X`, `Windows` reads `Windows` and `Windows 3.X`, and `Arcade` reads `Sega System 32` and `ZiNc`). Some LaunchBox platforms have no system of their own and are read by the system that runs their games: `C64` reads `Commodore MAX Machine`, `Singe` reads `WoW Action Max`, and `PlugNPlay` reads `XaviXPORT`. `GameWave` also reads LaunchBox's duplicate `GameWave` platform. A row matches only by exact title on its platforms, slugged the way the indexer slugs filenames, tried in turn: the game's name, one of its alternate names, then the game name `Files.xml` gives the row's MAME set name or filename. Each step must name exactly one game; when it names none or several, the next is tried. A row nothing names alone is marked done; a forced run tries again.

An arcade row's set name comes from a `.zip` or `.7z` file name, or the set name inside an `.mra`, read through the MiSTer and MiSTeX set-name cache when the platform keeps one.

### Field Mapping

| LaunchBox | Stored as | Notes |
|---|---|---|
| `DatabaseID` | `MediaTitleProperties: launchbox-id` | |
| `ReleaseDate`, else `ReleaseYear` | `MediaTitleTags: year` | |
| `Developer`, `Publisher` | `MediaTitleTags: developer`, `publisher` | `NormalizeCompanyName`, the source spelling as the label; unknown and bootleg makers are dropped |
| `Genres` | `MediaTitleTags: genre`, `theme`, `multigame:compilation`, `players:mmo` | Horror, Sandbox and Stealth are themes. Unlisted genres are reported as unmapped |
| `MaxPlayers`, `Cooperative` | `MediaTitleTags: players` | The player count; `Cooperative` adds `players:coop` |
| `ReleaseType` | `MediaTitleTags: release`, `unlicensed`, `supplement` | Homebrew, ROM hack, unlicensed, unreleased, DLC and early access; Released writes nothing |
| `ESRB` | `MediaTitleTags: agerating` | `K-A` is read as `E`; Not Rated and Rating Pending write nothing |
| `CommunityRating` | `MediaTitleTags: rating` | Out of 5, times 20; a game no one rated has none |
| `Overview` | `MediaTitleProperties: description` | Cut to 4000 characters at most |
| `SteamAppID` | `MediaTitleProperties: steam-id` | |
| `WikipediaURL` | `MediaTitleProperties: wikipedia` | An `https` Wikipedia link only |
| Set name | `MediaProperties: mame-setname` | Arcade rows |

`Mame.xml` adds, for an arcade row whose set it lists, what the game record left empty: its genre (through the same category table as `arcadedb`), players, year, developer and publisher. Its series goes to `MediaTitleTags: search:franchise:<name>` through `tags.LookupFranchise`, its controllers to `MediaTitleTags: input`, and a mature set adds `theme:erotic`. What the set says about itself goes on the file: its parent as `mameparent`, its languages as `lang`, bootlegs and hacks as `unlicensed`, and, on set archives only, its driver status as `mamestatus`.

Videos, DOSBox settings, MAME list items and platform details are not used.

### Media

`[scraper.launchbox] media`, else `[scraper] media`, lists what is downloaded.

| Kind | LaunchBox image type | Property |
|---|---|---|
| `boxart` | `Box - Front`, else `Box - Front - Reconstructed`, else `Fanart - Box - Front` | `image-boxart` |
| `boxart3d` | `Box - 3D` | `image-boxart3d` |
| `boxartback` | `Box - Back`, else `Box - Back - Reconstructed`, else `Fanart - Box - Back` | `image-boxartback` |
| `boxartside` | `Box - Spine` | `image-boxartside` |
| `screenshot` | `Screenshot - Gameplay` | `image-screenshot` |
| `titleshot` | `Screenshot - Game Title` | `image-titleshot` |
| `wheel` | `Clear Logo` | `image-wheel` |
| `fanart` | `Fanart - Background` | `image-fanart` |
| `physical` | `Disc`, else `Cart - Front`, else `Fanart - Disc`, else `Fanart - Cart - Front` | `image-physical` |
| `banner` | `Banner` | `image-banner` |
| `flyer` | `Advertisement Flyer - Front` | `image-flyer` |
| `marquee` | `Arcade - Marquee` | `image-marquee` |
| `cabinet` | `Arcade - Cabinet` | `image-cabinet` |
| `poster` | `Poster` | `image-poster` |
| `square` | `Square` | `image-square` |
| `icon` | `Icon` | `image-icon` |

When a game has several images of a type, the one for a region the row's filename names wins, then one for the configured regions in order, then one with no region, then any other. When an image is missing, over the size cap, or is not a PNG, JPEG, WebP or GIF file whatever its name says, the next is tried, up to three per kind. Other image types are not stored.

Images come from the images server one at a time, a quarter of a second apart, at their original size capped at 32 MB, and are scaled down to `[scraper] max_image_size`. A rate-limited or maintenance reply is retried three times, waiting as long as `Retry-After` asks (at most a minute, five seconds when it does not say); a fourth rate-limited reply ends the run. Files are stored under the image folder as `launchbox/<system ID>/<game ID>/<kind>-<checksum>-<size>.<ext>`, recorded as `images://launchbox/...`, so a replaced image or a changed size downloads again. A file already on disk is reused unless the run is forced. An image that failed to download leaves the row's text written but the row not done, so the next run fetches it. Downloads stop when the image folder would drop below 500 MB free.

## RetroAchievements Behavior

`retroachievements` is a manual, downloading scraper backed by the [RetroAchievements](https://retroachievements.org) Web API. It supports fill-missing and metadata-only runs and covers every system with a RetroAchievements console.

### Login

The scraper needs the user's username and web API key, saved with `settings.auth.login` (provider `retroachievements`), which checks them against the server first. The login is stored in `auth.toml` under the base URL, reported by `settings.auth.status` and cleared with `settings.auth.unlink`. Without one the scraper refuses to start with `ErrNoLogin`.

The key travels as the `y=` query parameter, only to the configured server, over HTTPS or plain HTTP to localhost or a private address; a plain-HTTP public server makes the run refuse with `ErrInsecureServer`. It is never sent to the images server or on a redirect to another host, and never appears in a stored value, an error or a log. A refused key ends the run with `ErrBadLogin`, and the last result is kept for `settings.auth.status`. Nothing about the user's own progress is read or stored.

`[scraper.retroachievements] base_url` points the API requests at another server and `images_url` the image downloads, such as a test fake. Both must be `http` or `https`; the login is looked up under `base_url`.

### Requests

Requests go one at a time, one second apart. A rate-limited reply is retried three times, waiting as long as `Retry-After` asks (at most a minute, ten seconds when it does not say); a fourth refusal ends the run. Errors name the endpoint only.

Each system's game list, with every game's hashes (`API_GetGameList` with `h=1`), is kept as `retroachievements/gamelist-<console ID>.json` in Core's data folder and used for a week; a forced run fetches it again. When a fetch fails, a stored list is used whatever its age. A game's details (`API_GetGame`) are read once per run, however many files match it.

### Matching

1. The file's RetroAchievements hash, computed the way the rcheevos library RetroAchievements emulators use computes it: header skipping, N64 byte order, NDS code sections, the boot executable of a PlayStation, PlayStation 2, PSP, Sega CD, Saturn or Neo Geo CD disc, and so on. Arcade sets are hashed by file name. Files are hashed during the scrape, never during indexing. A hash reads at most 64 MB of a file, or of a file on a disc, except where the disc table below gives another limit (PlayStation 3, Wii). The hash is stored as `property:hash-retroachievements`, with `hash-retroachievements-stat` recording the size and modification time it was computed for, and reused while they match. A file whose hash reads other files (a playlist's disc, a cue sheet's or GDI file's tracks, a PS3 executable's `PARAM.SFO`) records theirs too. Resource-constrained platforms (MiSTer) skip hashing except for arcade sets.

Disc images are read through the track rcheevos reads for the console, from a cue sheet (any track, across one file or several, with its sessions), a GDI file, a CHD or a bare `.iso`, `.bin` or `.img` image, which has only track 1:

| Console | What is hashed | Formats |
|---|---|---|
| PC Engine CD | The first data track's boot header and program, or a GameExpress disc's `BOOT.BIN` | `.cue`, `.chd`, `.m3u` |
| PC-FX | The boot header and program on the largest data track, else track 2, else as a PC Engine CD | `.cue`, `.chd`, `.m3u` |
| 3DO | The Opera volume header and `LaunchMe` | track 1 of any image, `.m3u` |
| Dreamcast | `IP.BIN` and the boot file it names, from track 3 or the first data track, the boot file perhaps on the last track | `.gdi`, `.cue`, `.m3u` |
| FM Towns | CDs: the `.EXP` and `.EXE` files and `AUTOEXEC.BAT` in path order, else the first megabyte of an `IPL4` boot disc. Floppies (`.hdm`, `.d88`, a `.bin` under 2 MB): the whole file | track 1 of any image, `.m3u` |
| Jaguar CD | The boot code named by the header on the first track of the second session; homebrew's game on track 2 | `.cue` with `REM SESSION` lines |
| PlayStation 3 | `PS3_GAME/PARAM.SFO` and `PS3_GAME/USRDIR/EBOOT.BIN` on the disc, or an `EBOOT.BIN` and the `PARAM.SFO` of its folder, each read whole up to 256 MB | `.iso`, `.chd`, `.m3u`, executables |
| Wii | The disc header, region and each non-update partition's title metadata and first 1024 encrypted clusters, or its boot executable on a decrypted image; a WiiWare `.wad`'s title metadata and contents | plain `.iso` and `.wad` images |

A CHD's tracks are placed the way MAME lays them out, with each track padded to a multiple of four frames and a pregap counted as stored only when its `PGTYPE` starts with `V`. As in RetroArch, the first data track of a CHD is its largest data track. A CHD has no sessions, so a Jaguar CD CHD has no hash, and a GD-ROM CHD's track metadata is not read, so a Dreamcast GD-ROM CHD has none either. A PC Engine CD, PC-FX, 3DO, Dreamcast, FM Towns or PlayStation 3 `.m3u` playlist is hashed by the first disc it names, as rcheevos does, when that disc is beside or below it.
2. When the hash matches nothing, or there is none, the exact title on the system, slugged the way the indexer slugs filenames. A title with no tilde label wins; a labelled title (`~Hack~ Title`) matches when it is the only one with that title. Two games with one title match neither. A subset (`Title [Subset - Bonus]`) is a separate achievement set and is never matched by title.

A file matched by title has the game's achievement set only when Core has no hash for it. A hashed file the game does not list is a dump the set does not support: it gets the game's facts and images but no `achievements` tag, count or points.

Some files have no hash here and match by title only: 3DS titles encrypted with the console's keys, DOS games served by a platform's source path, `.arduboy` archives, NDS, GameCube and disc images inside zips, CHD images on a filesystem that is not the host's own, Jaguar CD and Dreamcast GD-ROM CHDs, compressed Wii images (`.wbfs`, `.rvz`, `.ciso`), PlayStation, PlayStation 2, PSP, Sega CD, Saturn and Neo Geo CD cue sheets whose first track is audio, and `.m3u` playlists of other consoles.

DOS, Zeebo and 3DS files are hashed as rcheevos hashes them. A DOS game's hash is the directory of its zip (`.dosz` or `.zip`): each file's name, CRC-32 and size, after those of a parent `.dosz` the zip names, and with a `.dosc` overlay beside either; a changed overlay or parent makes the hash computed again. A Zeebo game is hashed from a zip of the game, or from its main module (`mod/<id>/<name>.mod`) with the manifest in the `mif` folder beside the `mod` folder. 3DS cartridge images, NCCH partitions, CIA titles, 3DSX homebrew and ELF files are hashed when their executable content is unencrypted or encrypted with the fixed all-zero key; content encrypted with the console's own keys, including every encrypted CIA, matches by title only, as Core carries no 3DS keys. A 3DS file inside a standalone zip is not hashed. DOS files, and Zeebo modules outside a zip, that a platform serves by source path are not hashed, as the files beside them cannot be read.

A row with no match is marked done and keeps its hash; a forced run tries again, and a row that matched before loses the RetroAchievements art that match stored. A match drops earlier RetroAchievements art only of the kinds it checked, so art of a kind taken off the media list, or whose download failed, stays. A row whose game details could not be read keeps its hash and stays pending.

### Field Mapping

| RetroAchievements | Stored as | Notes |
|---|---|---|
| `ID` | `MediaProperties: retroachievements-id` | |
| `NumAchievements` | `MediaTags: achievements:retroachievements`, `MediaProperties: retroachievements-count` | Only when the set has achievements and supports the file |
| `Points` | `MediaProperties: retroachievements-points` | As for the count |
| Title labels | `MediaTags: unlicensed:hack`, `release:homebrew`, `unfinished:proto`, `unfinished:demo`, `unlicensed`; `MediaTitleTags: genre:notagame:test` | `~Hack~`, `~Homebrew~`, `~Prototype~`, `~Demo~`, `~Unlicensed~`, and `~Test Kit~` as `notagame` and `notagame:test`. `~Z~` marks a retired game page: it writes nothing, and such a page is matched by hash only, never by title. Every Arduboy, WASM-4 and Uzebox game is `release:homebrew`, as RetroAchievements counts them |
| `Publisher`, `Developer` | `MediaTitleTags: publisher`, `developer` | `NormalizeCompanyName`, each name in a comma or slash list |
| `Genre` | `MediaTitleTags: genre`, `theme` | Through a genre table; Horror, Stealth and Sandbox are themes. Unlisted genres are reported as unmapped |
| `Released` | `MediaTitleTags: year` | |

### Media

`[scraper.retroachievements] media`, else `[scraper] media`, lists what is downloaded.

| Kind | RetroAchievements field | Property |
|---|---|---|
| `boxart` | `ImageBoxArt` | `image-boxart` |
| `titleshot` | `ImageTitle` | `image-titleshot` |
| `screenshot` | `ImageIngame` | `image-screenshot` |

Only `/Images/<id>.<png, jpg, gif or webp>` paths are fetched, from the images server, and the server's "no image" placeholders are skipped. Images are capped at 16 MB and scaled down to `[scraper] max_image_size`. Files are stored under the image folder as `retroachievements/<system ID>/<game ID>/<kind>-<image ID>-<size>.<ext>`, recorded as `images://retroachievements/...`, so a replaced image or a changed size downloads again. A file already on disk is reused unless the run is forced. Downloads stop when the image folder would drop below 500 MB free.

## SteamGridDB Behavior

`steamgriddb` is a manual, downloading scraper backed by the [SteamGridDB](https://www.steamgriddb.com) API. It fetches images only and writes no facts, tags or IDs. It supports fill-missing runs, refuses metadata-only runs, and covers every game system.

### Login

The scraper needs the user's own API key, from the SteamGridDB preferences page, saved with `settings.auth.login` (provider `steamgriddb`, the key as `password`), which checks it with one search first; any refusal, a 404 from a wrong base path included, fails the login. The key is stored in `auth.toml` under the base URL as a password with no username, so the installer and other HTTP clients never send it, reported by `settings.auth.status` and cleared with `settings.auth.unlink`. Without one the scraper refuses to start with `ErrNoLogin`. Only a password with no username is read as the key: a bearer token, an Online link or a username login for the same address is passed over, and when several keys apply the most specific address wins. `settings.auth.unlink` removes every key that applies and leaves those other logins.

The key travels in the `Authorization: Bearer` header, only to the configured server, over HTTPS or plain HTTP to localhost or a private address; a plain-HTTP public server makes the run refuse with `ErrInsecureServer`. A redirect to another host, or down to plain HTTP anywhere along the way, is refused rather than followed. An image download may only be redirected within the images server, on the same scheme. The key is never sent to the images server and never appears in a stored value, an error or a log. A refused key ends the run with `ErrBadLogin`, and the last result is kept for `settings.auth.status`.

`[scraper.steamgriddb] base_url` points the API requests at another server and `images_url` the image downloads, such as a test fake. Both must be `http` or `https` with no query or login; the key is looked up under `base_url`.

### Requests

Requests go one at a time, half a second apart. A rate-limited reply is retried three times, waiting as long as `Retry-After` asks (at most a minute, ten seconds when it does not say); a fourth refusal ends the run. Errors name the endpoint only. Each game lookup, title search and image list is asked once per run, however many files share it, and only the image lists a wanted kind needs are asked. Only the first page of each image list is read.

### Matching

1. A Steam launcher row's app ID (`steam://<app ID>/<name>`), else a `property:steam-id` another source stored on the file or its title, looked up with `/games/steam/<app ID>`.
2. A `property:steamgriddb-id` stored on the file or its title, looked up with `/games/id/<ID>`.
3. The exact title, searched with `/search/autocomplete/<title>` and compared slugged the way the indexer slugs filenames. When several results share the title, the row's `year` tag must pick exactly one; otherwise the row is a miss. A BIOS dump (`dump:bios`) is never searched for, since SteamGridDB lists consoles under their own names.

A file's own ID wins over its title's. An ID the server does not know falls through to the next step. A row with no match is marked done; a forced run tries again, and a row that matched before loses the SteamGridDB art that match stored. A match also drops earlier SteamGridDB art of the kinds it checked: those the game no longer has an image for, those it stored and those the server no longer has. Art of a kind taken off the media list, or whose download failed or was unusable, stays. A row whose lookups or image lists failed stays pending, and the run goes on with the next row.

### Media

`[scraper.steamgriddb] media`, else `[scraper] media`, lists what is downloaded. When neither is set the list is `poster`, `banner`, `fanart` and `wheel`, not the general default, whose kinds SteamGridDB does not have.

| Kind | SteamGridDB source | Property |
|---|---|---|
| `poster` | Grid, 600×900 | `image-poster` |
| `banner` | Grid, 920×430 | `image-banner` |
| `fanart` | Hero | `image-fanart` |
| `wheel` | Logo | `image-wheel` |
| `square` | Grid, 1024×1024 or 512×512 | `image-square` |
| `icon` | Icon | `image-icon` |

Image lists are asked for static images with no adult, humor or epilepsy flag, and the reply is checked again: a flagged image, one that is not PNG, JPEG or WebP, a grid in another size, or an address off the images server is skipped. The highest score wins, the lowest image ID on a tie. Grids in other sizes (460×215, 342×482) are not fetched. `square` and `icon` are not in the default list; add them to download them. A Windows `.ico` icon is not a static image type and is skipped.

Images are capped at 32 MB and scaled down to `[scraper] max_image_size`. Files are stored under the image folder as `steamgriddb/<system ID>/<game ID>/<kind>-<image ID>-<size>.<ext>`, recorded as `images://steamgriddb/...`, so a replaced image or a changed size downloads again. A file already on disk is reused unless the run is forced. A file that is not a static PNG, JPEG or WebP image, whatever the list said, is skipped and the earlier image of that kind kept. An image the server no longer has is skipped; any other failed download keeps the row pending with the images that did arrive. Downloads stop when the image folder would drop below 500 MB free.

## VPS Behavior

`vps` is a manual, downloading scraper backed by the [Virtual Pinball Spreadsheet](https://virtualpinballspreadsheet.github.io) database. It supports fill-missing and metadata-only runs and covers the `Pinball` system.

`[scraper.vps] base_url` points the database download at another server and `images_url` the image downloads, such as a test fake. Both must be `http` or `https`. A redirect off the configured server is refused rather than followed, and a login in either address never appears in a stored value, an error or a log.

### Database File

The whole database is one JSON file, `db/vpsdb.json` under the base URL, with a change stamp in `lastUpdated.json`. It is kept as `vps/vpsdb.json` in Core's data folder with the stamp beside it, and read once per run, when the first row needs it. Each run reads the server's stamp; an unchanged stamp keeps the stored copy, and a forced run downloads it again. A download is capped at 128 MB, must leave that much plus 500 MB free, and is written beside the stored copy and parsed before it replaces it, so a broken download never replaces a good copy. When the server cannot be reached or the download fails, a stored copy is used as it is; with none, the run fails. A stored copy that cannot be read is downloaded again.

Requests go one at a time, a fifth of a second apart. A rate-limited reply is retried three times, waiting as long as `Retry-After` asks (at most a minute, ten seconds when it does not say); a fourth ends the run. A server error or maintenance reply fails that request only.

### Matching

A row matches, in order:

1. a stored `vps-id` property, the file's own before its title's, naming a game in the database;
2. the name, manufacturer and year in the file name, or in a virtual path's name such as a PinUP Popper game's, written the way virtual pinball tables are named, such as `Attack from Mars (Bally 1995) VPW 2.0.vpx`;
3. the title's name with the row's year tag and one of its developer tags.

Names match by slug, manufacturers by their normalized company name, and the year exactly. A key two games share matches neither, and a title alone never matches, because many tables share a name. A row that does not match is marked done, and withdraws the IDs and VPS art an earlier match stored; only a forced run looks at it again. A fill-missing run looks at every row, marked or not, and keeps what an earlier match stored when a row no longer matches.

### Field Mapping

| VPS field | Destination | Notes |
|---|---|---|
| `id` | `MediaProperties: vps-id` | |
| `ipdbUrl` | `MediaProperties: ipdb-id` | The machine number of an `ipdb.org` link; any other link stores nothing |
| `year` | `MediaTitleTags: year` | |
| `players` | `MediaTitleTags: players` | Counts with no canonical value are reported as unmapped |
| `manufacturer` | `MediaTitleTags: developer` | `Original`, a table made for virtual pinball, writes `MediaTags: release:homebrew` instead |
| (every table) | `MediaTitleTags: genre` | `parlor:pinball` and `parlor` |
| `type` | `MediaTitleTags: pinball` | `EM` electromechanical, `SS` solid state, `PM` mechanical, `DG` digital only |
| `MPU` | `MediaTitleTags: arcadeboard` | Board names map onto `arcadeboard` values; `Intel Celeron`, a PC, has none |
| `designers` | `MediaTitleTags: designer` | Normalized person names, the raw name kept as the label |
| `theme` | `MediaTitleTags: theme`, `based`, `art`, `pinball`, `genre`, `search`, `designer` | See below |

Themes the vocabulary names map onto `theme` with their parent. A few stand for several themes (`Las Vegas` is `theme` Las Vegas and Gambling). Source themes map onto `based` (`Movie`, `TV Show`, `Video Game`, `Comics`, `Licensed Theme`), psychedelic art onto `art:psychedelic`, `Flipperless` and `Bagatelle` onto `pinball:flipperless`, test and tutorial tables onto a not-a-game genre, and themes that name a table's designer onto `designer`. `Pinball`, which is every table, is dropped, as is any theme with no mapping.

The write carries everything VPS knows about a game, so the tags it stores are claimed for `vps` and earlier ones it no longer reports are withdrawn.

### Media

`[scraper.vps] media`, else `[scraper] media`, lists what is downloaded; the default is `marquee` and `screenshot`.

| Kind | VPS image | Property |
|---|---|---|
| `marquee` | The game's backglass image, else the newest backglass file's | `image-marquee` |
| `screenshot` | The newest playfield image of the row's table format (`.vpx`, `.fpt` and so on), else of any format | `image-screenshot` |

VPS has no cover art and lists wheel images without addresses, so no other kind is fetched. Only the file name is taken from the database: an image is always fetched from the configured images server, and a name that is not a plain `webp`, `png` or `jpg` file name is skipped. Images are capped at 32 MB, must be PNG, JPEG or WebP, and are scaled down to `[scraper] max_image_size`. Files are stored under the image folder as `vps/<system ID>/<game ID>/<kind>-<file name>-<size>.<ext>`, with the server file name's dot a dash, recorded as `images://vps/...`, so a replaced image or a changed size downloads again. A file already on disk is reused unless the run is forced. An image the server no longer has withdraws the earlier art of its kind, while a file name that is skipped keeps it; an image that failed to download leaves the row's text written but the row not done, so the next run fetches it. Downloads stop when the image folder would drop below 500 MB free.

## Kodi Behavior

`kodi` reads the Kodi library the Kodi launchers index: films (`kodi-movie://`), TV shows (`kodi-show://`), episodes (`kodi-episode://`), songs (`kodi-song://`), albums (`kodi-album://`) and artists (`kodi-artist://`). The server and login are the Kodi launcher's settings; no scraper setting names them. It runs after every index that read Kodi's library, at the library-server step, and can be run by hand. It supports fill-missing and metadata-only runs.

### Matching

Each row's path carries its Kodi library ID, so a match is exact. Each library section is read once per run with every field the mapping needs, a page at a time; there are no per-item requests. Rows in the same systems that Kodi does not own, such as music files indexed from disk, are left alone. A row whose item the server no longer has is skipped for the index to drop. A fill-missing run skips a section whose items (a digest of each item's reply) and library revision are as its last completed run left them, so an edit in Kodi is read on the next run.

A server that cannot be reached ends the run with a log line rather than an error: indexing queues this scraper whenever Kodi's library was read, and a Kodi that has since closed is not a fault in Core. Errors and stored paths never carry the server's login.

### Field Mapping

Text goes on the title; streams and artwork go on the file.

| Kodi | Stored as | Notes |
|---|---|---|
| `plot`, album and artist `description` | `MediaTitleProperties: description` | At most 4000 bytes |
| `tagline` | `MediaTitleProperties: tagline` | Films |
| `runtime` | `MediaTitleProperties: runtime` | Whole minutes |
| `year`, else `premiered`; episode `firstaired` | `MediaTitleTags: year` | |
| `genre` (films and shows) | `MediaTitleTags: filmgenre` | Unlisted genres are dropped and counted |
| `genre` (music) | `MediaTitleTags: musicgenre`, else `musicstyle` | AllMusic genres and their aliases (`Rock` is `pop-rock`); any other genre is a style. Album and artist `style` is `musicstyle` |
| `mood`, album `theme` | `MediaTitleTags: musicmood`, `musictheme` | Unlisted values are dropped and counted |
| `mpaa` | `MediaTitleTags: agerating` | `tags.ParseCertification`; a rating with no country is read as US |
| `rating`, else the default entry of `ratings` | `MediaTitleTags: rating` | Out of 10, times 10 |
| `ratings` from Metacritic, else Rotten Tomatoes (all critics, then top critics) | `MediaTitleTags: criticrating` | Times 10 |
| `director`, `writer` | `MediaTitleTags: director`, `writer` | `NormalizePersonName`, the source spelling as the label |
| `cast` | `MediaTitleTags: cast`, `MediaTitleProperties: cast` | Tags for the first 15 by billing order; the property lists the whole billed cast, one name per line, up to 8000 bytes. Roles and photos are dropped |
| `studio`, album `albumlabel` | `MediaTitleTags: credit` | `NormalizeCompanyName` |
| `country` | `MediaTitleTags: country` | ISO codes and English names |
| `artist`, `albumartist`, `album` | `MediaTitleTags: artist`, `albumartist`, `album` | An album's artists are its album artists |
| `uniqueid` `tmdb`, `imdb`, `tvdb`, `anidb`, `tvmaze` | `MediaTitleProperties: tmdb-id`, `imdb-id`, `tvdb-id`, `anidb-id`, `tvmaze-id` | Only well-formed IDs |
| `musicbrainztrackid`, `musicbrainzalbumid`, first `musicbrainzartistid` | `MediaTitleProperties: musicbrainz-id` | Lower case |
| `streamdetails.video` (the first) | `MediaTags: resolution`, `hdr`, `videocodec` | |
| `streamdetails.audio` | `MediaTags: audiochannels`, `audiocodec`, `audiolang` | Kodi gives only a channel count: layouts for 1, 2, 6, 7 and 8 channels; 3, 4 and 5 are each two layouts (3.0 or 2.1) and are dropped and counted, as are other counts. Codecs by FFmpeg's names (`dca` is `dts`, `dtshd_ma` is `dtshd`, every `pcm_*` is `pcm`). `und` is not a language |
| `streamdetails.subtitle` | `MediaTags: subtitle` | |

An episode also gets its show's `filmgenre`, `credit` and `agerating`. An episode's season and episode numbers and a song's track and disc numbers are `season`, `episode`, `track` and `disc` media tags; Kodi's episode labels have no SxxEyy for the indexer to read them from, and a 0 (unknown, or a special's season) writes nothing. A movie's set is its `collection` (TMDb's " Collection" suffix is dropped). A movie's or show's `originaltitle` is its `original-title` property when it differs from the title, and its `trailer` its `trailer` property when it is an https address; a YouTube add-on address becomes a YouTube watch address, and local, share and other add-on paths are dropped. A show's `status` is its `showstatus`; Kodi sends it, and a show's trailer, only from JSON-RPC 14 (Kodi 22), so they are asked for only of such a server. An album's MusicBrainz types (`type`, else `releasetype`, plus `compilation`) are its `albumtype`. A song's `displaycomposer` names its `composer`s. Kodi's own tags, vote counts, a song's comment and length and artists' dates are not stored.

### Media

`[scraper.kodi] media`, else `[scraper] media`, lists what is downloaded. Kodi has its own default, poster, fanart, wheel, thumbnail and box art, since films, shows and albums are shown by those rather than by the screenshots the shared default asks for.

| Kind | Kodi art | Property |
|---|---|---|
| `poster` | `poster`, else `keyart`; episodes `season.poster`, else `tvshow.poster` | `image-poster` |
| `fanart` | `fanart`; episodes `tvshow.fanart`; songs and albums fall back to `artist.fanart` | `image-fanart` |
| `wheel` | `clearlogo`; episodes `tvshow.clearlogo` | `image-wheel` |
| `banner` | `banner` | `image-banner` |
| `clearart` | `clearart` | `image-clearart` |
| `physical` | `discart` | `image-physical` |
| `thumbnail` | an episode's still, an artist's photo | `image-thumbnail` |
| `boxart` | album cover; songs `thumb`, else `album.thumb` | `image-boxart` |
| `boxartback`, `boxartside` | album `back`, `spine` | `image-boxartback`, `image-boxartside` |
| `boxart3d` | album `3dcase` | `image-boxart3d` |
| `landscape` | `landscape` (wide art with the title on it) | `image-landscape` |

Images come from the server's `/image/` endpoint at their original size, capped at 16 MB, and are scaled down to `[scraper] max_image_size`. Each art reference is stored once per server as `kodi/<server>/<xx>/<digest>-<size>.<ext>`, where `<server>` is a digest of the server URL and `<digest>` one of the art reference, and recorded as `images://kodi/...`; every episode of a show and every song of an album shares one file. A file already on disk is reused unless the run is forced. Art the server no longer has is skipped and the row is done; art that failed to download leaves the row's text written but the row not done, so the next run fetches it. Downloads stop when the image folder would drop below 500 MB free or the server stops answering.

## Jellyfin Behavior

`jellyfin` reads the Jellyfin library the Jellyfin launchers index: films (`jellyfin-movie://`), TV shows (`jellyfin-show://`), episodes (`jellyfin-episode://`), songs (`jellyfin-song://`), albums (`jellyfin-album://`) and artists (`jellyfin-artist://`). The server and its access token are the Jellyfin launcher's settings and link; no scraper setting names them. It runs after every index that read Jellyfin's library, at the library-server step, and can be run by hand. It supports fill-missing and metadata-only runs.

### Matching

Each row's path carries its Jellyfin item ID, so a match is exact; IDs are compared without dashes and in lower case, since Jellyfin writes the same ID both ways. Each library section is read once per run with every field the mapping needs, a page at a time; there are no per-item requests. Episodes also read the series list once, for what they share with their series. Rows in the same systems that Jellyfin does not own are left alone. A row whose item the server no longer has is skipped for the index to drop. A fill-missing run skips a section whose items (a digest of each item's reply, and for episodes of every series) are as its last completed run left them, so an edit in Jellyfin is read on the next run.

A server that cannot be reached, or that is no longer set or linked, ends the run with a log line rather than an error, as the launcher's scanner passes it over. A server that refuses the stored token ends the run with an error, since the user has to link it again. The token is sent only in a request header; errors and stored paths never carry it.

### Field Mapping

Text goes on the title; streams and artwork go on the file.

| Jellyfin | Stored as | Notes |
|---|---|---|
| `Overview` | `MediaTitleProperties: description` | At most 4000 bytes |
| first of `Taglines` | `MediaTitleProperties: tagline` | Films and shows |
| `RunTimeTicks` | `MediaTitleProperties: runtime` | Films, shows and episodes; whole minutes |
| `ProductionYear`, else `PremiereDate`; episode `PremiereDate` | `MediaTitleTags: year` | |
| `Genres` (films, shows, episodes) | `MediaTitleTags: filmgenre` | Unlisted genres are dropped and counted |
| `Genres` (music) | `MediaTitleTags: musicgenre`, else `musicstyle` | As Kodi's music genres |
| `OfficialRating` | `MediaTitleTags: agerating` | `tags.ParseCertification`; reads Jellyfin's country-led form (`AU-MA 15+`, `GB-15`), and a rating with no country is read as US |
| `CommunityRating` | `MediaTitleTags: rating` | Out of 10, times 10 |
| `CriticRating` | `MediaTitleTags: criticrating` | Out of 100 |
| `People` of type `Director`, `Writer` | `MediaTitleTags: director`, `writer` | `NormalizePersonName`, the source spelling as the label |
| `People` of type `Actor`, `GuestStar` | `MediaTitleTags: cast`, `MediaTitleProperties: cast` | As Kodi's cast; Jellyfin lists people in billing order |
| `Studios` (an album's are its record labels) | `MediaTitleTags: credit` | `NormalizeCompanyName` |
| `ProductionLocations` | `MediaTitleTags: country` | ISO codes and English names |
| `Artists`, `AlbumArtists`, `Album`; an album's and artist's `Name` | `MediaTitleTags: artist`, `albumartist`, `album` | |
| `ProviderIds` `Tmdb`, `Imdb`, `Tvdb`, `AniDB`, `TvMaze` | `MediaTitleProperties: tmdb-id`, `imdb-id`, `tvdb-id`, `anidb-id`, `tvmaze-id` | Any case; only well-formed IDs. TVRage IDs are not stored: the service closed in 2015 |
| `ProviderIds` `MusicBrainzTrack`, `MusicBrainzAlbum`, `MusicBrainzArtist` | `MediaTitleProperties: musicbrainz-id` | Lower case |
| `MediaStreams` video (the first) | `MediaTags: resolution`, `hdr`, `videocodec` | `Codec`; `VideoRangeType`; a Dolby Vision file with an HDR10, HDR10+ or HLG layer gets both |
| `MediaStreams` audio | `MediaTags: audiochannels`, `audiocodec`, `audiolang` | `ChannelLayout` (`stereo`, `2.1`, `5.1(side)`) names the layout, which tells 2.1 from 3.0; without it, as Kodi's audio streams. A `dts` track with a DTS-HD `Profile` (`DTS-HD MA`) is `dtshd` |
| `MediaStreams` subtitle | `MediaTags: subtitle` | |

An episode also gets its series' `filmgenre`, `credit` and `agerating`; its season and episode numbers come from the SxxEyy in its indexed name. A song's `IndexNumber` and `ParentIndexNumber` are its `track` and `disc` media tags. A film's TMDb collection is its `collection`: a film names it only by ID (`ProviderIds` `TmdbCollection`), so one listing of the library's collections names it, and a collection with no TMDb ID is not matched. `OriginalTitle`, the first https `RemoteTrailers` address and a series' `Status` are stored as for Kodi. `Producer` and `Composer` people are `producer` and `composer`; other crew is not stored. Jellyfin's `Tags` (mostly TMDb keywords), air days, vote counts and a song's length are not stored.

### Media

`[scraper.jellyfin] media`, else `[scraper] media`, lists what is downloaded. Jellyfin has the same default as Kodi: poster, fanart, wheel, thumbnail and box art.

| Kind | Jellyfin image | Property |
|---|---|---|
| `poster` | `Primary`; episodes the series' `Primary` | `image-poster` |
| `fanart` | the first `Backdrop`; episodes, songs and albums fall back to their parent's | `image-fanart` |
| `wheel` | `Logo`; episodes fall back to the series' | `image-wheel` |
| `banner` | `Banner` | `image-banner` |
| `clearart` | `Art`; episodes fall back to the series' | `image-clearart` |
| `physical` | `Disc` | `image-physical` |
| `thumbnail` | an episode's `Primary`, an artist's `Primary` | `image-thumbnail` |
| `boxart` | an album's `Primary`; songs their own `Primary`, else the album's; a film's `Box` | `image-boxart` |
| `screenshot` | a film's `Screenshot` | `image-screenshot` |
| `boxartback` | an album's `BoxRear` | `image-boxartback` |

A film's or series' `Thumb` is its `landscape` art (`image-landscape`). `Menu` images are not stored. Images come from the server's `/Items/<id>/Images/<type>/<index>` endpoint, which scales them to fit `[scraper] max_image_size` and re-encodes them at quality 90 before sending; a reply is capped at 16 MB, and anything still larger than the setting is scaled down after download. Each image reference (item, type, index and image tag) is stored once per server as `jellyfin/<server>/<xx>/<digest>-<size>.<ext>`, recorded as `images://jellyfin/...`; every episode of a series and every song of an album shares one file, and a changed image gets a new tag and so a new file. A file already on disk is reused unless the run is forced. Art the server no longer has is skipped and the row is done; art that failed to download leaves the row's text written but the row not done, so the next run fetches it. Downloads stop when the image folder would drop below 500 MB free or the server stops answering.

## Plex Behavior

`plex` reads the Plex library the Plex launchers index: films (`plex-movie://`), TV shows (`plex-show://`), episodes (`plex-episode://`), songs (`plex-song://`), albums (`plex-album://`) and artists (`plex-artist://`). The server and its token are the Plex launcher's settings and link; no scraper setting names them. It runs after every index that read Plex's library, at the library-server step, and can be run by hand. It supports fill-missing and metadata-only runs.

### Matching

Each row's path carries its Plex rating key, so a match is exact. Each library section is listed a page at a time, then its items' full metadata is read in batches of 100 rating keys, since a listing shortens tag lists and leaves out streams and the image list; there are no per-item requests. Songs are too many to read in full and are taken from the listing, with what they share from their album. Episodes also read the show list once, and songs the album list, for what they share. Rows in the same systems that Plex does not own are left alone. A row whose item the server no longer has is skipped for the index to drop, as are the "Various Artists" placeholders. A fill-missing run skips a system whose items (a digest of each item's reply, and for episodes and songs of every show or album) are as its last completed run left them, so an edit in Plex is read on the next run.

A server that cannot be reached, or that refuses a request because Core holds no token for it, ends the run with a log line rather than an error, as the launcher's scanner passes it over. A server that refuses the stored token while the library is read ends the run with an error, since the user has to link Plex again; a refusal while artwork downloads only stops the downloads, and those rows are tried again on the next run. The token is sent only in the `X-Plex-Token` request header; errors and stored paths never carry it.

### Field Mapping

Text goes on the title; streams and artwork go on the file.

| Plex | Stored as | Notes |
|---|---|---|
| `summary` | `MediaTitleProperties: description` | At most 4000 bytes |
| `tagline` | `MediaTitleProperties: tagline` | Films and shows |
| `duration` | `MediaTitleProperties: runtime` | Films, shows and episodes; whole minutes |
| `year`, else `originallyAvailableAt`; an episode's `originallyAvailableAt`, else `year` | `MediaTitleTags: year` | Songs take their album's |
| `Genre` (films, shows) | `MediaTitleTags: filmgenre` | Unlisted genres are dropped and counted |
| `Genre` (albums, artists) | `MediaTitleTags: musicgenre`, else `musicstyle` | As Kodi's music genres |
| `Style` | `MediaTitleTags: musicstyle` | Free text |
| `Mood` | `MediaTitleTags: musicmood` | Unlisted moods are dropped and counted |
| `contentRating` | `MediaTitleTags: agerating` | `tags.ParseCertification`; Plex's `gb/15` form is read as `GB-15`, and a rating with no country is read as US |
| `audienceRating` | `MediaTitleTags: rating` | Out of 10, times 10 |
| `rating` | `MediaTitleTags: criticrating` when `ratingImage` is Rotten Tomatoes', else `rating` when there is no `audienceRating` | Out of 10, times 10 |
| `Director`, `Writer` | `MediaTitleTags: director`, `writer` | `NormalizePersonName`, the source spelling as the label |
| `Role` | `MediaTitleTags: cast`, `MediaTitleProperties: cast` | As Kodi's cast; Plex lists roles in billing order |
| `studio` (an album's is its record label) | `MediaTitleTags: credit` | `NormalizeCompanyName` |
| `Country` | `MediaTitleTags: country` | ISO codes and English names |
| a song's `originalTitle`, else `grandparentTitle`; its `grandparentTitle`, `parentTitle`; an album's `parentTitle`, `title`; an artist's `title` | `MediaTitleTags: artist`, `albumartist`, `album` | Plex sets a song's own artist only when it differs from the album's |
| `Guid` `tmdb://`, `imdb://`, `tvdb://`, `anidb://`, `tvmaze://` | `MediaTitleProperties: tmdb-id`, `imdb-id`, `tvdb-id`, `anidb-id`, `tvmaze-id` | Any case; only well-formed IDs |
| `Guid` `mbid://` | `MediaTitleProperties: musicbrainz-id` | Lower case |
| first `Media` version, first `Part`, the first video `Stream` | `MediaTags: resolution`, `hdr`, `videocodec` | `colorTrc` `smpte2084` is HDR10, or HDR10+ when the stream's display title says so, and `arib-std-b67` is HLG; `DOVIPresent` is Dolby Vision, with HDR10 or HLG by `DOVIBLCompatID`. A file Plex has not analysed takes the version's `width` and `height` |
| audio `Stream`s | `MediaTags: audiochannels`, `audiocodec`, `audiolang` | `languageCode`, else `languageTag`; `audioChannelLayout` names the layout, as Jellyfin's `ChannelLayout` does. A `dca` track with profile `ma` or `hra` is `dtshd`. Films and episodes only, from the first part of the first version |
| subtitle `Stream`s | `MediaTags: subtitle` | Films and episodes only, from the first part of the first version |

When its show is in the library, an episode also gets the show's `filmgenre`, `credit`, `agerating` and `country`, and its own `contentRating` only when the show has none; otherwise it keeps its own `contentRating`. When its album is in the library, a song also gets the album's `musicgenre`, `musicstyle`, `musicmood`, `year` and `credit`, and its own `year` only when the album has none; otherwise it keeps its own `year`. A track's `index` and `parentIndex` are its `track` and `disc` media tags, and an episode's season and episode numbers come from the SxxEyy in its indexed name. A film's `editionTitle` is an `edition` media tag when it names a known edition (Director's Cut, Anniversary, Collector's, Remastered, Ultimate, Special, Limited, Deluxe, Complete); any other edition is reported as unmapped. An artist's `Country` is its `country`. Films, shows, albums and artists get their `Collection`s as `collection`; a film's or show's `originalTitle` is its `original-title` (a song's `originalTitle` is its artist); `Producer`s are `producer`; a show's `network` is a `credit`; an album's `Format` and `Subformat` are its `albumtype`. Plex labels, a song's length and its own genres and moods, character names, other crew, similar artists, other versions and files of an item and viewing state are not stored; Plex sends no vote counts.

### Media

`[scraper.plex] media`, else `[scraper] media`, lists what is downloaded. Plex has the same default as Kodi: poster, fanart, wheel, thumbnail and box art.

| Kind | Plex image | Property |
|---|---|---|
| `poster` | a film's or show's `thumb`; episodes the show's `grandparentThumb` | `image-poster` |
| `fanart` | `art`; episodes fall back to the show's `grandparentArt`, songs to the artist's | `image-fanart` |
| `wheel` | the `clearLogo` of the image list; an episode's is its show's | `image-wheel` |
| `banner` | `banner` | `image-banner` |
| `thumbnail` | an episode's `thumb`, an artist's `thumb` | `image-thumbnail` |
| `boxart` | an album's `thumb`; songs their own `thumb`, else the album's `parentThumb` | `image-boxart` |

A film's or show's `backgroundSquare` image is its `square` art (`image-square`), which is not in the default list. Theme music is not stored: no Zaparoo client plays it. An image reference must be a server image path, `/library/metadata/<key>/<thumb|art|banner|clearLogo|squareArt>/<version>`; any other value is ignored and never requested. Images come through the server's `/photo/:/transcode` endpoint, which scales them to fit `[scraper] max_image_size` without enlarging them; logos are asked for as PNG to keep their transparency. A reply is capped at 16 MB, and anything still larger than the setting is scaled down after download. Each image path is stored once per server as `plex/<server>/<xx>/<digest>-<size>.<ext>`, recorded as `images://plex/...`; every episode of a show and every song of an album shares one file, and a changed image gets a new version in its path and so a new file. A file already on disk is reused unless the run is forced. Art the server no longer has is skipped and the row is done; art that failed to download leaves the row's text written but the row not done, so the next run fetches it. Downloads stop when the image folder would drop below 500 MB free or the server stops answering or refuses the token.
