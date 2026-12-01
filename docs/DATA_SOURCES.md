# Data Sources — investigation report

Status: **Phase 1 investigation complete. No pipeline code written yet.**
Investigated 2026-12-01. Every claim below was verified by downloading and
parsing the source, not assumed. Numbers come from an independent parser
(`assess.py`, written from the documented binary layout), not from any
upstream project's own reported figures.

---

## 1. Train timetable — candidates evaluated

### 1.1 REJECTED — `kjsce-codecell/m-indicated` (MIT, 11 stars)
A Hacktoberfest 2018 collection. **122 JSON files, each ~110 bytes**, holding
only origin, destination, one departure time and `Fast`/`Slow`:

```json
{ "timing": "11:00", "path": { "start": "CSMT", "end": "THANE" }, "type": "Slow" }
```

**No intermediate stop times at all.** A timetable router needs the full
stop sequence per trip; this cannot provide it. Last commit 2019-10-21.
Unusable as a primary source.

### 1.2 REJECTED (for now) — official Western/Central Railway timetable PDFs
The zonal railways do publish suburban timetables, and
`sarththale/MumbaiSuburbanRailwayDatabaseGenerator` (MIT, Jul 2026) is a
pdfplumber pipeline that parses them — it expects
`western_up.pdf`, `western_down.pdf`, `central_up.pdf`, `central_down.pdf`,
`harbour_up.pdf`, `harbour_down.pdf`, `trans_harbour.pdf`, `uran.pdf`.

Licence-wise this is the **cleanest** option (government publication).
Two problems:
- The PDFs are **not** in that repo (gitignored) and no generated output is
  committed either — it is a parser, not a dataset.
- `cr.indianrailways.gov.in` and `wr.indianrailways.gov.in` both return HTTP
  200 but serve JS-driven CMS menus; no timetable PDF is reachable from the
  homepage HTML. Automated discovery failed. Manual browser download needed.
- It needs five line-specific parsers because each line's PDF is laid out
  differently — a substantial project of its own.

Keep as the **licence-clean upgrade path / cross-validation source**, not the
Phase 1 starting point.

### 1.3 SELECTED — Mobond `mumbaidb.zip` (m-Indicator's own database)
- URL: `https://cdn.mobond.com/mi/mumbaidb.zip`
- Size 1,309,353 bytes; `version.txt` = **20260417**; `Last-Modified:
  2026-04-17`. HTTP 200, no auth, no rate limit observed.
- 579 zip entries. Suburban rail, Metro, Monorail, BEST/TMT/NMMT bus, ferry.
- Binary format (4-byte stop records, big-endian index), reverse-engineered
  from the m-Indicator APK. Independently re-implemented and confirmed here.
- A working decoder exists in `jollySleeper/mumbai-local-timetable` (MIT,
  last push 2026-11-28, actively maintained with a weekly refresh workflow)
  — useful as a **reference for the format**, which is what we used it for.

#### LICENCE RISK — read before publishing this project
The timetable *data* is **not** openly licensed. It is Mobond's proprietary
compilation, itself derived from official railway timetables. The reference
project states plainly: *"no licence is claimed over the timetable data
itself"* and offers takedown on request. Individual train times are facts and
not copyrightable, but the **compilation** is Mobond's work, and Indian
copyright law protects compilations.

Implications:
- Fine for a local, educational, non-published project.
- **Do not commit the zip, the decoded CSVs, or the generated GTFS to a
  public repo.** Regenerate from upstream at build time (`data/raw/` and
  `data/gtfs/` gitignored), which is what the reference project does.
- Attribute the source and state the project is unofficial and unaffiliated.
- The licence-clean path is §1.2 (official PDFs).

#### Verified coverage (independent parse)

| line | code | stations | trains | stop_times | avg stops/train | numbered |
|---|---|---|---|---|---|---|
| Western | `W` | 37 | 1,436 | 22,026 | 15.3 | 100% |
| Central | `C` | 51 | 892 | 16,894 | 18.9 | 100% |
| Harbour | `H` | 35 | 688 | 12,521 | 18.2 | 100% |
| Trans-Harbour | `T` | 17 | 262 | 2,802 | 10.7 | 100% |
| Uran | `U` | 11 | 50 | 474 | 9.5 | 100% |
| **core total** | | **123 distinct** | **3,328 entries / 3,142 physical** | **54,717** | | |

Stop-record counts above are for CANONICAL station files only. An earlier pass
counted 55,702 by also reading the stale duplicate station files described in
§4.4 (`C/AMBERNATH`, `H/SEAWOOD DARAVE`, `T/DIGHA`, `T/SEAWOOD DARAVE`,
`U/SEAWOOD DARAVE`), which contribute 985 records that must not be used. After
merging through-services the feed contains **53,095** `stop_times` rows across
**3,141** trips -- 3,142 physical trains minus one that runs on Sunday only and
so has no weekday service to emit.

Also present (later phases): Metro 1 (`MM1WD`/`MM1WE`, 12 stations, 278
trains each), Metro 3 (`MM3WD`/`MM3WE`, 27 stations), Metro 2A/7 (`MMAD`,
`MMAD2`, `MMAD3`, 30 stations), Navi Mumbai Metro (`NMM1`, `NMM1_2`),
Monorail (`MONO1`, `MONO1WE`), Pune local (`P`), Neral–Matheran (`NM`),
Vasai–Panvel (`DVP`), Panvel–Roha (`DPR`). **104,011 stop rows in total.**

Note the metro/monorail lines ship **explicit weekday vs weekend datasets**
(`WD`/`WE` suffixes); the suburban lines do **not** — see §4.2.

#### Per-trip attributes available
- **Fast/slow**: `service_pattern` field. `S` = slow, `F` = fast, `SF` =
  semi-fast, plus free-text halt qualifiers (`F-Adh` = fast but halts at
  Andheri, `F-Bo-Bhy-Vs-Vr`, `F-No halt at Bo`, …). 23 distinct values on
  Western, 32 on Central. **Harbour, Trans-Harbour and Uran are 100% `S`** —
  no fast services exist in the data for those lines, which is correct.
  Indicative split: Western 924 slow / 506 fast; Central 621 slow / 244 fast
  / 26 semi-fast.
- **Official train numbers**: present for all 3,328 core trains (e.g. 90171,
  96651). A natural stable `trip_id` and a gift for debugging.
- **Free-text `note`** carries, in one comma-joined string:
  `AC`, `15 CAR`, `Not on Sunday`, `Ladies Spl.`,
  `3 Coaches for Ladies from Kalyan end`, `AC, General on Saturday and
  Sunday`, platform hints `(BO PF2)`/`(VR PF1)`/`(KYN PF1A)`,
  through-running markers `HARBOUR`, `From Thane`/`To Thane`,
  and oddities like `Flying Ranee (Only Pass Holders Allowed)`.
  63 distinct values on Western, 17 on Central, 18 on Harbour.
- **Platform number and platform side** (L/R/B) per stop, with an override
  table for exceptions.

---

## 2. Station coordinates

### 2.1 Shipped inside `mumbaidb.zip` — `local/all_stations_lat_lon.csv`
163 rows, `NAME,lat,lon`, names spelled **exactly** as the timetable index
spells them. Coverage of the 123 core suburban stations: **123/123, zero
missing.** Same proprietary-compilation caveat as §1.3.

### 2.2 OpenStreetMap — independent cross-check (ODbL)
Overpass query over bbox `18.40,72.60,20.10,73.60` for
`railway=station|halt` plus `public_transport=station`: 306 features, 284
usable named ones.

Matched against the 123 suburban stations:

| result | count |
|---|---|
| exact match after name normalisation | 106 |
| spelling variant, OSM node ≤ 400 m away (alias needed) | 16 |
| no OSM feature within 400 m | 1 (`GAVHAN`, Uran line) |

**Coordinate agreement, Mobond vs OSM, for the 122 located stations:
median 39 m, p90 111 m, max 232 m; 120/122 within 200 m.**

That is strong mutual corroboration. It also means **OSM alone can supply
122 of 123 coordinates under ODbL**, so the proprietary dependency can be
narrowed to the timetable only. `GAVHAN` (a recent Uran-line station) would
need one hand-entered coordinate from another source.

The 16 proximity-verified alias candidates — these are *suggestions for human
sign-off*, not auto-merges, and belong in `pipeline/aliases.csv`:

| timetable name | OSM name | distance |
|---|---|---|
| BELAPUR CBD | CBD Belapur | 5 m |
| SHEMATIKHAR | Ranjanpada | 6 m |
| MANASAROVAR | Mansarovar | 7 m |
| URAN | Uran City | 8 m |
| BAMANDONGRI | Baman-Dongri | 11 m |
| SEAWOOD DARAVE KARAVE | Seawoods | 21 m |
| NERAL | Neral NG | 21 m |
| TILAKNAGAR | Tilak Nagar | 22 m |
| MAHALAKSHMI | Mahalaxmi | 27 m |
| UMROLI ROAD | Umroli | 30 m |
| ULHAS NAGAR | Ulhasnagar | 33 m |
| GTB NAGAR | Guru Tegh Bahadur Nagar | 34 m |
| VAITARANA | Vaitarna | 55 m |
| CHUNABHATTI | Chuna Bhatti | 55 m |
| KALYAN | Kalyan Junction | 90 m |
| CSMT | Mumbai CSMT | 112 m |

`SHEMATIKHAR → Ranjanpada` and `NERAL → Neral NG` are name *changes*, not
spellings, and need a closer look. (`Neral NG` is the narrow-gauge
Neral–Matheran platform, which may not be the suburban station.)

### 2.3 BLOCKED — BMC "Mumbai Suburban Network 2025" (OpenCity)
`https://data.opencity.in/dataset/mumbai-suburban-network-2025` sits behind
Cloudflare and returns **HTTP 403 to all automated fetching** (plain curl and
a browser-UA fetcher both failed). Not retried further.

Search-result metadata (unverified, from the listing rather than the file):
publisher Brihanmumbai Municipal Corporation, two KML resources (a suburban
line layer and a stations layer), created 2025-05-29, updated 2025-11-27,
licence "Other (Public Domain) [Open Data]".

**Action needed from you** — open that page in a browser and save both KML
files to `data/raw/opencity/`. It is a *nice-to-have third cross-check*, not
a blocker: §2.1 and §2.2 already give full coverage with two independent
sources that agree to a median of 39 m.

---

## 3. Walking network — OpenStreetMap via osmnx (ODbL)
Not yet downloaded (Phase 2). `osmnx`, `pandas`, `networkx`, `geopandas`,
`shapely`, `rapidfuzz` are **all absent** from this machine's Python; `pip`
24.0 and `venv` both work, so a project venv is the install path.
Plan stands: `network_type="walk"`, clipped to ~1.5 km buffers around the 123
stations rather than all of Mumbai.

---

## 4. Data quality findings that change the pipeline design

### 4.1 Times wrap around midnight — must be un-wrapped (CONFIRMED)
Stop times are stored as minutes since midnight. **No value anywhere in the
file is ≥ 1440.** A train departing Churchgate 23:58 and arriving 01:40 is
stored as `1438` then `100`.

Tested the obvious hypothesis across all core lines, and it holds exactly:

| line | trains whose stop order disagrees with time order | explained by midnight crossing | monotonic after +1440 |
|---|---|---|---|
| Western | 39 | 39 | **39/39** |
| Central | 32 | 32 | **32/32** |
| Harbour | 40 | 40 | **40/40** |
| Trans-Harbour | 4 | 4 | **4/4** |
| Pune | 3 | 3 | 3/3 |

**Every single ordering anomaly is a midnight-crossing train, and every one
becomes monotonic once 1440 is added after the wrap.** So the data is
internally clean; ~115 core trains need un-wrapping, and the pipeline must
emit GTFS `24:35:00`-style times rather than wrapping. This is exactly the
convention the project spec requires, and the source violates it — so this
conversion is mandatory, not optional. No other monotonicity violations
exist, and every station file is a clean multiple of 4 bytes.

### 4.2 Day-of-week validity is free text only — a real limitation
The suburban lines ship **one dataset**, not weekday/Sunday variants.
Service validity exists only as prose inside `note`, with inconsistent
spelling:

`Not on Sunday` · `Not on Sunday and Holiday` · `Not on Sunday & Holiday` ·
`Not on Sunday & Holidays` · `Not on Sunday and Holidays` ·
`Not on Sunday & Holiday.` (trailing period) · `Not on Saturday and Sunday` ·
`Sunday General, Ladies Spl` · `AC, General on Saturday and Sunday`

Counts of trains carrying a "not on Sunday"-type note: Western 152,
Central 191, Harbour 119, Trans-Harbour 17.

The honest consequence: we can build a **weekday** `calendar.txt` reliably,
and a Sunday service only as *"weekday trains minus those marked not-on-
Sunday"*. That is **not** the real Sunday timetable — the railways publish a
genuinely different one with different trains and timings. This must be
stated as a known limitation rather than papered over. The metro/monorail
lines *do* have true weekend datasets and should use them.

### 4.3 One coordinate per station name — affects the Phase 2 goal
The 25 station names that appear on more than one line resolve to a **single
coordinate each**, e.g. `DADAR` (Western + Central) = `19.018404,72.843324`,
`THANE` (Central + Trans-Harbour), `CSMT` (Central + Harbour).

So **"Dadar Western ↔ Dadar Central footpath"** — the stated Phase 2 done
criterion — **cannot be derived from this data**: both are the same point, and
a walk graph would return a 0 m path. Line changes at a shared station are
better modelled as an **intra-station minimum transfer time**
(`transfer_times.csv`, GTFS `transfers.txt` type 2), which is what the spec
already provides for.

Genuine walk-graph footpaths do exist, between **differently named** nearby
stations (straight-line distance from the verified coordinates):

| from | to | lines | distance |
|---|---|---|---|
| CURREY ROAD | LOWER PAREL | C ↔ W | 350 m |
| PAREL | PRABHADEVI | C ↔ W | 355 m |
| MATUNGA | MATUNGA ROAD | C ↔ W | 375 m |
| CHUNABHATTI | SION | H ↔ C | 678 m |
| KINGS CIRCLE | MATUNGA | H ↔ C | 873 m |
| CHINCHPOKLI | LOWER PAREL | C ↔ W | 989 m |
| GTB NAGAR | SION | H ↔ C | 1,037 m |
| CHURCHGATE | CSMT | W ↔ C/H | 1,101 m |

**Suggested replacement Phase 2 criterion:** Parel ↔ Prabhadevi produces a
footpath of roughly 355–500 m walking distance (~5–7 min at 4.5 km/h), and
Dadar shows a same-station interchange transfer of 5–8 min from
`transfer_times.csv`.

### 4.4 Duplicate legacy station files
Mobond ships two spellings for some stations (`C/AMBARNATH` **and**
`C/AMBERNATH`; `H/SEAWOOD DARAVE` and `H/SEAWOOD DARAVE KARAVE`). Only the
spelling in the line's `index` is canonical; the other is stale data from an
older revision and must be dropped, not merged.

### 4.5 Through-running services are listed TWICE — must be joined (CONFIRMED)
186 official train numbers appear on **two different line indexes**, and the
pattern is unambiguous:

```
98702 -> W: GOREGAON -> MAHIM JN   note="HARBOUR"
         H: GOREGAON -> CSMT       note=""
```

This is **one physical train** (Goregaon → CSMT via the Harbour line). The
Harbour entry is the complete run; the Western entry is a redundant *subset*
(Goregaon → Mahim Jn) that exists so the train also shows up on Western-line
station boards in the app. The `HARBOUR` / `From Thane` / `To Thane` notes
mark exactly these.

Therefore:

| | count |
|---|---|
| numbered train entries across W/C/H/T/U | 3,328 |
| **distinct train numbers = physical trains** | **3,142** |
| entries that are duplicate halves of a through service | 186 |

**The pipeline must join on train number and emit one trip per physical
train (3,142), keeping the longer stop sequence and verifying the times agree
on the overlapping stations.** If we skip this we create 186 phantom trips
and RAPTOR will happily invent a pointless "transfer" at Mahim Jn between a
train and itself — a correctness bug that the TD-Dijkstra oracle would *not*
catch, because both algorithms would read the same bad feed.

---

## 5. Licence summary

| source | what we take | licence | public-repo safe? |
|---|---|---|---|
| Mobond `mumbaidb.zip` | timetable | proprietary compilation, no licence granted | **No** — regenerate at build time |
| OSM (Overpass) | station coordinates | ODbL (attribution required) | Yes |
| OSM (osmnx) | walk network | ODbL (attribution required) | Yes |
| BMC via OpenCity | cross-check only | "Other (Public Domain)" (unverified) | Yes, once verified |
| `jollySleeper/mumbai-local-timetable` | binary format knowledge only | MIT (code) | Yes |
| `sarththale/...Generator` | parser approach only | MIT (code) | Yes |

---

## 6. Files you may need to place manually
- `data/raw/opencity/` — the two KML files from
  `https://data.opencity.in/dataset/mumbai-suburban-network-2025`
  (Cloudflare blocks automated download). Optional cross-check.
- `data/raw/official_pdfs/` — only if we pursue §1.2.

---

## 7. Decisions taken (2026-12-01)

1. **Timetable source: Mobond `mumbaidb.zip`, regenerated at build time.**
   `data/raw/` and `data/gtfs/` are gitignored; no Mobond-derived data enters
   git history. README states the project is unofficial and unaffiliated and
   attributes the source. Official railway PDFs (§1.2) remain the licence-clean
   upgrade path.
2. **Coordinates: OpenStreetMap (ODbL) is authoritative for `stops.txt`;**
   Mobond's `all_stations_lat_lon.csv` becomes an automated validator that
   fails loudly if any station disagrees by more than a set threshold. This
   keeps the timetable as the only proprietary input. Requires the 16
   hand-signed aliases in §2.2 plus one coordinate for `GAVHAN`.
3. **Calendar: weekday service only in Phase 1.** Trains marked
   not-on-Sunday/holiday are excluded from the weekday service where the note
   says so; no Sunday service is emitted, because deriving one would serve
   plausible-looking wrong times. Sunday queries must fail clearly. Revisit if
   an official Sunday source appears.
4. **Phase 2 done-criterion replaced:** Parel ↔ Prabhadevi footpath of roughly
   355–500 m (~5–7 min at 4.5 km/h) from the walk graph, **and** Dadar
   reporting a 5–8 min same-station interchange from `transfer_times.csv`.
   Dadar W ↔ Dadar C is not a footpath; it is an intra-station transfer.
