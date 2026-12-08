---
title: "Hidden Engineering behind :visited"
description: "What happens when a link turns purple?"
date: 2026-12-08
category: tech
hero_image: /images/links_image.png
hero_image_source: https://developer.chrome.com/blog/visited-links
---

```css
a:visited {
    color: purple;
}
```

this is the easy part. the browser already knows whether i visited the link. i just have to tell it what color to use.

wait.. where did it get that answer from?

my first model was `history.contains(url)`. which is fine until you ask where `history` lives. there could be a million URLs in it. the page could have 400 links. does it ask a database 400 times? and if the browser remembers the visit after i close it, does that mean the answer on disk and the answer on screen are the same?

i wrote two small lookup paths in Go and tried the same link in Chrome, Firefox and WebKitGTK. in one Chrome run, the visit was in History, the link was purple, and then i restarted the browser and it went blue. turns out there were two different things i was calling “history.”

**how much engineering does it take to turn a hyperlink purple?**

## i started with a list of URLs

```go
type LinearHistory []string

func (h *LinearHistory) Add(url string) {
    *h = append(*h, url)
}

func (h LinearHistory) Contains(url string) bool {
    for _, seen := range h {
        if seen == url {
            return true
        }
    }
    return false
}
```

`Add` is amortized O(1). `Contains` is O(n) in the worst case, and every miss is the worst case. give this thing a million entries and a page with 400 links i've never seen. that's **400 million string comparisons** to decide that everything should stay blue. also, visiting the same page twice just makes my list longer.

so.. make it a set.

```go
type HashHistory map[string]struct{} // initialize with make(HashHistory)

func (h HashHistory) Add(url string) {
    h[url] = struct{}{}
}

func (h HashHistory) Contains(url string) bool {
    _, found := h[url]
    return found
}
```

now a repeated visit puts the same key back in the map. the lookup is O(1) on average in the number of entries, though i still have to hash the URL. that gets me through the page. it doesn't get me through a restart.

### the map forgot everything when i closed it

the smallest persistent version i wanted was a SQLite table with one column:

```sql
CREATE TABLE visited (url TEXT PRIMARY KEY) WITHOUT ROWID;
INSERT OR IGNORE INTO visited VALUES (?);
SELECT 1 FROM visited WHERE url = ?;
```

`WITHOUT ROWID` means the primary-key B-tree holds the rows directly. close SQLite, reopen the file, the URLs are still there. a lookup can walk cached B-tree pages without doing a disk read. it still has to run the statement and walk the tree.

but there's another problem i skipped: **the process painting the link doesn't own the history database.** if the DB lives on the other side of a process boundary, how do i ask it anything?

### why am i sending a message for a bit?

one way is to send the URL over a socket and get back a byte. the other is to give the reader enough information to answer it locally. i built both.

```text
SQLite:   reader  -- URL -->  history process  -->  B-tree
                  <-- 1 byte --

mmap:     reader  -- hash URL -->  [ fingerprint slots ]
                                         same pages
          builder  -------------->  [ fingerprint slots ]
```

my mapped table is just slots with 64-bit fingerprints in them. hash the URL, pick a slot, and walk forward. if i land on the fingerprint, that's a hit. if i land on `0`, there's nothing further down that probe run. the builder fills a file mapped with `MAP_SHARED`, and a separate process opens it read-only and maps the same pages.

there are no pointers to follow into the builder's address space, and i keep the table immutable while measuring, so readers don't take a lock. i also threw away the original strings. if two URLs have the same fingerprint, i can't tell them apart anymore. for a link color, that's a trade i can make.

## okay, what did the browsers actually build?

### Chrome can answer without leaving the renderer

in Chromium **136.0.7103.92**, i followed [`VisitedLinkState`][blink-state] in Blink to the [`VisitedLinkReader`][chrome-reader] mapping and the [probe loop][chrome-common]. it's close to the little table above: salted MD5 truncated to 64 bits, linear probing, and no message to ask about each link.

except my table doesn't change while somebody is reading it. Chrome's has to. the [browser-side writer][chrome-writer] rebuilds the table from [`visited_links`][chrome-db] on startup and keeps a writable mapping. the [event listener][chrome-events] batches notifications about added links on a 100 ms timer. when the table grows, renderers get a handle to a new region. and if a deletion breaks a probe run, the writer clears and reinserts the rest of that run. a reader can briefly miss one of those entries before it gets put back. the renderer can check again when it gets notified.

also, **8 bytes per slot** doesn't mean 8 bytes per visited link. there's empty space so a probe doesn't spend all day walking a cluster. the writer aims for roughly one-third full when choosing a size and grows around half full. a million fingerprints give the tagged build 4,194,301 slots, about **32 MiB** for the table before salts, rebuild buffers, or the disk database. that's from the sizing code; i didn't measure Chrome's process memory. those slots can be mapped by multiple renderers without each one needing its own copy.

### Firefox asks the database. really?

yes, but the part i got wrong was *when* and *how often*. in Firefox **140.0**, [`Link.cpp`][gecko-link] starts by assuming the link is unvisited and registers for an answer. [`BaseHistory`][gecko-base] keeps the status and the list of live links for each URI it's tracking. if two links point to the same URI, they can share the result. new requests are deduplicated and dispatched at idle priority.

[`StartPendingVisitedQueries`][gecko-history] ships up to 4,000 URIs in a message. the [parent][gecko-parent] schedules work in Places. on an [async read-only connection][gecko-connection], Places uses the [URL hash index][gecko-index] to narrow down `moz_places`, compares the full URL, then checks `last_visit_date`. it sends the answers back in batches so the links can repaint. painting can go ahead while the query is pending.

so a million URLs in history doesn't mean a million entries mapped into the content process. that process tracks the links it cares about. the parent still has the database and a SQLite page cache, which makes “bytes per visited link” a different measurement here.

### WebKit kept the table and changed the step

in WebKitGTK **2.50.4**, [WebCore][webkit-state] asks the [web-process controller][webkit-controller], and it looks up the hash in a read-only mapping. a new visit goes back to the [UI-process store][webkit-store]. that store queues changes on its run loop, sends a new handle if the table moves, and tells the web process which styles to check again. for more than 20 additions in one batch, it tells the web process to check them all.

the bit i liked was in [`findSlot`][webkit-probe]: on a collision, it doesn't always advance by one. it derives an odd step from a second hash. with a power-of-two table, an odd step can reach every slot before coming back around. the [store][webkit-size] rounds twice the key count up to a power of two, and each [slot is 32 bits][webkit-width]. a million distinct hashes would take **8 MiB** of slots, with more risk of fingerprint collisions than the 64-bit table. the mapping itself is in-memory. whether an application can repopulate it on restart depends on what the embedder does with history.

## the same link on two different pages

say i click a link to my bank on page A. later i'm on an unrelated page B that also links to the bank. if the only key is the URL, both links go purple. i might want the browser to remember where i've been. i don't want page B to be able to ask it.

[Mozilla wrote about this in 2010][mozilla-privacy]. visited styles could change layout or load resources, and scripts could get at the resulting styles. the [restrictions today][mdn-privacy] let the browser paint a limited set of colors, take alpha from the unvisited style, and report the unvisited value to `getComputedStyle()`. the page can ask for a purple link, but it doesn't get to read that purple back through the API.

Chrome 136 [changed the question][chrome-launch] the renderer asks:

```text
before: visited(destination_url)?
after:  visited(destination_url, top_level_site, frame_origin)?
```

now A and B are asking about different keys. Chrome salts fingerprints by frame origin and gives the renderer salts for relevant origins. the [self-link rule][chrome-self] adds an entry in the destination's own context for eligible visits, so the bank can still show me which of *its own* pages i've been to. `visited_links` stores the destination URL ID, the top-level and frame URLs, and a visit count. one destination can now contribute entries to several contexts. the size of the set changes along with the meaning of membership.

### the link was purple. the table was empty.

i served one fake destination and two pages with links to it. click from A, revisit A, open B, and check a page on the destination's own site. then close the browser and reopen the same profile. the [fixture](/visited/browser-check.py) samples the background pixel in a screenshot, away from the text. no page script reads the color.

i first gave Chrome `.test` hostnames. A went purple and B stayed blue. after restart, A went blue too. the visit was in the profile's `urls` table, but `visited_links` had **zero rows**.

the bit i'd missed was in the [history backend][chrome-intranet]. a first main-frame navigation to an untyped intranet hostname gets relabelled `TYPED` so the address bar learns the host. the [partition table's write path][chrome-persist] doesn't take that transition. Chrome had a fingerprint it could use right now, and a regular history entry, but no partition row to rebuild the fingerprint from.

i routed `example.com`, `example.net` and `example.org` to the same loopback servers and kept the origins on the default HTTP port for the self-link check. this time there was **one** `visited_links` row and A stayed purple. here's the [run](/visited/browser-results.jsonl) with the full Chrome binary in headless mode; Firefox and the WebKitGTK embedder used distinct loopback IPs.

| Browser | A before click | A after click | B after click | Destination's own page | A after restart | B after restart |
| --- | --- | --- | --- | --- | --- | --- |
| Chrome 136.0.7103.92 | Blue | Purple | Blue | Purple | Purple | Blue |
| Firefox 140.0 | Blue | Purple | Purple | Purple | Purple | Purple |
| WebKitGTK 2.50.4 | Blue | Purple | Purple | Purple | Blue | Blue |

in this WebKitGTK embedder, B went purple while the process was alive and both sites went blue when i started a new embedding context. Firefox kept the color on both. the same pixel was telling me three different things about the store behind it.

## how much does it cost to ask another process?

i could measure my mapped table against SQLite over a socket and call it a day. that would leave me with no idea how much time SQLite itself took. so i ran the same prepared statement in the client, and separately made a socket service that reads the same request and sends back one byte without touching SQLite. in the full service, each connection queues work for a single DB goroutine and waits for its answer. the empty socket round trip gives me a useful comparison, but i can't just subtract it from the full service to get a clean “IPC cost.”

the [Go harness](/visited/main.go) times 100,000 probes per run, roughly half hits, drawn uniformly across the set. each worker warms up with 20,000 probes and keeps at most one request in flight. i checked every membership answer. four workers share one mapping or one SQLite connection. the map has two eight-byte slots per URL; SQLite is read-only with a 2 MiB page-cache target. setup and warm-up are outside the timer; throughput includes generating the queries and timing individual probes.

i ran it on a Core i5-1245U with Linux 6.8 and Go 1.25.7 (`GOMAXPROCS=4`). each cell is the median of three trial statistics, with a fresh service process for each IPC trial. the [CSV](/visited/results.csv) has all 72 runs.

| Stored URLs | Path | 1 worker p50 / p95 (µs) | 4 workers p50 / p95 (µs) | Lookups/s, 1 → 4 workers |
| ---: | --- | ---: | ---: | ---: |
| 10,000 | mmap | 0.37 / 0.42 | 0.50 / 0.56 | 1,896k → 5,236k |
| 10,000 | SQLite in-process | 9.87 / 22.53 | 64.97 / 223.85 | 76.1k → 45.6k |
| 10,000 | Socket only | 27.19 / 46.13 | 66.20 / 106.24 | 32.2k → 57.4k |
| 10,000 | SQLite over socket | 64.90 / 129.13 | 160.12 / 314.34 | 13.1k → 21.0k |
| 100,000 | mmap | 0.55 / 0.79 | 0.43 / 0.51 | 1,251k → 6,111k |
| 100,000 | SQLite in-process | 19.17 / 40.63 | 53.34 / 164.89 | 40.7k → 58.1k |
| 100,000 | Socket only | 34.56 / 72.74 | 59.47 / 90.60 | 23.0k → 64.9k |
| 100,000 | SQLite over socket | 65.58 / 125.66 | 191.23 / 423.27 | 13.2k → 17.5k |
| 1,000,000 | mmap | 0.63 / 0.96 | 0.73 / 0.99 | 1,194k → 3,789k |
| 1,000,000 | SQLite in-process | 14.36 / 34.31 | 58.57 / 181.34 | 59.7k → 52.6k |
| 1,000,000 | Socket only | 27.61 / 44.84 | 67.97 / 122.19 | 32.1k → 53.8k |
| 1,000,000 | SQLite over socket | 64.23 / 138.63 | 179.16 / 317.67 | 12.8k → 20.1k |

at a million URLs, i could hash and probe the table in **0.63 µs** median. it took **27.61 µs** just to send a request over the socket and get one byte back. the same SQLite query took **14.36 µs** in the client and **64.23 µs** behind the service.

there's another detail in the four-worker column. SQLite over the socket finished **20.1k requests/s** instead of **12.8k**, but p95 went from **139 µs to 318 µs**. the connections can overlap their socket work, and the DB worker still takes one query at a time. more requests finish in a second, while an individual request can spend more time waiting. the mapped readers don't have that queue. i didn't pin the CPUs, so i wouldn't read much into the smaller reversals between sizes.

### wait, the bigger file used less memory?

| Stored URLs | mmap file / SQLite DB (MiB) | mmap / SQLite IPC PSS, 1 worker (MiB) | mmap / SQLite IPC PSS, 4 workers (MiB) |
| ---: | ---: | ---: | ---: |
| 10,000 | 0.15 / 0.45 | 4.49 / 12.21 | 4.75 / 12.53 |
| 100,000 | 1.53 / 4.35 | 6.01 / 13.83 | 6.08 / 14.03 |
| 1,000,000 | 15.26 / 43.46 | 19.60 / 14.17 | 19.83 / 14.08 |

at a million URLs, the SQLite file is **43.46 MiB** and the mapped table is **15.26 MiB**. look at the processes after the run and it goes the other way: **14.17 MiB** for the two SQLite IPC processes together and **19.60 MiB** for the one-worker mmap reader. SQLite can work with a page cache smaller than its file. the random probes touched pages all over my mapping.

{{< info title="what counts as memory here?" >}}
PSS is proportional set size, from Linux `smaps_rollup` after the timed probes. it includes the Go runtime and sample buffers, and splits the cost of shared resident pages across their mappings. the SQLite IPC column sums the client and the server. the filesystem cache behind ordinary DB file reads isn't in that sum.
{{< /info >}}

### what was the CPU doing?

![CPU flamegraph of the mapped-table reader at one million URLs](/visited/mmap.svg)

in the separate one-worker profiles at a million URLs, about **32%** of the mmap reader's CPU samples were in the probe loop and **26%** in the MD5 block routine. i could also see the work of taking a timestamp around every probe. on the [SQLite client](/visited/sqlite-client.svg), **69%** landed in the syscall wrapper. the [service](/visited/sqlite-service.svg) shows cgo, syscalls, and runtime synchronization. these are CPU samples, so the time spent waiting isn't visible as a wide bar, and Go's profile doesn't break down the native SQLite calls here. the latency table includes the waits.

[Open the mmap flamegraph](/visited/mmap.svg)

my service sends one URL per message. Gecko batches and deduplicates them. my mapped table is a file i can open from two processes, and i never mutate it while readers are active. there are no partition keys, URL canonicalization, renderer caches, or style recalculations in the timed loop. so **0.63 µs vs. 64.23 µs is the result for these two paths**, with all that other work out of the picture.

### running it again

put [`main.go`](/visited/main.go), [`go.mod`](/visited/go.mod), [`go.sum`](/visited/go.sum), and [`run.sh`](/visited/run.sh) in the same directory. i used Linux; you'll need Go 1.22+ and a C compiler. the Go driver bundles SQLite.

```sh
bash run.sh > results.csv
bash run.sh profiles > results-with-profiles.csv
```

passing `profiles` collects separate Go CPU profiles for the mmap reader and both sides of the socket. to draw the graphs, pipe `go tool pprof -raw profiles/mmap.pprof` through [`pprof-fold.py`](/visited/pprof-fold.py) and [FlameGraph's `flamegraph.pl`](https://github.com/brendangregg/FlameGraph).

for [the browser run](/visited/browser-check.py), use Python 3 with Pillow, Playwright for Chrome, Selenium and geckodriver for Firefox, and the system WebKitGTK 4.0, GTK 3 and Cairo GI bindings plus Xvfb for WebKitGTK:

```sh
python browser-check.py --chromium /path/to/chrome \
  --firefox /path/to/firefox --geckodriver /path/to/geckodriver --webkit
```

## so where does the purple come from?

if i need a lot of answers right when a page is being styled, i can do what Chromium does: build the table up front, share the pages, and answer locally. WebKit does that with smaller fingerprints and an embedder-owned store. if i can paint the default and come back with an answer, i can do what Gecko does: let Places keep the exact URLs and collapse repeated questions before they get there. how many links are already being tracked changes how much work that second path has to do.

`history.contains(url)` was a pretty good starting point. i just had the wrong history, sometimes the wrong key, and occasionally the wrong process.

[blink-state]: https://github.com/chromium/chromium/blob/136.0.7103.92/third_party/blink/renderer/core/dom/visited_link_state.cc
[chrome-reader]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/visitedlink/renderer/visitedlink_reader.cc
[chrome-common]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/visitedlink/common/visitedlink_common.cc#L85-L107
[chrome-db]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/history/core/browser/visited_link_database.cc#L151-L180
[chrome-writer]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/visitedlink/browser/partitioned_visitedlink_writer.cc
[chrome-events]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/visitedlink/browser/visitedlink_event_listener.cc
[chrome-intranet]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/history/core/browser/history_backend.cc#L991-L1012
[chrome-persist]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/history/core/browser/history_backend.cc#L282-L308
[chrome-self]: https://github.com/chromium/chromium/blob/136.0.7103.92/components/visitedlink/core/visited_link.cc#L9-L23
[chrome-launch]: https://developer.chrome.com/blog/visited-links
[gecko-link]: https://github.com/mozilla-firefox/firefox/blob/FIREFOX_140_0_RELEASE/dom/base/Link.cpp
[gecko-base]: https://github.com/mozilla-firefox/firefox/blob/FIREFOX_140_0_RELEASE/docshell/base/BaseHistory.cpp
[gecko-history]: https://github.com/mozilla-firefox/firefox/blob/FIREFOX_140_0_RELEASE/toolkit/components/places/History.cpp
[gecko-parent]: https://github.com/mozilla-firefox/firefox/blob/FIREFOX_140_0_RELEASE/dom/ipc/ContentParent.cpp#L4566
[gecko-connection]: https://github.com/mozilla-firefox/firefox/blob/FIREFOX_140_0_RELEASE/toolkit/components/places/ConcurrentConnection.cpp
[gecko-index]: https://github.com/mozilla-firefox/firefox/blob/FIREFOX_140_0_RELEASE/toolkit/components/places/nsPlacesIndexes.h#L17-L18
[webkit-state]: https://github.com/WebKit/WebKit/blob/webkitgtk-2.50.4/Source/WebCore/dom/VisitedLinkState.cpp#L111-L131
[webkit-controller]: https://github.com/WebKit/WebKit/blob/webkitgtk-2.50.4/Source/WebKit/WebProcess/WebPage/VisitedLinkTableController.cpp#L67-L112
[webkit-store]: https://github.com/WebKit/WebKit/blob/webkitgtk-2.50.4/Source/WebKit/UIProcess/VisitedLinkStore.cpp#L103-L142
[webkit-probe]: https://github.com/WebKit/WebKit/blob/webkitgtk-2.50.4/Source/WebKit/Shared/SharedStringHashTableReadOnly.cpp#L65-L94
[webkit-width]: https://github.com/WebKit/WebKit/blob/webkitgtk-2.50.4/Source/WebCore/platform/SharedStringHash.h#L34
[webkit-size]: https://github.com/WebKit/WebKit/blob/webkitgtk-2.50.4/Source/WebKit/Shared/SharedStringHashStore.cpp#L39-L83
[mdn-privacy]: https://developer.mozilla.org/en-US/docs/Web/CSS/Reference/Selectors/:visited#privacy_restrictions
[mozilla-privacy]: https://blog.mozilla.org/security/2010/03/31/plugging-the-css-history-leak/
