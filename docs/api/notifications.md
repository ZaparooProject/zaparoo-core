# Notifications

Notifications are sent from the server to connected clients to inform them of events.

## Readers

### readers.added

A new reader was connected to the server.

#### Response

| Key       | Type    | Required | Description                          |
| :-------- | :------ | :------- | :----------------------------------- |
| connected | boolean | Yes      | Whether the reader is connected.     |
| driver    | string  | Yes      | Driver type for the reader.          |
| path      | string  | Yes      | System path or identifier of reader. |

### readers.removed

A connected reader was disconnected from the server.

#### Response

| Key       | Type    | Required | Description                          |
| :-------- | :------ | :------- | :----------------------------------- |
| connected | boolean | Yes      | Whether the reader is connected.     |
| driver    | string  | Yes      | Driver type for the reader.          |
| path      | string  | Yes      | System path or identifier of reader. |

### readers.tokens

The card resting on a reader changed: a card was placed on it, swapped for another or lifted off, or the reader was disconnected with a card on it. Sent for readers that report removal, in every scan mode, including [track](../scan-behavior.md#track-mode) readers whose cards never become the active token. Reading the same card again sends nothing. Use the `readers` method for the card on each reader now.

#### Response

| Key      | Type   | Required | Description                                                                 |
| :------- | :----- | :------- | :-------------------------------------------------------------------------- |
| readerId | string | Yes      | ID of the reader.                                                           |
| token    | object | No       | The card now on the reader, in the shape of `tokens.added`. Absent when the reader is empty. Token contents are redacted as in the `tokens` method. |

## Tokens

### tokens.added

A token was detected by a connected reader. Token contents are redacted as in the `tokens` method.

#### Response

| Key      | Type   | Required | Description                                    |
| :------- | :----- | :------- | :--------------------------------------------- |
| type     | string | Yes      | Type of token (e.g., "nfc", "barcode").        |
| uid      | string | Yes      | Unique identifier of the token.                |
| text     | string | No       | Text data associated with the token.           |
| data     | string | No       | Raw binary data of the token (base64 encoded). |
| scanTime | string | Yes      | ISO 8601 timestamp when token was scanned.     |
| readerId | string | No       | ID of the reader that scanned the token.       |
| traits   | object | No       | Traits of a recognised toy-to-life figure. See [toy traits](../scan-behavior.md#toy-traits). |

### tokens.staged

A token was staged by the launch guard and is waiting for confirmation. Sent when launch guard is enabled and media is currently playing.

#### Response

| Key      | Type   | Required | Description                                    |
| :------- | :----- | :------- | :--------------------------------------------- |
| type     | string | Yes      | Type of token (e.g., "nfc", "barcode").        |
| uid      | string | Yes      | Unique identifier of the token.                |
| text     | string | No       | Text data associated with the token.           |
| data     | string | No       | Raw binary data of the token (base64 encoded). |
| scanTime | string | Yes      | ISO 8601 timestamp when token was scanned.     |
| traits   | object | No       | Traits of a recognised toy-to-life figure. See [toy traits](../scan-behavior.md#toy-traits). |

### tokens.staged.ready

A staged token's delay period has expired and is now ready for confirmation. Sent when launch guard delay is configured and the mandatory waiting period completes.

#### Response

| Key      | Type   | Required | Description                                    |
| :------- | :----- | :------- | :--------------------------------------------- |
| type     | string | Yes      | Type of token (e.g., "nfc", "barcode").        |
| uid      | string | Yes      | Unique identifier of the token.                |
| text     | string | No       | Text data associated with the token.           |
| data     | string | No       | Raw binary data of the token (base64 encoded). |
| scanTime | string | Yes      | ISO 8601 timestamp when token was scanned.     |
| traits   | object | No       | Traits of a recognised toy-to-life figure. See [toy traits](../scan-behavior.md#toy-traits). |

### tokens.removed

The active token, the last one scanned, was removed from its reader, or that reader failed. Lifting a card off a different reader does not send it: the active token is still resting on its own reader. Use the `tokens` method for every card on a reader. A card on a [track](../scan-behavior.md#track-mode) reader is never the active token, so placing or lifting one sends `readers.tokens` instead.

#### Response

The token that was active, in the shape of `tokens.added`, including the `readerId` of the reader it was on. Older versions sent `null`.

### cards.arcade

An arcade card stored on a Zaparoo card changed state. An emulated arcade game, such as
Initial D, saves the player's card while it is played. Core writes it straight back
when the Zaparoo card is still on the reader, and otherwise keeps it until that card is
tapped again.

| State     | Meaning                                                                                       |
| :-------- | :-------------------------------------------------------------------------------------------- |
| `pending` | The game saved the card and the Zaparoo card is not on the reader. The next tap writes it.    |
| `saved`   | The card was written to the Zaparoo card.                                                     |
| `failed`  | The card could not be loaded, inserted or written. `message` says why.                        |

#### Response

| Key      | Type   | Required | Description                                                |
| :------- | :----- | :------- | :--------------------------------------------------------- |
| state    | string | Yes      | `pending`, `saved` or `failed`.                            |
| game     | string | No       | The games the card belongs to, such as `Initial D`.        |
| readerId | string | No       | ID of the reader the Zaparoo card was scanned on.          |
| message  | string | No       | Why a `failed` card failed; never holds a path or card data. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "cards.arcade",
  "params": {
    "state": "pending",
    "game": "Initial D"
  }
}
```

### tokens.modifiers

The set of active launch modifiers changed: one was armed, applied, expired or lifted, or its reader disconnected. Carries the full current list, so clients can replace their copy.

#### Response

| Key       | Type   | Required | Description |
| :-------- | :----- | :------- | :---------- |
| modifiers | object[] | Yes    | Every active modifier, empty when none remain. Each entry is a [launch modifier object](./methods.md#launch-modifier-object). |

## UI

### ui.changed

Authoritative global UI state changed. Sent when event opens, updates, is replaced, or resolves. Clients should replace local event snapshot with `events` from newest revision rather than applying incremental patches.

Host platform and all connected clients may render same event in parallel. First valid response wins. A terminal update removes event from `events` and describes it in `resolved`, instructing every renderer to close.

`ui.changed` is latest-wins coalescible. Clients that reconnect or suspect missed notifications should query [`ui`](./methods.md#ui).

#### Parameters

| Key      | Type   | Required | Description |
| :------- | :----- | :------- | :---------- |
| revision | number | Yes      | Monotonic revision of process-wide UI state shared across clients. Ignore older values. |
| events   | object[] | Yes    | Complete active event snapshot. Initial implementation contains zero or one event. |
| resolved | object[] | Yes    | Terminal resolutions associated with this transition. |

Event and resolution fields are defined under [`ui`](./methods.md#ui-event-object) and [`ui.respond`](./methods.md#ui-resolution-object).

#### Picker opened

```json
{
  "jsonrpc": "2.0",
  "method": "ui.changed",
  "params": {
    "revision": 12,
    "events": [
      {
        "id": "68bb6f25-dbd4-46a0-a3ac-e4fb54928ac2",
        "kind": "picker",
        "title": "Favorites",
        "choices": [
          {
            "id": "e88560a7-76bb-4ab4-a914-da4be745778d",
            "label": "Game One",
            "media": {"system": "SNES", "path": "/media/fat/games/SNES/Game One.sfc", "name": "Game One"}
          },
          {"id": "ce99379a-b803-4489-9da4-e752e96471e9", "label": "Game Two"}
        ],
        "selectedChoiceId": "e88560a7-76bb-4ab4-a914-da4be745778d",
        "dismissible": true,
        "createdAt": "2026-07-16T12:00:00Z",
        "expiresAt": "2026-07-16T12:00:30Z"
      }
    ],
    "resolved": []
  }
}
```

#### Picker resolved

```json
{
  "jsonrpc": "2.0",
  "method": "ui.changed",
  "params": {
    "revision": 13,
    "events": [],
    "resolved": [
      {
        "id": "68bb6f25-dbd4-46a0-a3ac-e4fb54928ac2",
        "outcome": "selected",
        "choiceId": "ce99379a-b803-4489-9da4-e752e96471e9"
      }
    ]
  }
}
```

### ui.updated

The work behind the active UI event made progress, such as a download behind a loader. Carries the whole event as it now stands, with its [`progress`](./methods.md#ui-progress-object) and, when the text changed with it, its new `message`, `messageKey` and `params`.

Progress is not a state transition: `ui.updated` does not change the `revision`, and no `ui.changed` is sent for it. A [`ui`](./methods.md#ui) query returns the latest progress. Apply an update only to an event with the same `id` in the current snapshot, and ignore one for any other event: it may arrive after the event closed.

Core sends at most one a second for an event, and only when the whole percent changed, or for a download of unknown size, when at least another megabyte arrived. `ui.updated` is latest-wins coalescible, and a backed-up Bluetooth link may skip it. An update already on its way when a client queries `ui` can arrive after that answer, so progress may briefly step back until the next update.

#### Parameters

| Key   | Type   | Required | Description |
| :---- | :----- | :------- | :---------- |
| event | object | Yes      | The active [UI event](./methods.md#ui-event-object). |

#### Download progress

```json
{
  "jsonrpc": "2.0",
  "method": "ui.updated",
  "params": {
    "event": {
      "id": "0b6e3f43-3a52-4f5e-9bb7-2f1f2f4c8a10",
      "kind": "loader",
      "message": "Downloading Super Metroid... 45% (12.3 / 27.0 MB)",
      "messageKey": "installer.downloading.progress",
      "params": {"name": "Super Metroid", "percent": "45", "done": "12.3", "total": "27.0"},
      "dismissible": true,
      "createdAt": "2026-07-16T12:00:00Z",
      "progress": {"stage": "download", "bytesDone": 12897485, "bytesTotal": 28311552, "percent": 45}
    }
  }
}
```

Launch guard continues emitting `tokens.staged` and `tokens.staged.ready` for compatibility while also opening a global `confirm` UI event for API clients. Core does not present this specific confirmation through host platform renderer, preserving existing sound and card re-tap behavior during active media.

## Media

### media.visibility

An indexed media item's or a folder's hidden preference changed. No payload. Refresh browse/search, system counts, and favorites/history hidden indicators; discard existing `media.browse`, `media.browse.index` and `media.search` cursors, all of which stop being valid. Clients should also refresh after reconnect because notifications are not replayed. Visibility is a shared installation-wide preference, not a launch restriction.

### media.history.changed

A platform recorded or updated play history outside the `media.started` and `media.stopped` lifecycle - for example, an externally launched game's playtime confirmed from host foreground evidence after it closed. No payload. Refetch `media.history`, `media.history.latest` and `media.history.top`. Notifications are not replayed, so also refetch after reconnect.

### media.tags.changed

An item's user flags changed, through [`media.tags.update`](methods.md#mediatagsupdate), Library sync, or anything else that sets them. Sent once per item whose flags changed. Update what you show for the item without searching again. A folder hidden or unhidden through `media.tags.update` is reported the same way, with the folder's path.

#### Parameters

| Key    | Type                                     | Required | Description                                                                                           |
| :----- | :--------------------------------------- | :------- | :---------------------------------------------------------------------------------------------------- |
| system | string                                   | Yes      | System ID of the item.                                                                                |
| path   | string                                   | Yes      | Path of the item.                                                                                     |
| tags   | [TagInfo](methods.md#taginfo-object)[] | Yes      | The item's full set of user flags after the change: any of `user:favorite`, `user:hidden`, `user:liked`, `user:disliked` and `user:playlater`. Empty when none is set. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "media.tags.changed",
  "params": {
    "system": "SNES",
    "path": "/media/fat/games/SNES/Super Metroid (USA).sfc",
    "tags": [
      { "tag": "favorite", "type": "user" },
      { "tag": "playlater", "type": "user" }
    ]
  }
}
```

### media.started

New media was started on server.

#### Response

| Key        | Type   | Required | Description                                  |
|:-----------|:-------|:---------|:---------------------------------------------|
| systemId   | string | Yes      | Internal ID of system associated with media. |
| systemName | string | Yes      | Display name of system.                      |
| mediaPath  | string | Yes      | Path to media file on server.                |
| mediaName  | string | Yes      | Cleaned display title of media.              |
| slot       | string | No       | Media slot: `primary`, or `background` for background audio. A new background track is reported whenever its path changes, even when its title is the same. |

#### Example

```json
{
  "systemId": "SNES",
  "systemName": "Super Nintendo Entertainment System",
  "mediaPath": "/roms/snes/Super_Mario_World_(USA)_[!].sfc",
  "mediaName": "Super Mario World"
}
```

### media.stopped

Media has stopped on server.

#### Response

| Key        | Type   | Required | Description                                    |
| :--------- | :----- | :------- | :--------------------------------------------- |
| systemId   | string | Yes      | ID of the system.                              |
| systemName | string | Yes      | Display name of the system.                    |
| mediaName  | string | Yes      | Display name of the media.                     |
| mediaPath  | string | Yes      | Path to media file on server.                  |
| launcherId | string | Yes      | ID of the launcher.                            |
| elapsed    | number | Yes      | Duration of the media session in seconds.      |
| slot       | string | No       | Media slot: `primary`, or `background` for background audio. |
| reason     | string | No       | Why the media stopped: `finished` (it reached its natural end), `exited` (it ended without Core asking, such as a player quitting a game), `stopped` (Core stopped it on request), `idle` (kiosk mode's idle reset stopped it on a locked device left untouched) or `replaced` (other media took its place). Omitted by Core versions that do not report it, so treat a missing value as unknown. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "media.stopped",
  "params": {
    "systemId": "SNES",
    "systemName": "Super Nintendo Entertainment System",
    "mediaName": "Super Mario World",
    "mediaPath": "/roms/snes/Super Mario World (USA).sfc",
    "launcherId": "SNES",
    "slot": "primary",
    "elapsed": 2730,
    "reason": "exited"
  }
}
```

### media.playback

Native audio playback changed in a slot: a track started playing, paused, resumed or seeked, or its tags finished reading. It is sent for tracks played in-process by the `native-audio` launcher, in either slot, and not for position progress; `media.stopped` reports the end of a track. Each notification is the slot's whole state, so replace the client's copy of that slot with it. Bursts are merged for slow clients, keeping the latest per slot.

#### Parameters

An [ActiveMedia](methods.md#active-media-object) object, the same one [media.active](methods.md#mediaactive) returns for the slot, including `slot`, `positionMs`, `durationMs`, `playbackState`, `launcherControls`, `zapScript` and, once the track's tags are read, `track`.

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "media.playback",
  "params": {
    "started": "2024-09-24T17:49:42.938167429+08:00",
    "launcherId": "native-audio",
    "systemId": "Audio",
    "systemName": "Audio",
    "mediaPath": "/media/fat/Music/Album/01 Intro.mp3",
    "mediaName": "01 Intro",
    "slot": "background",
    "zapScript": "/media/fat/Music/Album/01 Intro.mp3",
    "positionMs": 20000,
    "durationMs": 180000,
    "playbackState": "paused",
    "launcherControls": ["fast_forward", "pause", "resume", "rewind", "stop", "toggle_pause"],
    "track": {
      "title": "Intro",
      "artist": "Some Artist",
      "album": "Some Album",
      "trackNumber": 1,
      "trackTotal": 12,
      "hasArt": true
    }
  }
}
```

### media.levels

Live levels of what native audio is playing in a slot, for drawing a visualizer. It is sent about 30 times a second per playing slot, and only to WebSocket connections that turned it on with [media.levels.subscribe](methods.md#medialevelssubscribe). Nothing is sent while a slot is paused or stopped. Levels are taken before the volume is applied.

#### Parameters

| Key   | Type     | Required | Description                                                                                         |
| :---- | :------- | :------- | :-------------------------------------------------------------------------------------------------- |
| slot  | string   | Yes      | `"primary"` or `"background"`.                                                                      |
| peak  | number   | Yes      | Smoothed peak sample level, from 0 to 1.                                                            |
| bands | number[] | Yes      | 16 smoothed band levels from 0 to 1, log-spaced from 40 Hz to 16 kHz, lowest first. 0 is -60 dB and 1 is full scale. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "media.levels",
  "params": {
    "slot": "primary",
    "peak": 0.82,
    "bands": [0.41, 0.63, 0.77, 0.71, 0.66, 0.58, 0.6, 0.55, 0.49, 0.47, 0.42, 0.38, 0.31, 0.24, 0.15, 0.06]
  }
}
```

### playlists.changed

An open playlist changed: it was opened, closed, moved to another item, played, paused, or had its shuffle or repeat changed. The notification always carries every open playlist, in every slot, so the latest one is the whole state; bursts are merged for slow clients. It is only sent when what a client would see changed.

#### Parameters

| Key       | Type | Required | Description |
| :-------- | :--- | :------- | :---------- |
| playlists | [PlaylistState](methods.md#playlist-state-object)[] | Yes | Every open playlist, primary first. `[]` when none is open. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "playlists.changed",
  "params": {
    "playlists": [
      {
        "id": "/media/fat/Music/Chill",
        "name": "Chill",
        "slot": "background",
        "repeat": "all",
        "shuffle": true,
        "items": [
          { "name": "Intro", "zapScript": "/media/fat/Music/Chill/01 Intro.mp3" },
          { "name": "Outro", "zapScript": "/media/fat/Music/Chill/02 Outro.mp3" }
        ],
        "index": 0,
        "total": 2,
        "playing": true,
        "unsafe": false
      }
    ]
  }
}
```

### media.indexing

Sent during media database generation to indicate indexing progress and completion status, as well as database optimization progress.

**Priority:** Indexing takes priority over optimization in notifications. If both are running, only indexing status will be shown. Optimization status is shown when no indexing is in progress.

#### Parameters

| Key                | Type    | Required | Description                                                                                      |
| :----------------- | :------ | :------- | :----------------------------------------------------------------------------------------------- |
| exists             | boolean | Yes      | True if media database exists.                                                                   |
| indexing           | boolean | Yes      | True if indexing is currently in progress.                                                       |
| optimizing         | boolean | Yes      | True if database optimization is currently in progress.                                          |
| totalSteps         | number  | No       | Total number of systems to process during indexing.                                              |
| currentStep        | number  | No       | Current system being processed during indexing (1-based).                                        |
| currentStepDisplay | string  | No       | Display name of current system being indexed, or optimization step name (e.g., `"vacuum"`).      |
| totalFiles         | number  | No       | Total number of media files discovered during indexing.                                          |
| totalMedia         | number  | No       | Total number of media entries in the database. Only included when database exists and is ready.  |
| scan               | object | No       | The current system's folder scan, only included while a scan is running: `path` is the folder being read and `entries` the files and folders read so far. |
| paused             | boolean | Yes      | True if indexing is paused.                                                                      |
| throttled          | boolean | No       | True if indexing is running at reduced speed while media plays.                                  |
| queued             | boolean | No       | True if another index is waiting to run after this one.                                          |
| missingMedia       | number  | No       | Number of indexed media entries missing on disk, which `media.clean.orphans` would remove.        |
| systemsCompleted   | number  | No       | Number of systems indexed so far, so clients can serve partial results during a scan.            |
| systemsTotal       | number  | No       | Number of systems the current scan covers.                                                       |
| error              | string  | No       | Why indexing failed. Only included on the final notification of a failed run.                    |

**Indexing Progress:** Track using `currentStep` out of `totalSteps` systems processed. A system's folder scan can run for many minutes on a large library; while it does, `scan` updates every few seconds.

**Optimization Progress:** When `optimizing` is true and `indexing` is false, `currentStepDisplay` shows the optimization operation name (e.g., `"vacuum"`, `"analyze"`).

#### Examples

##### Indexing in progress

```json
{
  "jsonrpc": "2.0",
  "method": "media.indexing",
  "params": {
    "exists": true,
    "indexing": true,
    "optimizing": false,
    "totalSteps": 50,
    "currentStep": 25,
    "currentStepDisplay": "SNES",
    "totalFiles": 1523
  }
}
```

##### Optimization in progress

```json
{
  "jsonrpc": "2.0",
  "method": "media.indexing",
  "params": {
    "exists": true,
    "indexing": false,
    "optimizing": true,
    "currentStepDisplay": "vacuum",
    "totalMedia": 5432
  }
}
```

##### Database ready

```json
{
  "jsonrpc": "2.0",
  "method": "media.indexing",
  "params": {
    "exists": true,
    "indexing": false,
    "optimizing": false,
    "totalMedia": 5432
  }
}
```

### media.scraping

Sent while a metadata scraper run is active and when it completes.

The first notification for a scraper run identifies the scraper and sets `scraping` to true. Per-item progress is sent at most every 250 ms; changes of state, system, step, pause or throttle, a system's last item, errors and the final notification are always sent. `media.scrape.status` returns the latest progress between notifications. Progress notifications include the current system, per-system counters, whole-run system-step progress, pause state, and completion state. A final notification has `scraping` set to false and `done` set to true. Existing flat counter fields remain for compatibility; new UIs should prefer `currentSystem` for per-system progress and `totalSteps`/`currentStep`/`currentStepDisplay` for whole-run progress.

#### Parameters

| Key       | Type    | Required | Description                                                       |
| :-------- | :------ | :------- | :---------------------------------------------------------------- |
| scraperId | string  | No       | Scraper ID, for example `gamelist.xml`.                           |
| systemId  | string  | No       | System currently being scraped.                                   |
| processed | number  | Yes      | Number of source records processed so far.                        |
| total     | number  | Yes      | Total source records for the current system, or 0 before known.   |
| matched   | number  | Yes      | Number of records matched to existing media rows.                 |
| skipped   | number  | Yes      | Number of records skipped because they were unmatched, already scraped, or failed per-record processing. |
| totalScraped | number | Yes   | Number of media records already marked scraped, across the scraper/library rather than the current scope. |
| scraping  | boolean | Yes      | True while scraping is active.                                    |
| skipImages | boolean | No      | True while the active run imports metadata without art (`skipImages` on `media.scrape`). |
| queued    | boolean | No       | True while the scrape waits for its turn, for example after stepping aside for an index. `scraping` is true too. |
| done      | boolean | Yes      | True on the terminal update for the scraper run.                  |
| paused    | boolean | Yes      | True when the active scrape is paused.                            |
| state     | string  | No       | Explicit lifecycle state: `idle`, `running`, `paused`, `completed`, `cancelled`, or `failed`. |
| error     | string  | No       | Fatal scrape error on failed terminal updates.                    |
| errorCategory | string | No   | `unavailable` when the run failed because its source could not be reached or had nothing to give, such as a server that is down. The failed run marks nothing as looked up. Games an earlier run marked stay marked, so only a run with `force` looks them up again. |
| totalSteps | number | No       | Total systems in the scrape run, when known.                      |
| currentStep | number | No      | 1-based current system step, when known.                          |
| currentStepDisplay | string | No | Display name for the current system step, falling back to system ID. |
| currentSystem | object | No    | Per-system progress object with `systemId`, `systemName`, `processed`, `total`, `matched`, and `skipped`. |

#### Examples

##### Scraping in progress

```json
{
  "jsonrpc": "2.0",
  "method": "media.scraping",
  "params": {
    "scraperId": "gamelist.xml",
    "systemId": "SNES",
    "processed": 42,
    "total": 100,
    "matched": 38,
    "skipped": 4,
    "totalScraped": 1200,
    "scraping": true,
    "done": false,
    "paused": false,
    "state": "running",
    "totalSteps": 12,
    "currentStep": 3,
    "currentStepDisplay": "Super Nintendo Entertainment System",
    "currentSystem": {
      "systemId": "SNES",
      "systemName": "Super Nintendo Entertainment System",
      "processed": 42,
      "total": 100,
      "matched": 38,
      "skipped": 4
    }
  }
}
```

##### Scraping complete

```json
{
  "jsonrpc": "2.0",
  "method": "media.scraping",
  "params": {
    "scraperId": "gamelist.xml",
    "systemId": "SNES",
    "processed": 100,
    "total": 100,
    "matched": 92,
    "skipped": 8,
    "totalScraped": 1250,
    "scraping": false,
    "done": true,
    "paused": false,
    "state": "completed",
    "totalSteps": 12,
    "currentStep": 12,
    "currentStepDisplay": "Super Nintendo Entertainment System",
    "currentSystem": {
      "systemId": "SNES",
      "systemName": "Super Nintendo Entertainment System",
      "processed": 100,
      "total": 100,
      "matched": 92,
      "skipped": 8
    }
  }
}
```

## Runs

### run.failed

A ZapScript run ended in failure. It is sent once for every run, whatever started it:
a reader scan, the `run` method, a playlist item, a hook, a launcher control, or a
remote operation. That includes a run refused before it started, such as one over the
length limit, one blocked by a profile or playtime limit, or an invalid launch modifier or next-card write.
A `run` call that fails gets the same category and message in its error response too.
A run refused because ZapScript execution is disabled is not a failure and sends
nothing, and neither does a run cut short by the service shutting down.

When a playlist item fails, the playlist is paused on that item unless another launch
was already in progress or the item started its media before failing. Playing the
playlist again retries the item, and next, previous or goto move on and play. A playlist
command that would start a launch while another launch is still in progress is refused
as `busy` and leaves the playlist where it is.

#### Response

| Key           | Type   | Required | Description                                                                                          |
| :------------ | :----- | :------- | :--------------------------------------------------------------------------------------------------- |
| source        | string | Yes      | What started the run: `Reader`, `API`, `Playlist`, `Hook`, `Control`, `Remote` or `GMC`.             |
| readerId      | string | No       | ID of the reader the token was scanned on.                                                           |
| script        | string | No       | The token's own ZapScript with credentials redacted, as token history stores it. It can hold a media path. Absent when the token had no text, such as a tag known only by its UID, or when it was over the length limit. |
| command       | string | No       | Name of the command that failed, when one command's failure ended the run.                           |
| category      | string | Yes      | Error category, the same values the `run` method reports.                                            |
| message       | string | Yes      | Short description; never contains a path or token contents.                                          |
| playlistId    | string | No       | ID of the playlist the run was an item of.                                                           |
| playlistIndex | number | No       | Zero-based index of that item in the playlist.                                                       |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "run.failed",
  "params": {
    "source": "Playlist",
    "script": "@Arcade/Metal Slug X (year:1999)",
    "command": "launch.title",
    "category": "media_not_found",
    "message": "no matching game found",
    "playlistId": "deck://lhm6n9t8",
    "playlistIndex": 0
  }
}
```

## Playtime

### playtime.limit.reached

Sent when a playtime limit has been reached and enforced by the system: a running game is stopped, or a launch is refused before it starts. A client must expect reasons it does not know yet.

#### Parameters

| Key    | Type   | Required | Description                                                                                       |
| :----- | :----- | :------- | :------------------------------------------------------------------------------------------------ |
| reason | string | Yes      | The limit that was reached: `"session"`, `"daily"`, `"launches"` (today's launches are used up) or `"bank"` (the time bank is empty). |

#### Examples

##### Session limit reached

```json
{
  "jsonrpc": "2.0",
  "method": "playtime.limit.reached",
  "params": {
    "reason": "session"
  }
}
```

##### Daily limit reached

```json
{
  "jsonrpc": "2.0",
  "method": "playtime.limit.reached",
  "params": {
    "reason": "daily"
  }
}
```

### playtime.limit.warning

Sent at configured time intervals to warn that a playtime limit is approaching. These notifications are sent based on the `warnings` configuration (e.g., at 5 minutes, 2 minutes, and 1 minute before limit).

The warning applies to whichever time limit will be reached first (session, daily or the time bank).

#### Parameters

| Key       | Type   | Required | Description                                                                               |
| :-------- | :----- | :------- | :---------------------------------------------------------------------------------------- |
| interval  | string | Yes      | The configured warning interval that triggered this notification (Go duration format).     |
| remaining | string | Yes      | The actual time remaining before the limit is reached (Go duration format).               |

**Note:** `remaining` may differ slightly from `interval` due to timing precision.

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "playtime.limit.warning",
  "params": {
    "interval": "5m",
    "remaining": "4m58s"
  }
}
```

### playtime.extended

Sent when extra playtime or launches were granted to whoever playtime is limiting, either through the [`playtime.extend`](./methods.md#playtimeextend) method or by scanning a physical extension card. Warning thresholds are re-armed by a grant, so they fire again against the newly granted time.

Profiles are identified by ID only. The switch ID authorizing a card grant is a bearer credential and is never published.

A repeated request that granted no additional time emits no notification.

#### Parameters

| Key              | Type   | Required | Description                                                                    |
| :--------------- | :----- | :------- | :------------------------------------------------------------------------------- |
| mode             | string | Yes      | `"duration"` when time was added, `"launches"` when only launches were added, `"today"` when the session limit, launch limit and time bank were lifted for the day. |
| duration         | string | No       | Time this grant added (Go duration format). Omitted for `"today"` and `"launches"`. |
| expires          | string | No       | RFC 3339 timestamp when a `"today"` waiver lapses. Omitted otherwise.           |
| sessionExtension | string | No       | The session's accumulated extension after this grant.                          |
| dailyExtension   | string | No       | Time granted on top of today's daily limit after this grant.                   |
| bankBalance      | string | No       | What is left in the time bank after this grant, when its time went into the bank. |
| launches         | number | No       | Launches this grant added for today.                                           |
| profileId        | string | No       | Recipient profile. Omitted for the shared profile.                             |
| grantedBy        | string | No       | Profile that authorized the grant. Omitted when authorized by an admin client rather than a profile credential. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "playtime.extended",
  "params": {
    "mode": "duration",
    "duration": "15m0s",
    "sessionExtension": "15m0s",
    "dailyExtension": "15m0s",
    "profileId": "0194e2a1-6c3f-7b21-9d4e-8a5b6c7d8e9f",
    "grantedBy": "0194e2a1-9f8e-7c65-b432-1a0f9e8d7c6b"
  }
}
```

## Inbox

### inbox.added

Sent when a new inbox message is added to the server.

#### Parameters

| Key       | Type   | Required | Description                                      |
| :-------- | :----- | :------- | :----------------------------------------------- |
| id        | number | Yes      | Unique identifier of the message.                |
| title     | string | Yes      | Title of the message.                            |
| body      | string | No       | Body text of the message.                        |
| severity  | number | Yes      | Severity level (0=info, 1=warning, 2=error).     |
| category  | string | No       | Category of the message.                         |
| profileId | number | No       | Associated profile ID, if applicable.            |
| createdAt | string | Yes      | Timestamp when message was created in RFC3339 format. |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "inbox.added",
  "params": {
    "id": 1,
    "title": "Update Available",
    "body": "A new version of Zaparoo is available.",
    "severity": 0,
    "category": "update",
    "createdAt": "2024-09-24T17:49:42.938167429+08:00"
  }
}
```

## Profiles

### profiles.active

Sent when the device's active profile changes, including deactivation.

#### Parameters

| Key     | Type   | Required | Description                                                        |
| :------ | :----- | :------- | :------------------------------------------------------------------ |
| profile | object \| null | Yes | The new active profile, or null when the device deactivated.       |

The profile object contains `profileId`, `name`, `hasPin` and any playtime limit overrides (`limitsEnabled`, `dailyLimit`, `sessionLimit`, `launchLimit`, `bankEnabled`, `bankDeposit`, `bankMax`).

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "profiles.active",
  "params": {
    "profile": {
      "profileId": "1ad28b9a-7aef-11ef-9817-020304050607",
      "name": "Kid A",
      "hasPin": true,
      "limitsEnabled": true,
      "dailyLimit": "2h"
    }
  }
}
```

### profiles.data

Sent when a profile data swap (save files, save states) changes state on
platforms that support data swapping. The profile switch itself always
succeeds independently of data swapping; this notification reports the
data side.

#### Parameters

| Key       | Type   | Required | Description                                                          |
| :-------- | :----- | :------- | :-------------------------------------------------------------------- |
| profileId | string | Yes      | Profile whose data the swap targets. Empty for the shared profile.   |
| status    | string | Yes      | One of `applied`, `deferred` (media is running; applies when it stops), `failed`, or `unavailable` (the storage setup does not permit swapping, e.g. a read-only network share). |
| reason    | string | No       | Human-readable explanation for `failed`/`unavailable`.               |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "profiles.data",
  "params": {
    "profileId": "1ad28b9a-7aef-11ef-9817-020304050607",
    "status": "deferred"
  }
}
```

## Kiosk

### kiosk.state

Sent whenever the kiosk lock changes: turned on or off, temporarily unlocked, locked again, or its settings changed.

#### Parameters

The same object [`kiosk`](./methods.md#kiosk-1) returns.

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "kiosk.state",
  "params": {
    "state": "unlocked",
    "unlockUntil": "2026-11-17T09:35:00Z",
    "settings": {
      "preset": "family",
      "deviceUnlock": true,
      "defaultContentMode": "allowed",
      "profileSwitching": true,
      "extensionCard": true,
      "downloads": "none",
      "idleReset": false,
      "idleTimeout": 600,
      "unlockDuration": 300
    },
    "seal": {
      "sealed": false,
      "unsealed": ["hostMenus"]
    }
  }
}
```

### kiosk.launch.refused

Sent to authenticated clients when the kiosk lock refuses a launch. A paired admin can approve that one launch with [`kiosk.allow`](./methods.md#kioskallow).

#### Parameters

| Key       | Type   | Required | Description                                                                 |
| :-------- | :----- | :------- | :--------------------------------------------------------------------------- |
| systemId  | string | Yes      | System the launch was judged as. Empty when none could be resolved.         |
| path      | string | Yes      | Media path. Empty for a launch of the system itself and for a refused download. |
| profileId | string | Yes      | Profile whose rule refused it. Empty for the shared profile.                |
| reason    | string | Yes      | `hidden`, `denied`, `notAllowed` or `download`.                             |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "kiosk.launch.refused",
  "params": {
    "systemId": "Genesis",
    "path": "/media/fat/games/Genesis/Sonic.md",
    "profileId": "0194e2a1-6c3f-7b21-9d4e-8a5b6c7d8e9f",
    "reason": "notAllowed"
  }
}
```

## Decks

### decks.changed

Sent when a deck is created, edited or deleted on the device, refreshed from its source, when Core links its title items to local files after matching them, or with `updated` when a deck's `syncError` changes (Zaparoo Online refuses the deck or accepts it again, or the refusal is dropped because the device was linked to another account or the account erased its decks), so clients reload their deck lists. Deck edits also change media preferences, so open browse cursors should be discarded.

#### Parameters

| Key    | Type   | Required | Description                                                |
| :----- | :----- | :------- | :--------------------------------------------------------- |
| deckId | string | Yes      | The deck's ID.                                             |
| action | string | Yes      | `created`, `updated`, `deleted` or `refreshed`.            |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "decks.changed",
  "params": {
    "deckId": "0k3v9x2rq7bm",
    "action": "updated"
  }
}
```

## Auth

### auth.link.status

Sent on every state transition of a device link flow started with `settings.auth.link`. Notification payloads always omit the user code and verification URLs; clients that need them read the `settings.auth.link` result or poll `settings.auth.link.status`.

#### Parameters

| Key       | Type   | Required | Description                                                     |
| :-------- | :----- | :------- | :-------------------------------------------------------------- |
| status    | string | Yes      | One of `pending`, `approved`, `failed`, or `cancelled`.         |
| provider  | string | No       | `zaparoo`, `romm`, `plex` or `jellyfin`: what the flow links to. |
| expiresAt | string | No       | RFC 3339 time when the link request expires.                    |
| error     | string | No       | Human-readable reason when `status` is `failed`.                |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "auth.link.status",
  "params": {
    "status": "approved"
  }
}
```

## Backup

### backup.state

Sent while a backup operation (local create, cloud upload, or restore) is running, whenever its pause/throttle state changes because a game started or stopped, and once with `finished` true when the operation ends. Backup work follows the same policy as media indexing: most games throttle it, storage-sensitive CD-based cores pause it entirely, and it resumes when the game stops. A notification with `paused`, `throttled`, and `finished` all false means the operation returned to full speed.

The `finished` notification is terminal for that operation, whatever its outcome — use it to clear any paused/slowed indicator, and read `settings.backup.status` for the result.

#### Parameters

| Key       | Type    | Required | Description                                                                              |
| :-------- | :------ | :------- | :--------------------------------------------------------------------------------------- |
| operation | string  | No       | The active operation kind, matching `activeOperation` from `settings.backup.status`.     |
| paused    | boolean | Yes      | True if the operation is fully paused until the running game stops.                      |
| throttled | boolean | Yes      | True if the operation is running slowed to stay out of the running game's way.           |
| finished  | boolean | No       | True when the operation has ended; no further `backup.state` events follow for it.       |

#### Examples

##### Upload paused by a running game

```json
{
  "jsonrpc": "2.0",
  "method": "backup.state",
  "params": {
    "operation": "remote-upload",
    "paused": true,
    "throttled": false
  }
}
```

##### Operation finished

```json
{
  "jsonrpc": "2.0",
  "method": "backup.state",
  "params": {
    "operation": "remote-upload",
    "paused": false,
    "throttled": false,
    "finished": true
  }
}
```

## Updates

### update.state

Sent while an update is being applied, so a client can show progress instead of a spinner that outlasts a large download.

The stages that happen after the restart — `confirming`, `succeeded` and `rolledBack` — are not sent here, because no client is connected while they run. Read them from `update.check`'s `lastResult` once the service is back.

Download progress is reported at most a few times a second, and the final byte always produces an event.

#### Parameters

| Key             | Type   | Required | Description                                                                              |
| :-------------- | :----- | :------- | :---------------------------------------------------------------------------------------- |
| stage           | string | Yes      | `checking`, `downloading`, `verifying`, `probing`, `installing`, `restarting`, or `failed`. |
| version         | string | No       | The version being installed.                                                             |
| trigger         | string | No       | Who asked for it: `manual` or `auto`.                                                    |
| error           | string | No       | What went wrong. Only present on `failed`.                                               |
| bytesDownloaded | number | No       | Bytes downloaded so far. Only present during `downloading`.                              |
| bytesTotal      | number | No       | Total bytes to download, when the server reported a length.                              |

#### Examples

##### Downloading

```json
{
  "jsonrpc": "2.0",
  "method": "update.state",
  "params": {
    "stage": "downloading",
    "version": "2.10.0",
    "trigger": "manual",
    "bytesDownloaded": 4194304,
    "bytesTotal": 12582912
  }
}
```

##### Failed

```json
{
  "jsonrpc": "2.0",
  "method": "update.state",
  "params": {
    "stage": "failed",
    "version": "2.10.0",
    "trigger": "auto",
    "error": "verifying the download: checksum mismatch"
  }
}
```

## Device

### device.changed

Sent when the state of the device Core runs on changes: its battery, network link, internet reachability, Bluetooth adapter, docked state, connected controllers, or whether its clock can be trusted.

Only localhost and authenticated clients receive it, the same clients [`device.status`](methods.md#devicestatus) answers.

Core only watches the device while at least one client holds a WebSocket or SSE connection. Call [`device.status`](methods.md#devicestatus) once after connecting for the full state, then apply these notifications.

Each notification carries the whole of the state it covers, not a difference from the last one. Replace what you hold with it. When changes arrive faster than a client reads them, intermediate notifications are dropped and the latest is delivered.

The payload leaves out interface names, addresses, the hostname, the hardware model and storage paths. Notifications reach every connected client, so anything that identifies the device on its network is only available from `device.status`.

#### Parameters

Each key is always present and is `null` when the device has no such section or no reading. The values have the same meaning as in [`device.status`](methods.md#devicestatus).

| Key         | Type           | Required | Description                                              |
| :---------- | :------------- | :------- | :------------------------------------------------------- |
| power       | object \| null | Yes      | `present`, `percent`, `source` and `chargeState`.        |
| network     | object \| null | Yes      | `type` and `internet`.                                   |
| bluetooth   | object \| null | Yes      | `present` and `powered`.                                 |
| display     | object \| null | Yes      | `docked`.                                                |
| controllers | object \| null | Yes      | `count` and `items`, as in `device.status`.              |
| time        | object         | Yes      | `clockReliable`.                                         |

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "device.changed",
  "params": {
    "power": { "present": true, "percent": 96, "source": "external", "chargeState": "charging" },
    "network": { "type": "wifi", "internet": "full" },
    "bluetooth": { "present": true, "powered": true },
    "display": { "docked": true },
    "controllers": {
      "count": 1,
      "items": [
        {
          "id": "input17",
          "name": "DualSense Wireless Controller",
          "displayName": "DualSense",
          "vendorId": "054c",
          "productId": "0ce6",
          "connection": "bluetooth",
          "battery": { "percent": 80, "level": "full", "chargeState": "charging" }
        }
      ]
    },
    "time": { "clockReliable": true }
  }
}
```

### device.bluetooth.changed

Sent when Bluetooth devices change while at least one client holds a WebSocket or SSE connection: a scan starts or stops, a device is found, paired, connected or forgotten, the adapter is switched on or off, or a pairing attempt moves on. Changes that arrive together, such as a burst of devices found by a scan, are sent as one notification about a quarter of a second later.

Only clients granted the `device.bluetooth` capability receive it, because it names and addresses every device in range. Local clients and API key clients have it; a paired client needs the admin role.

The `scanning` field is `true` while the scan Core started runs. Scans started by other programs on the device do not set it. It also follows the adapter: when the Bluetooth stack ends discovery on its own, for example after a fault or a restart of the stack, it turns `false` even though no client stopped the scan.

Each notification carries the whole state, not a difference. Replace what you hold with it. Call [`device.bluetooth.devices`](methods.md#devicebluetoothdevices) once after connecting, then apply these notifications.

The outcome of [`device.bluetooth.pair`](methods.md#devicebluetoothpair) arrives here: `pairing.state` turns to `paired` or `failed`.

#### Parameters

A [Bluetooth state](methods.md#bluetooth-state-object), the same as the result of `device.bluetooth.devices`. When the adapter or the Bluetooth stack goes away, `powered` is `false` and `devices` is empty.

#### Example

```json
{
  "jsonrpc": "2.0",
  "method": "device.bluetooth.changed",
  "params": {
    "powered": true,
    "scanning": false,
    "devices": [
      {
        "id": "E4:17:D8:33:44:55",
        "name": "8BitDo Pro 2",
        "displayName": "8BitDo Pro 2",
        "vendorId": "2dc8",
        "productId": "6006",
        "paired": true,
        "connected": true,
        "trusted": true,
        "gamepad": true,
        "controllerId": "input18"
      }
    ],
    "pairing": { "id": "E4:17:D8:33:44:55", "state": "paired", "error": null, "attempt": 1 }
  }
}
```
