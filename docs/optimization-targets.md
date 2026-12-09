# Optimization Targets

Measurable performance targets for zaparoo-core. Background agents should use these as benchmarks for optimization work.

## Critical Path: Token Scan to Launch

Target: < 100ms from NFC scan to launcher invocation (software path, excluding launcher startup)

Based on human perception research (Miller 1968, Nielsen): < 100ms feels instantaneous to the user. Physical token tap adds 100-300ms of perceived latency attributed to the physical action, giving additional forgiveness.

Components: NDEF parse -> mapping match -> ZapScript parse -> command dispatch -> launcher list and preference -> file lookup or title resolve -> launch

With debug logging on, the `scan to launch` line gives this time on a device (`sinceScan`, from the reader seeing the token to Core handing the media to the launcher). `BenchmarkScanPipeline_*` in `pkg/service` covers the same path over a MiSTer-shaped tree.

Measured December 2026 on the test device (252,625 media, 200+ launchers, a `RetroAchievements` launcher preference), median of five taps:

| Card | Before | After |
|------|--------|-------|
| `NES/Super Mario Bros. 3` | 5,455 ms | 443 ms |
| `@NES/Super Mario Bros. 3` | 1,574 ms | 316 ms |
| `@NES/Legend of Zelda, The` | 1,193 ms | 180 ms |
| Relative path into a zip | 1,823 ms | 261 ms |
| Absolute path into a zip | 1,449 ms | 352 ms |

Most of the old time went to rebuilding the launcher list on every scan, asking every launcher whether it was available for the preference, and matching the path against every launcher three or four times. What is left is mostly CPU contention: on every token the MiSTer frontend calls `media.image`, `systems` and `launchers` at the same moment.

## Slug Search Cache - Search

Target at 500k entries: < 100ms per search query (single word)
MiSTer baseline at 500k: 36ms — within target (`BenchmarkSlugSearchCacheSearch_500k`).

Search is on the critical tap path via launch.search ZapScript, so the same 100ms perceptual instant threshold applies.

## Slug Search Cache - Build

Target at 500k titles: < 5s cache construction from DB
MiSTer baseline at 500k: 14.4s — nearly 3x over target (`BenchmarkSlugSearchCacheBuild_500k`). The trigram build was cut by 22% on x86 in December 2026 (255 ms to 199 ms); not yet measured on MiSTer. The build now also produces the index that made search fast. Build is a startup-only operation, and a normal start loads the persisted cache instead.

## Slug Search Cache - Memory

Target at 500k titles: < 30MB heap

Production measurement: 129k titles = 5.2MB (42 bytes/entry). Cache indexes titles, not media paths — 239k media files deduplicate to 129k titles (1.85:1 ratio). Extrapolated: 500k titles ≈ 20MB. To reach 500k titles requires ~925k media files.

Note: the B/op metric in benchmarks includes build-time temporaries (~51MB at 500k) and overstates retained size. The `MB` custom metric measures retained cache size via `cache.Size()`.

## Fuzzy Matching

Target: < 100ms per query (same perceptual instant threshold — fuzzy is on the tap path as a fallback)
Currently: O(n*m) Jaro-Winkler, length pre-filter eliminates ~70-80%

Best case (match found) at production 129k titles: ~44ms — within target. Exceeds 100ms above ~296k titles.
Worst case (no match, full scan) at production 129k titles: ~331ms — needs algorithmic improvement (inverted index or candidate limit) to hit 100ms.

## Storage on MiSTer

MiSTer mounts its SD card `exfat rw,sync,dirsync`. Every write call is flushed to the card before it returns, so the cost of database work is the number of write calls, not the number of bytes or the `synchronous` setting:

- A 4 KiB write costs 2-4 ms whether it appends or overwrites. 2 MiB written as 512 separate 4 KiB writes took 1.15-2.0 s; the same 2 MiB as two 1 MiB writes took 0.19 s.
- SQLite issues one write per page, two per page for a WAL frame, and one more at checkpoint. A page changed inside a WAL transaction is three flushes.
- `synchronous=FULL` and `NORMAL` measure the same on this mount (16.0 ms against 16.1 ms for a one-row UserDB commit), so UserDB keeps `FULL` at no cost.
- Page size is the lever for bulk loads. Loading the same 12,000 rows spent 14.3 s in commits and checkpoints with 4 KiB pages, 4.8 s with 16 KiB and 3.2 s with 64 KiB (`BenchmarkSQLiteWritePattern`). Read speed with the real 252,000-file library was the same from 4 KiB to 64 KiB.
- A larger page costs a small write more. One tag link committed alone takes 27 ms with 4 KiB pages, 38 ms with 16 KiB and 45 ms with 64 KiB (`BenchmarkSQLiteSmallCommit`). 16 KiB is the trade: bulk loads three times cheaper, a favorite edit or cache write about 11 ms dearer.
- A database file keeps the page size it was created with. A full index of one created with another size replaces the file first, as a fresh-start rebuild does; a selective index never does.
- Anything the indexer does not need to keep must stay out of the main database file. Scan staging rows written there went through the WAL and a checkpoint like real data.

Measure on the SD card, not on `/tmp`: `/tmp` is tmpfs, and a database benchmark run there never pays for a write. `task mister:bench-run` sets `TMPDIR` to the card for that reason. Baselines taken before November 2026 ran on tmpfs with SQLite compiled without optimization.

## Media Indexing

Target: Full re-index of 239k media in < 15 minutes on MiSTer (real-world, including filesystem walk and overhead)
Benchmark target: < 21s per 10k in `BenchmarkMediaScanner_StageAndReconcile_FreshDB` (MiSTer, on the SD card). Current: 27s per 10k — needs 1.3x speedup.
Components: fastwalk -> filename parsing -> slugification -> tag extraction -> DB batch insert

Real-world overhead is ~1.8x the benchmark pipeline (filesystem walking, SD card I/O, WAL checkpointing, cache rebuild).

Measured November 2026 on the test device (252,261 files, 165 systems):

| Run | Before | After |
|-----|--------|-------|
| Update with nothing changed | 67.6 min, 3.6 GB written | 8.0 min, 53 MB written |
| Scrape that follows an unchanged update | 38 min | 1.1 min |
| First index into a new database | not measured | 58-61 min including optimization |
| First scrape after a first index | not measured | 29 min |
| Four systems from empty (55,220 files) | 15.1 min, 1,457 MB written | 8 min, about 420 MB written |
| One system from empty (GBA, 6,115 files) | 141 s, 177 MB written | 66 s, 54 MB written |

An unchanged update is now the directory walk, the indexing throttle and matching files to launchers: a system whose file list matches its stored scan marker is not staged or reconciled at all. Most of it is reading directory entries from the card.

Measured December 2026 on the same device, grown to 252,625 media in 168 systems, with debug logging on and the MiSTer frontend running:

| Run | Before | After |
|-----|--------|-------|
| Update with nothing changed | 681 s, peak 188 MB | 536 s, peak 163 MB |
| First index into a new database | 74.4-77.7 min | 72.1 min |
| First index, including optimization | 76.1-79.4 min | 73.8 min |

Systems that share a folder walk it once; results held for later systems are packed and capped at 2 MiB, and a system whose results would not fit walks the folder itself. Entries are not `lstat`ed on msdos, or when no system in the walk uses excludes, symlink or duplicate options.

The marker carries a parsing-rules version and the name catalog versions, not the Core version, so an upgrade only reconciles everything again when what a file is stored as has changed. A first index still stages and reconciles every row.

## Memory Budget (Total)

Target idle RSS: < 50MB (MiSTer, 129k titles / 239k media)

RSS counts the mapped binary: on the test device about 41 MB of RSS is the `zaparoo` executable itself (file-backed, shared, reclaimable). Compare anonymous memory (`RssAnon` in `/proc/<pid>/status`) against the target.

Measured December 2026 on the test device (252,625 media):

| State | Before | After |
|-------|--------|-------|
| After a first index | RSS 196 MB, 170 MB anonymous | RSS 75 MB |
| After a first index, first scrape and library inventory | RSS 216 MB, 196 MB anonymous | RSS 99 MB, 74 MB anonymous |
| Peak during a first index | 301-308 MB | 315 MB with the MiSTer memory limit |

After an index, a scrape, the startup cache load and the browse-cache heal, Core returns freed memory to the OS (`pkg/helpers/memrelease`: `debug.FreeOSMemory`, plus `malloc_trim(0)` for SQLite's C heap on glibc). On MiSTer, `pkg/service/memtune` sets GOGC 50 at rest and 100 during media jobs, with a soft limit that follows the peak live heap (max(64 MiB, 2 × peak + 16 MiB)) so it never sits below the heap GOGC=100 aims for. A fixed 128 MB limit thrashed GC on a 24-thread desktop (#604) and was removed; memtune is MiSTer-only. Each media job logs its GC CPU share (`memtune: media job finished`); a first index of the test library spent 2.95% of its CPU in GC.

## Idle CPU

Target: no measurable CPU at rest, with or without readers.

Measured December 2026, 10 minutes with no media playing:

| Device | Before | After |
|--------|--------|-------|
| MiSTer (PN532, ACR1552, a non-reader PL2303) | 6.55% of a core | 1.93% |
| Batocera aarch64, no readers | 0.21% | 0.11% |
| Windows, 8 threads, no readers | 1.08% | 0.055% |

Before, reader auto-detection and the garbage collection it caused were 63% of MiSTer idle CPU, and Windows spent most of its idle CPU opening a PC/SC context every second. Auto-detect now backs off to a pass every 5 s when nothing changes and rescans at once on hotplug. A serial port that never answers a PN532 probe is probed twice per plug, not every 30 s.

After an index changes, library sync rebuilds its inventory in the background: on the test device 50 minutes at about 17% of a core before, 37.7 minutes after. A first inventory is paced by the account's resolve budget (one request every 6 s); later passes after small changes need a request or two.

## Title Resolution Cache

The resolution cache (`SlugResolutionCache`) stores the `mediaDBID` and strategy name. For a launch, a hit is one query that joins the cache row to its media row without tags (`GetCachedSlugResolutionMedia`, `BenchmarkResolveTitle_CacheHitForLaunch`): 26.8µs on x86 against 65.9µs for the full read the API still uses (`GetMediaByDBID`, a 3-table join plus a UNION over tags). The cache write for a launch happens after the launch.

## Media-Browser API

Target: < 100ms for a search keystroke, a folder page or a cover on MiSTer, measured as the client sees it; < 1s for the calls a client fires together when it connects or returns from a game.

These are the calls behind browsing a library in the MiSTer frontend and the app: `media.browse` and `media.browse.index`, `media.search` as the user types (sorted by name), `media.image` for every cover, `media.meta` for the focused item, and the home calls (`systems`, `launchers`, `media.history`, `media.history.top`, `media.recommended`, `media.tags`). On a MiSTer they share one free core with the frontend, which itself uses about a third of it.

`scripts/device-perf/device-perf.sh api` runs the `scripts/device-perf/apiload` driver from the development machine over an SSH tunnel. It replays the clients' patterns with their concurrency (a first page sized to the look-ahead, serial paging, letter jumps, a restore by anchor, every prefix of a typed query, four covers in flight with a 32 px colour preview before each, the detail pane, the refetch every client fires when an index finishes) and ramps concurrent clients. Each run reports p50/p95/p99 per step. Give each run of an A/B its own `-pick-seed`: a cover fetched once is no longer cold.

Before measuring, check that library sync is not building its inventory: a `building library inventory` log line with no `library inventory committed` after it. The build uses most of a MiSTer's free core for about 12 minutes on the test device and starts over if Core restarts before it finishes.

## Similar and Recommended Media

Target at 129k titles: < 250ms for `media.similar` index work on one title; < 2s to build a `media.recommended` plan from ten seeds, uncached.

`media.similar` answers a request from a details screen, where a short wait after the screen opens is acceptable but the list should arrive while the user is still looking at it. `media.recommended` fills a home row; its plan is cached per profile, so the uncached cost is paid once per change to play history, flags or the index.

x86 baseline at 129k titles (`BenchmarkSimilar`, `BenchmarkRecommendPlan` in `pkg/database/mediadb`): 1.4-3.4ms per similar lookup, 5.6ms per plan. Both are dominated by DB reads. MiSTer baseline: not measured yet.

The work is bounded by design, not by library size: a tag carried by more than 2% of titles (minimum 50) finds no candidates, and the tags that do are capped by a postings budget (6,000 index entries for `media.similar`, 3,000 per seed for a plan). Raising either bound trades latency for reach.

## Scraping

Every scraper writes in batches of 100 records (or each second), so a record no longer costs its own commit and flushes on the SD card. gamelist.xml, the media folder scraper and Android app icons were the last to write one record per transaction.

Measured December 2026 on the test device (252,625 media):

| Run | Before | After |
|-----|--------|-------|
| Forced media-folder scrape of the whole library (260,930 records) | 85.7 min | 20.5 min |

## Measuring Changes

Every comparison is A/B on one machine in one session. No benchmark numbers are stored in the repository: a stored baseline drifts with the machine (an x86 one moved 10-40% on untouched code within a month) and picks up whatever else a device was running.

- **Go benchmarks:** `task bench-compare` (`scripts/bench-ab.sh`) builds the merge base with `origin/main` and the working tree as test binaries and runs them alternately, then compares them with benchstat. Pass packages, `--bench` and `--count` to narrow it; `--changed` picks the packages with Go changes. Use at least 10 rounds, and expect about 5% of a large set to show a significant change by chance.
- **Pull requests:** the `benchmark` label runs the changed packages' benchmarks A/B against the base commit on a GitHub runner (`.github/workflows/bench.yml`). Time on a shared runner varies too much to gate on, so the job fails only when `B/op` or `allocs/op` grow by more than 5%; times go to the job summary.
- **Devices:** `scripts/device-perf/device-perf.sh` measures the build deployed on a device: `idle` (CPU, memory and wakeups at rest), `scan` (scan-to-launch per card, from the `scan to launch` debug line), `index` and `scrape` (wall time and peak memory), and `api` (media-browser API round trips; see Media-Browser API). Deploy the base build, run the scenarios under one label, deploy the changed build, run them under another, then `compare`. Each run records the device's busiest processes before and after; on a MiSTer running the Zaparoo frontend, the frontend alone took about half a core in December 2026, which slows every number on the device.

MiSTer hardware: DE10-Nano, ARM Cortex-A9 ~800MHz, 492MB RAM, SD card storage. Effectively single-core — the second core runs the FPGA main process at 100%. `task mister:bench` runs Go benchmarks on the device with `TMPDIR` on the card when a device-side micro-benchmark is needed.
