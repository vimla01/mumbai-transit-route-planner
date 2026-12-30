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

Phase 8 found a much sharper case of the same thing. `local/MM3WD/` — Metro
Line 3 — contains **12 leftover station files that are Line 1's entire
roster** (`ANDHERI`, `GHATKOPAR`, `ASALPHA`, `D N NAGAR`, `SAKI NAKA`, …),
while Line 3's own `index` lists the 27 real Aqua stations from Cuffe Parade
to Aarey JVLR. A decoder that walked the directory listing would have welded
Line 1's stations into Line 3 and produced a plausible-looking phantom
service. Keying on the `index` and warning `stale_station_file_ignored` for
everything else is what prevents it — the warning is not noise, it is the
check reporting that it fired 12 times.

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

---

## 8. Phase 2 — walking network (OpenStreetMap, ODbL)

Walk graphs downloaded via osmnx (`network_type="walk"`, `simplify=True`,
`truncate_by_edge=True`) for 8 clusters covering ~169 km², cached as GraphML in
`data/raw/osm/walk/`. 26,415 nodes in total; every cluster came back as a
single connected component, and all 32 clustered stations snapped to a walkable
node within **1–55 m**, so the network is dense enough to trust here.

### 8.1 Mumbai's rail corridors are pedestrian barriers
This is the finding that matters, and it was not predictable from straight-line
distance. Measured walking distance against straight-line distance:

| from | to | straight | walking | detour |
|---|---|---|---|---|
| PAREL | PRABHADEVI | 290 m | **322 m** | 1.11× |
| CURREY ROAD | LOWER PAREL | 346 m | **668 m** | 1.93× |
| DADAR | MATUNGA ROAD | 1,036 m | 1,065 m | 1.03× |
| CHARNI ROAD | MARINE LINES | 888 m | 1,097 m | 1.24× |
| DOCKYARD ROAD | REAY ROAD | 1,121 m | 1,107 m | 0.99×¹ |
| MASJID | SANDHURST ROAD | 968 m | 1,117 m | 1.15× |
| GTB NAGAR | SION | 953 m | 1,146 m | 1.20× |
| DOMBIVLI | KOPAR | 987 m | 1,172 m | 1.19× |
| MATUNGA | MATUNGA ROAD | 367 m | **1,178 m** | **3.21×** |
| GRANT ROAD | MUMBAI CENTRAL | 784 m | 1,192 m | 1.52× |
| CHUNABHATTI | SION | 845 m | 1,245 m | 1.47× |
| CHURCHGATE | CSMT | 1,064 m | 1,301 m | 1.22× |
| KINGS CIRCLE | MATUNGA | 927 m | 1,445 m | 1.56× |
| DOCKYARD ROAD | SANDHURST ROAD | 910 m | 1,602 m | 1.76× |
| KURLA | TILAKNAGAR | 1,167 m | **3,606 m** | **3.09×** |

¹ Below 1.0 because the two station points sit slightly off their platforms;
the walking route is still longer than the true platform-to-platform line.

You cross a rail corridor only at a bridge, so pairs facing each other across
the tracks pay a large detour. **Matunga ↔ Matunga Road** is the clearest case:
367 m apart, 1,178 m on foot. **Kurla ↔ Tilaknagar** is 3,606 m around a rail
yard.

### 8.2 The cap is 1,300 m, raised from 1,000 m on this evidence
At the originally specified 1 km walking limit only **Parel ↔ Prabhadevi** and
**Currey Road ↔ Lower Parel** qualified — 4 directed `transfers.txt` rows —
while genuine interchanges measuring 1,010–1,445 m on foot were excluded.

The cap is now **1,300 m**, which is about a 17-minute walk and admits 14 real
interchanges (28 directed rows, 40 after closure):

| pair | straight | walking | detour |
|---|---|---|---|
| PAREL ↔ PRABHADEVI | 290 m | 412 m | 1.42× |
| CURREY ROAD ↔ LOWER PAREL | 346 m | 722 m | 2.09× |
| DADAR ↔ MATUNGA ROAD | 1,036 m | 1,088 m | 1.05× |
| CHINCHPOKLI ↔ CURREY ROAD | 729 m | 1,089 m | 1.49× |
| CHARNI ROAD ↔ MARINE LINES | 888 m | 1,111 m | 1.25× |
| MASJID ↔ SANDHURST ROAD | 968 m | 1,133 m | 1.17× |
| DOCKYARD ROAD ↔ REAY ROAD | 1,121 m | 1,173 m | 1.05× |
| GTB NAGAR ↔ SION | 954 m | 1,208 m | 1.27× |
| DOMBIVLI ↔ KOPAR | 987 m | 1,212 m | 1.23× |
| GRANT ROAD ↔ MUMBAI CENTRAL | 784 m | 1,213 m | 1.55× |
| **MATUNGA ↔ MATUNGA ROAD** | **367 m** | **1,219 m** | **3.32×** |
| CHINCHPOKLI ↔ MAHALAKSHMI | 1,030 m | 1,252 m | 1.22× |
| COTTON GREEN ↔ REAY ROAD | 1,072 m | 1,273 m | 1.19× |
| CHUNABHATTI ↔ SION | 845 m | 1,284 m | 1.52× |

Matunga ↔ Matunga Road is the case that decided it: 367 m apart, 1,219 m on
foot, and a change commuters make daily.

The cap remains a flag:

```
make footpaths                                                  # 1,300 m
.venv/bin/python -m pipeline.build_footpaths --max-walk 1000    # the old value
```

### 8.2b One graph, one answer
Footpaths were originally measured on eight small walk graphs downloaded just
for the close station pairs, while the Go engine routed street walking on the
full network from `build_walk_graph.py`. Two graphs meant two answers to the
same question — a footpath baked into `transfers.txt` could disagree with the
engine's own A* about how far apart two stations are.

Both now read the exported network, so a walk is a walk wherever it is
measured, and deriving footpaths downloads nothing. This did move
Parel ↔ Prabhadevi from 322 m to 412 m: the full graph offers a different
route, and the snap distance at each end is now counted. The new figure is
the one the engine itself would walk.

Two stations, **Diva Jn** and **Mumbra**, have no walkable node within 400 m
in OpenStreetMap's coverage of Thane district, so they can have no footpaths.
They are reported rather than silently skipped.

### 8.3 Transitive closure and the distance cap are incompatible
RAPTOR relaxes footpaths once per round, and a round is a transfer. If A→B and
B→C are footpaths but A→C is not, walking A→B→C costs an extra round and gets
reported as a transfer the traveller never made — so the RAPTOR paper requires
the footpath set to be transitively closed.

But closure and a distance cap cannot both hold: if A→B is 600 m and B→C is
600 m then A→C is 1,200 m, which any 1 km cap excludes, breaking closure again.
There is no cap that is closed except an infinite one.

We therefore close the set exactly and record each entry's `hops`, accepting
that closure may produce a long composed footpath; anything over 2.5 km is
warned about rather than dropped.

At 1,000 m the two qualifying pairs were disjoint and closure added **0**
entries. At 1,300 m the footpath graph is connected enough for composition to
matter: closure adds **12** entries on top of 28 direct ones, the longest being
Lower Parel → Mahalaxmi at 3,063 m over 3 hops. That is kept, flagged, because
a closed set is what makes RAPTOR's transfer counts mean anything.

#### 8.3b Phase 8: closure is quadratic, and metro made that visible

Adding metro did not grow the footpath set proportionally — it grew it
superlinearly, because **transitive closure turns every connected component
into a clique**:

| | before metro | with metro |
|---|---|---|
| direct footpaths (≤ 1,300 m) | 28 | 152 |
| added by closure | 12 | **210** |
| closed total | 40 | **362** |
| flagged over 2.5 km | 1 | **124** |
| longest | 3,063 m | **7,183 m** |

The closed set is exactly Σ n(n−1) over the components of the direct-footpath
graph — 362, to the entry. There are 23 components; the largest has **10**
stations and therefore contributes 90 footpaths on its own:

```
CHARNI_ROAD, CHURCHGATE, CSMT, MARINE_LINES, METRO_CHURCHGATE_METRO,
METRO_CSMT_METRO, METRO_GIRGAON, METRO_HUTATMA_CHOWK, METRO_KALBADEVI,
METRO_VIDHAN_BHAVAN
```

Before metro those four suburban stations were in small, separate components.
Line 3 runs underneath them and its stations are each within 1,300 m of one or
two of them, which **merged the components**. Nothing about the cap changed;
the walking geometry of south Mumbai did.

Two measured consequences, neither of them cosmetic:

1. **RAPTOR got slower.** Footpaths are relaxed once per round, so the cost is
   proportional to the closed set. Median query time went from 118.9 µs to
   287.5 µs — more than the 26% growth in trips explains on its own. See
   `docs/BENCHMARKS.md`.
2. **Very long walks are offered to travellers.** Sampling 400 random
   station-to-station queries against the API, the longest walking transfer
   that appeared inside a returned journey was **METRO_D_N_NAGAR →
   METRO_BANGUR_NAGAR, 5,129 m — 68 minutes on foot**. It is Pareto-optimal
   for its transfer count, so RAPTOR is right to return it by the stated
   objective, and `max_walk` does not bound it because that parameter caps
   access and egress only.

#### 8.3c The fix, and the obvious fix that was wrong

**The obvious fix: bound the closed set.** Close as before, then drop every
entry longer than a walking budget B. It looks safe, and there is even a proof
that it ought to be. The closure distance `w` is a shortest-path metric, so it
obeys the triangle inequality, and for `S_B = {(u,v) : w(u,v) <= B}`:

    w(u,v) + w(v,x) <= B  implies  w(u,x) <= w(u,v) + w(v,x) <= B

so every composed walk that *fits* the budget still has its direct entry. It
was implemented, and the results looked excellent: 362 footpaths fell to 188,
the longest to 1,995 m, RAPTOR's median query time halved from 287 µs to
144 µs, and across 397 sampled queries **not one arrival time changed**.

**It was wrong, and the oracle caught it.** RAPTOR and TD-Dijkstra went from
agreeing on 1,000 of 1,000 queries to disagreeing on 11. The proof above is
correct but answers the wrong question: it shows the bounded set is closed
*for walks within the budget*, not that RAPTOR can find them. RAPTOR keeps one
label per (stop, round) — the earliest arrival — and a stop reached **on foot**
cannot be walked from again. The worked case:

```
NERUL -> METRO_VIDHAN_BHAVAN, Saturday 04:13
  RAPTOR    06:48   train to CSMT 05:18, walk to Kalbadevi, wait, metro
  TD-Dijkstra 06:07:09   train to CHURCHGATE 05:46, walk 1,585 m
```

RAPTOR *can* reach Churchgate — at 05:40, by walking from CSMT. That walking
arrival is earlier, so it owns the label, and a walked-to stop is not a valid
walk origin. The 05:46 **train** arrival, which could have walked the last
1,585 m, is shadowed by it. With the set closed this never bites, because the
composed CSMT → Vidhan Bhavan footpath exists as a single hop. Remove it and
RAPTOR silently loses journeys that are comfortably inside the budget.

So closure is not a formality to be optimised around. It is the precondition
that makes one label per stop sufficient.

#### 8.3d Closure is priced in seconds, because the engine relaxes seconds

The closure was originally computed over **metres** — Floyd-Warshall on
distances, with `walk_seconds()` applied once to the total. That is the more
accurate physical estimate, and it quietly contradicted the feed's own direct
edges.

`walk_seconds()` rounds **up**, per edge. A three-hop closure entry priced from
metres is therefore up to two seconds faster than the sum of the three edges it
is composed of. On the real feed, **166 of 362 entries** disagreed with their
own legs by 1–3 seconds. The feed asserted both of these:

    ANDHERI -> METRO_WESTERN_EXP_HIGHWAY          1118 s   (closure entry)
    ANDHERI -> ... -> METRO_WESTERN_EXP_HIGHWAY   1119 s   (its own direct legs)

Nothing noticed, because nothing ever walked the legs: the closure was the only
footpath set the engine read. It surfaced the moment `raptor.DijkstraFootpaths`
(docs/ARCHITECTURE.md) gave the engine a second way to compute the same
quantity — the two strategies disagreed on **138 of 1000** queries, every one
of them by a second or two.

The closure now runs Floyd-Warshall over whole seconds and carries metres along
the chosen path for reporting. Entries get at most a couple of seconds more
pessimistic; in exchange the feed is consistent with itself, and the
disagreement went to zero.

**The general lesson.** Two representations of one quantity agree only if they
are derived under the same rounding. A precomputed table and the thing it
precomputes are two representations. The bug was not in either algorithm — both
were correct about what they computed — it was in the assumption that
`round(a + b)` and `round(a) + round(b)` are the same number.

#### 8.3e Why the Dijkstra strategy does not need any of this

§8.3c's worked case fails because "a stop reached on foot cannot be walked from
again" — the snapshot in `relaxFootpathsClosure` deliberately does not chain.
`relaxFootpathsDijkstra` does chain: a stop improved by walking goes back on the
frontier and is walked from, within the same round and charging no trip. That
is precisely the property the closure was precomputed to supply, so the
Dijkstra strategy needs no closure, and the §8.3b quadratic blow-up does not
apply to it.

**The fix that works: budget the advice, not the data.** The footpath set stays
fully closed, so the search keeps every guarantee. The budget is applied to the
journeys that come out, in `router/internal/plan`:

- Default **2,000 m** for a single walking transfer (≈27 minutes at 4.5 km/h),
  per *leg* rather than per journey — three separate 1 km transfers are three
  ordinary walks; one 5 km transfer is the thing nobody will do.
- `max_transfer_walk` exposes it per request; `max_transfer_walk=0` turns it
  off and returns everything the search found.
- It is a **preference, not a constraint**. Measured over 387 reachable station
  pairs, a hard 2 km budget left 5 of them with no journey at all — places like
  Vidhan Bhavan late in the evening, where the metro has stopped and the only
  way out really is a 2.8 km walk. No budget below 3.5 km avoided that. So when
  *every* journey breaks the budget, they are returned anyway and the response
  carries a note saying why.

Measured on the shipped feed, 387 reachable pairs:

| | |
|---|---|
| lost an over-budget option | 33 |
| had the budget relaxed (nothing else on offer) | 5 |
| returned nothing | **0** |
| fastest arrival changed | **0** |

The last row is a measurement, not a guarantee. If the *fastest* journey were
the one with the unreasonable walk, the budget would drop it and offer a
slower one — which is the budget working, not failing. That simply does not
occur anywhere on this feed; the long-walk options are always the ones with
fewer changes and later arrivals. The case is pinned down by a separate test
so the behaviour is a decision rather than an accident.

The query that started this, `KHARGHAR → METRO_BANGUR_NAGAR`, now returns one
journey whose longest walking transfer is 529 m. With `max_transfer_walk=0` the
old options reappear — and they arrive at 11:33 and 13:33 against 10:50, which
is the real point: the 68-minute walk was never the fast way, only the way with
fewer changes.

### 8.4 Why Dadar is not here
Dadar Western and Dadar Central share one coordinate (§4.3), so a walk graph
has nothing to compute between them. Dadar's interchange is the 8-minute
same-station transfer from `pipeline/transfer_times.csv`, which is what
`transfers.txt` carries:

```
DADAR,DADAR,2,480,transfer_times.csv
```

### 8.5 Phase 2 acceptance

| criterion | result |
|---|---|
| Parel ↔ Prabhadevi footpath exists and is sane | **412.5 m, 330 s (5.5 min), 1 hop** |
| Dadar same-station interchange of 5–8 min | **480 s (8 min)** |
| Every station snapped to the walk network | 32/32, worst snap 55 m |
| Walking never shorter than the straight line | enforced as a build gate |


---

## 9. Independent validation

Our own checks in `build_gtfs.py` encode what *we* believe GTFS requires:
monotonic stop times, no orphan references, plausible durations. They cannot
catch a misreading of the specification, because they *are* that misreading.
So the feed is also checked by the **MobilityData GTFS validator** (v9.0.1),
the reference implementation the rest of the transit world uses:

```
make validate          # errors fail the run
make validate-strict   # unfamiliar warnings fail it too
```

The brief named `gtfs-kit` as an option. It is installed and used for a
complementary structural read — a second library parsing the feed with its own
type expectations and agreeing on every row count — but **gtfs-kit removed its
validator in version 11**, and its own documentation now points at
MobilityData's. Pinning an old release to recover a weaker, unmaintained
checker would have been worse than using the canonical one.

### 9.1 Result

**Zero errors.** The feed is structurally valid GTFS. 4 notice codes remain,
27 INFO and 1 WARNING, each reviewed and recorded in `ACCEPTED` in
`pipeline/validate_feed.py` with its reason. An unfamiliar notice fails the run,
so a new problem cannot hide among the familiar ones.

### 9.2 What it found that we had got wrong

Three real defects, none of which our own checks could have seen:

| finding | fix |
|---|---|
| `route_short_name_too_long` — `"W long-distance"` is 15 characters | short codes: `W-LD`, `C-SF`, `H-S`. The readable form moved to `route_long_name` |
| `mixed_case_recommended_field` — `route_short_name` must be consistent case | same fix; short names are now uppercase |
| `missing_feed_contact_email_and_url` | added `feed_contact_url`. A feed nobody can report a fault against is not much of a published artifact |
| `unknown_file` — `BUILD_REPORT.txt`/`.json` sat inside the feed | moved to `data/reports/`. A feed directory should contain a feed |

### 9.3 What is accepted, and why

- **`unknown_column` (23)** — our `lokal_*` columns carry train number, service
  class, AC flag and walking distance. GTFS requires consumers to ignore
  unknown fields, and the Go engine reads them. The validator is right that
  they are non-standard; that is intentional.
- **`unknown_file`** — `walk_nodes.txt` and `walk_edges.txt` are the pedestrian
  network the router reads. They sit beside the feed by convention only;
  separating them would mean two output paths everywhere.
- **`missing_recommended_file`** — no `shapes.txt`. We have station coordinates,
  not route geometry. The frontend draws through intermediate stations instead,
  which is honest about what the data supports.
- **`transfer_distance_above_2_km`** — footpaths produced by transitive closure,
  not walks we recommend. RAPTOR needs a closed footpath set or a two-leg walk
  is charged as a transfer nobody made (§8.3).

---

## 10. Phase 8 — Mumbai Metro: investigation report

Investigated 2026-12-27, before any pipeline code, per the project's data
rule. **No new download and no new licence**: both sources are already in
hand.

### 10.1 Timetables — already inside `mumbaidb.zip`

The archive holds 20 `local/<LINE>/` directories, not the 5 suburban ones
Phase 1 reads. Its own `config.json` declares twelve as "local" lines; three
of those are Mumbai Metro:

| code | line | stations | trains | stop records |
|---|---|---|---|---|
| `MM1WD` | Metro Line 1, Versova–Ghatkopar | 12 | 278 | 3,336 |
| `MM3WD` | Metro Line 3 (Aqua), Cuffe Parade–Aarey JVLR | 27 | 230 | 6,210 |
| `MMAD` | Metro Lines 7 & 2A, Gundavali–Andheri (W) | 30 | 305 | 8,469 |

The existing binary decoder (`pipeline/mumbaidb.py`) reads all three without
modification — the per-line format is identical to the suburban one. Station
lists were checked against the real networks and are correct, including
`MMAD` being the **through-running 7 + 2A service** that changes line at
Dahisar (East): 13 + 17 = 30 stations, and Dahisar (East) sits at position 14.

Adding all three takes the feed from 123 stops / 3,141 trips / 53,095
stop_times to roughly **192 stops / 4,103 trips / 72,749 stop_times**.

### 10.1b The validity window is one assumption, clearly labelled

`feed_info.txt` needs a `feed_start_date` and a `feed_end_date`. Only one of
them can be sourced:

| field | where it comes from | status |
|---|---|---|
| `feed_start_date` | `version.txt` inside mumbaidb.zip | **fact** |
| `feed_end_date` | that date plus `FEED_VALIDITY_DAYS` (365) | **assumption** |

Nothing in the archive says how long its timetable is good for. A year is the
interval Indian Railways has historically revised suburban timetables on, so
it is a reasonable choice — but it is a choice, and the engine's expiry
warning reads it as though it were data.

Rather than quietly drop the end date (which would make the expiry check
impossible) or quietly keep the guess (which would make the check
theatre), the pipeline does three things:

1. names the interval as a constant with the reasoning attached, instead of a
   bare `+ 365` at the call site;
2. reports `source_age_days` on every build, derived from the stamp alone;
3. warns past `SOURCE_AGE_WARN_DAYS` (180) that the source is old and
   `make refetch` may find a newer one — a warning, never an error, because
   old data is still the best data available and refusing to build helps
   nobody.

The engine mirrors this: `/health` reports `feed_days_remaining` (counted
against the assumption) next to `feed_age_days` (counted from the fact). At
the time of writing the real feed reports `current`, 109 days remaining, and
256 days old — all three true, and the last one the most useful.

### 10.2 Deliberately out of scope

- **Monorail** (`MONO1`, `MONO1WE`, 17 stations). The archive itself does not
  class it as a local line — it is filed under `facilites` as a separate
  mode.
- **Navi Mumbai Metro 1** (`NMM1`, `NMM1_2`, 11 stations). A different city's
  system; it touches this network only at Belapur.
- **`DPR`** (Roha–Diva), **`DVP`** (Dahanu Road–Roha), **`NM`**
  (Neral–Matheran), **`P`** (Pune–Lonavla). Outside Mumbai suburban.

Out by decision, not oversight. Each is still readable by the same decoder if
scope changes.

### 10.3 No Saturday or Sunday metro service — and why

Every metro line ships weekend variants: `MM3WE` (202 trains vs 230),
`NMM1_2`, `MONO1WE`, and `MMAD2`/`MMAD3` (244 and 217 against `MMAD`'s 305).
None is built. Two independent reasons:

1. **Consistency with §4.2.** Phase 1 emits no Sunday service because the
   suburban source's only day information is free text. Adding metro-only
   weekend service would make a Sunday query return metro journeys and no
   trains — which reads as *"the trains are not running"*. That is false, and
   worse than an empty result.
2. **The day mapping is unknown.** `MMAD`, `MMAD2` and `MMAD3` carry no day
   labels anywhere in the archive. Weekday/Saturday/Sunday is *consistent*
   with 305/244/217 trains, but consistent is not evidence, and assigning them
   by train count would be fabrication.

One finding worth recording: **`MM1WD` and `MM1WE` are byte-identical** —
3,336 stop records, the same times. Line 1 runs one timetable all week, so the
"WE" directory is a redundant copy, not a weekend service. Anyone assuming
`WE` always means a different timetable would have been wrong here.

### 10.4 Station coordinates — OSM already has them

Geometry comes from OpenStreetMap (ODbL), as for suburban rail (§2.2), so the
feed's coordinates stay openly licensed. The **existing cached
`data/raw/osm/stations.json` already contains the metro network**: 103 of 284
features are tagged `station=subway`, plus 17 monorail. The Overpass query was
written broadly enough in Phase 1 ("a tighter box silently loses stations")
that it caught them without being changed.

### 10.5 The safety net that does NOT carry over

Suburban matching is checked against Mobond's own
`local/all_stations_lat_lon.csv`: an OSM match more than 400 m from the
source's coordinate is refused (§2.1). **That table covers almost no metro
stations** — 2 of 12 on Line 1, **0 of 27** on Line 3, **0 of 30** on Lines
7/2A. For metro there is nothing to check a match against.

Two structural checks replace it, both in `pipeline/metro_report.py`:

1. **Candidates are restricted to `station=subway` features.** This is
   stronger than a distance threshold, because it *cannot* match a suburban
   station at all. It is what keeps the Line 3 Churchgate (18.93149) apart
   from the Western line Churchgate (18.93548) **443 m away** — OSM has both,
   as separate nodes, and merging them would corrupt every journey through
   either. The same holds at Grant Road, Dadar, Mahalaxmi and Santacruz.
2. **Consecutive stations must be a plausible distance apart.** Measured
   across all matched pairs: min 638 m, median ~1,150 m, max 1,891 m — correct
   metro spacing. A match that puts two neighbours on top of each other, or
   5 km apart, is wrong whatever its name says.

`normalise_metro()` additionally strips Mobond's `METRO` disambiguator
(`DADAR METRO` → `DADAR`). It is **scoped to the subway pool only**: applying
it globally would collapse `DADAR METRO` into the suburban `DADAR`, which is
precisely the silent auto-merge this project forbids. A test asserts the
global normaliser still tells them apart.

### 10.6 Matching resolved — all 69 stations

`make metro-report` now resolves **12/12, 27/27 and 30/30** with nothing
ambiguous, no two stations sharing a node, and consecutive spacing inside
638–1,891 m on every line. Two mechanisms got it there.

**Duplicate OSM nodes are folded, and the fold is printed.** Two features
whose names are already identical after normalisation and which sit within
250 m are one station recorded twice:

```
DUPLICATE NODES FOLDED (same name, within 250 m -- one station mapped twice):
  2x Eksar, 6 m apart
  2x Marol Naka, 103 m apart
```

This is not the auto-merge the project forbids — that rule is about *fuzzy*
matching joining two different stations. The threshold has a 2.5x margin over
the closest genuinely distinct metro stations (638 m), a namesake pair further
apart than 250 m stays ambiguous rather than being fused, and the first real
node is kept rather than averaging, which would invent a coordinate that is no
station's.

Marol Naka deserves the detail. It is the Line 1 / Line 3 interchange, and OSM
has two nodes 103 m apart with no line suffix — unlike Dahisar (East), which
OSM does tag `[Line 7]` / `[Line 2]` / `[Line 9]`. Neighbour distances do not
separate them: summed against the Line 1 neighbours both come to **1,628 m**.
The data does not say which is which, so nothing pretends to — both lines use
one node and the interchange is a same-station change.

**The other 12 are aliases.** All were suggested by the report and checked
against line geometry before being written:

| timetable name | OSM name | why |
|---|---|---|
| `ANDHERI` | Andheri L1 | Line 1, **not** the Western line station 776 m away |
| `GHATKOPAR` | Ghatkopar L1 | Line 1, **not** the Central line station 920 m away |
| `WESTERN EXP HIGHWAY` | Western Express Highway | abbreviation |
| `CHAKALA(JB NAGAR)` | Chakala - J.B. Nagar | punctuation |
| `CSMT METRO` | Chhatrapati Shivaji Maharaj Terminus | abbreviation |
| `JSS METRO` | Jagannath Shankar Sheth Metro | initialism |
| `SIDDHIVINAYAK` | Siddhivinayak Temple | OSM appends Temple |
| `BKC` | Bandra Kurla Complex | initialism |
| `CSMI AIRPORT - T1 (DOMESTIC)` | …International Airport - T1 | abbreviation |
| `CSMI AIRPORT - T2 (INTERNATIONAL)` | …International Airport - T2 | abbreviation |
| `DAHISAR (EAST)` | Dahisar (East) [Line 7] | three nodes within 120 m; MMAD arrives on Line 7 |
| `MANDAPESHWAR` | Mandapeshwar - I.C. Colony | OSM appends I.C. Colony |

### 10.7 `aliases.csv` gained a `scope` column

`ANDHERI` and `GHATKOPAR` name a suburban station **and** a Metro Line 1
station. A global row saying `ANDHERI -> Andheri L1` would be a false
statement about the Western line station in a file whose only purpose is the
human sign-off record.

Suburban matching happens to prefer its exact match and would never read that
row — but relying on resolution order to keep a wrong statement harmless is
not the same as not writing it. So a row may now carry `scope`: empty means
every caller, exactly as before, and `metro` means metro matching only. A test
asserts the suburban alias set is unchanged by the twelve metro rows.

Metro rows also carry **no `verified_m`**. The suburban column holds the
distance between Mobond's own coordinate and the OSM node; for metro there is
no such coordinate (§10.5), so a number there would be invented. A test
enforces that the column stays empty on metro rows and that each one carries a
note instead.

### 10.8 What the ranking could not do

The report's suggestions put the right node first for 10 of 12 names. The
other two — `CSMT METRO` and the airport terminals — rank second, and all
three fail identically: string similarity cannot expand an abbreviation, so
`CSMT` scores 20% against *Chhatrapati Shivaji Maharaj Terminus*.

This is recorded rather than fixed. Ranking is a convenience for whoever reads
the report, not a correctness mechanism — the structural checks are what make
a match trustworthy. Tuning the scorer against twelve answers already known
would make it look better without making it more reliable on the thirteenth.

### 10.9 Done, and what each step cost

All three lines are in the feed. What the wiring actually required:

- **`METRO_LINES` wired into `build_gtfs.py`** with GTFS `route_type=1`
  (subway) under a second agency. The trap was identity, not plumbing:
  `stop_id_for("ANDHERI")` would have merged two stations 258 m apart on
  different networks. Metro station keys are namespaced `M:` internally and
  emitted as `METRO_ANDHERI`, so both keep the name "Andheri" and neither
  inherits the other's trains.
- **Interchange footpaths** fell out of the Phase 2 machinery once the walk
  graph was re-exported for 191 stations: 106 cross-mode footpaths, with the
  real interchanges at the top — Ghatkopar 134 m, Andheri 410 m, CSMT 516 m,
  Churchgate 559 m. Nothing asserted that this had happened, so the first
  metro build produced **zero** of them and routed each mode in isolation.
  `build_gtfs.py` now fails with `metro_network_is_isolated` if no metro stop
  has a footpath to a suburban one.
- **The metro oracle run** passes: RAPTOR and TD-Dijkstra agree on 1,000 of
  1,000 queries over the two-mode feed, 974 of them reachable. While the
  networks were disconnected that figure was 440, which is how the isolation
  was noticed — by luck rather than by design, hence the check above.

Two things the second mode exposed that were not about metro at all: a
walk-graph cache that recorded a failed download as a complete one
(section 11), and a footpath closure whose cost is quadratic in the size of a
connected component (section 8.3b).

---

## 11. The walk-graph cache bug (found during Phase 8)

Adding 68 metro stations meant re-exporting the walking network, and the
re-export came back *worse*. Stations that had been fine for four phases were
suddenly stranded:

```
ERROR station_far_from_walk_network: BOISAR is 17842 m from the nearest kept walk node
ERROR station_far_from_walk_network: UMROLI_ROAD is 13180 m ...
ERROR station_far_from_walk_network: VANGAON is 10381 m ...
ERROR station_far_from_walk_network: PALGHAR is 6637 m ...
ERROR station_far_from_walk_network: VIRAR is 2642 m ...
```

Fifteen in all. The metro stations in the list were expected — they are new.
Boisar was not. Nothing about adding a metro line should move Boisar.

### 11.1 Ruling out the obvious suspects

| Hypothesis | Evidence | Verdict |
|---|---|---|
| The component filter dropped Boisar's fragment | all 27 components kept, 66,701 of 66,701 nodes | innocent |
| The merge lost nodes | `merged_nodes` was already 66,701 | innocent |
| Boisar's batch was never downloaded | batch 15 existed, 874 nodes | *partly* |
| Boisar's buffer genuinely has no footway | Kelve Road, same batch, had a node **6 m** away | innocent |

So batch 15 had been downloaded, had produced a graph, and that graph covered
some of its stations and none of Boisar. Forcing a re-download of that one
batch reproduced the cause exactly:

```
WARNING polygon_part_empty: batch 15 part 3: ConnectionError:
HTTPSConnectionPool(host='overpass-api.de', port=443): Max retries exceeded ...
batch 15: 1820 nodes, 4310 edges from 10 part(s)
BOISAR is 2946 m from the nearest kept walk node     (was 17842 m)
```

### 11.2 Root cause: a refused connection cached as an answer

The per-part fetch loop caught **every** exception, logged it as
`polygon_part_empty`, carried on — and then wrote the batch's cache marker as
if the batch were complete. One refused TCP connection, months ago, was baked
into an authoritative cache and never reconsidered. Every later run said
`batch 15: cached` and moved on.

The bug is that two opposite situations were given the same handler:

- **Overpass answered, and the polygon contains no walkable way.** A buffer
  over open water or bare hillside. This is a complete answer and skipping it
  is right.
- **Overpass could not be asked.** The area is *unknown*. Skipping it writes a
  hole into the cache.

This is the same class of bug the `CACHE_FORMAT_VERSION` comment already
records for format 1 → 2. Writing that comment did not stop me making it again
one layer down.

### 11.3 The fix, in three parts

1. **Tell the two apart.** `is_empty_response()` matches
   `InsufficientResponseError` / `EmptyOverpassResponse` **by class name**, so
   it does not depend on the installed osmnx version or import a private error
   module. Everything else is a transport failure.
2. **Retry transport failures.** `fetch_part()` makes
   `PART_FETCH_ATTEMPTS = 3` attempts with exponential backoff from
   `PART_RETRY_BASE_SECONDS = 5`. A blip costs 15 s, not a corrupt cache.
3. **Refuse to stamp an incomplete batch.** If any part is still unreachable
   after the retries, the GraphML is saved (so the next run has a head start)
   but the **marker is not written**, and the run reports
   `batch_incomplete_not_cached` as an *error*. Without a current marker the
   batch is re-downloaded rather than believed.

`CACHE_FORMAT_VERSION` went 2 → 3, which invalidates every existing marker —
all sixteen batches were re-downloaded, because any of them could be hiding
the same hole. Markers now carry `parts_requested` and `parts_fetched`, and
`cache_is_current()` requires both to be present *and equal*; a format-2
marker, which has neither, is stale by definition.

### 11.4 Proving the tests can fail

`pipeline/tests/test_walkgraph_cache.py` (11 tests) was mutation-tested
against three deliberate regressions:

| Mutation | Caught by |
|---|---|
| every failure treated as "empty" (the original bug) | `test_a_connection_failure_is_not_an_answer` |
| `cache_is_current` ignores part completeness | `test_a_batch_missing_a_part_is_never_current` |
| `PART_FETCH_ATTEMPTS = 1` (no retry) | `test_a_transient_failure_is_retried_and_succeeds` |

### 11.5 What this means for the data

A cache is a claim that the data was fetched. If the fetcher cannot
distinguish "there is nothing there" from "I could not look", that claim is
unfounded, and because caches are trusted by construction it is unfounded
*permanently*. The project rule — *missing data must fail loudly* — was being
honoured at the feed level and quietly broken one layer below it, where a
missing download was recorded as a successful one.

## 12. The batch polygon that lost a lobe (found after §11 was fixed)

With §11's cache bug fixed and every batch honestly stamped, `make walkgraph`
still failed, every run, on two stations:

```
--- 2 ERROR(S) -- build failed ---
    station_far_from_walk_network                       2
      · DIVA_JN is 3368 m from the nearest kept walk node
      · MUMBRA is 1455 m from the nearest kept walk node
```

### 12.1 What it was not

Both stations are in batch 11, and batch 11's marker was *correct*: format 3,
**2 of 2 parts fetched**, 5,794 nodes. The §11 machinery had nothing to
complain about, and it was right not to.

| Suspected | Checked by | Result |
|---|---|---|
| Missing OSM data | `ox.graph_from_point((19.18994,73.02308), dist=1500)` | 205 nodes, nearest **24 m**. The data is there. |
| Stale osmnx response cache | re-fetch with `ox.settings.use_cache = False` | byte-identical result. Not the cache. |
| Invalid geometry | `is_valid`, `exterior.is_simple` | both `True`, 199 vertices, 0 interiors |
| Area over the query limit | 29.3 km² vs `max_query_area_size` 2.5e9 | no subdivision was due |

The raw `batch_11.graphml` spans longitude 72.8165..**73.0097**. Mumbra is at
73.02308 and Diva at 73.04142 — the download stopped dead, 1.5 km short,
without an error.

### 12.2 Root cause: Shapely says "one polygon", osmnx returns one lobe

A batch's download area is the union of circular buffers around its stations.
Batch 11's five stations form two clusters — Thane/Kalva/Digha Gaon in the
west, Mumbra/Diva in the east — whose buffers overlap by roughly 100 m.

Shapely reports that union as a **single `Polygon`**, because it is: the two
lobes are connected, through a neck about 100 m wide. `polygon_parts` looks
for a `MultiPolygon` to split and sees nothing to do, so one request goes out
for a dumbbell-shaped area, and osmnx returns the western lobe alone — exactly
the failure its own comment documents for MultiPolygons, one level subtler.

The experiment that settled it, on the identical polygon:

| Request | Nodes | Longitude reached | Mumbra | Diva |
|---|---|---|---|---|
| the part as built | 2,457 | 73.0097 | 1,456 m | 3,368 m |
| `buffer(0)`-cleaned | 2,457 | 73.0097 | 1,456 m | 3,368 m |
| **its convex hull** | **3,339** | **73.0562** | **24 m** | **59 m** |
| one station's own buffer | 225 | — | 24 m | — |

Same geometry library, same osmnx, same Overpass; only the shape's waist
differs. The data was never missing.

### 12.3 The fix: check the result, not the recipe

The tempting fix is to make the polygon better — split on narrow necks, or
request the convex hull. Both are guesses about which shapes osmnx will
mishandle, and §11 is a standing reminder of what guessing costs.

`repair_station_coverage` does not look at the shape at all. It measures the
one property the download exists to provide — **street near each station** —
and when a station is missed, re-fetches that station's own buffer. A
single-station buffer is a circle, which has no second lobe to lose.

Two consequences follow from the check being about the *result*:

- **No cache format bump.** Provenance could never have caught this: the
  marker said 2 of 2 and meant it. A check that does not care which code wrote
  the file does not need a version to tell versions apart — so the check runs
  on cached batches too, and `CACHE_FORMAT_VERSION` stayed at 3 rather than
  invalidating all sixteen batches to repair one.
- **A failed re-fetch and an empty one are different.** An unreachable buffer
  is a hole and blocks the stamp (§11's lesson). An *empty* buffer — Overpass
  answered, there is genuinely no walkable way in that circle — is a fact
  about Mumbai, and blocking on it would re-download the batch for ever
  without the answer ever changing.

### 12.4 Result

```
stations                                          191
stations_with_walk_network                        191     (was 189)
repaired_caches_rewritten                           2
station_buffers_refetched                           3
exported_nodes                                 71,855     (was 71,199)
exported_edges                                190,548     (was 188,980)
No errors. Feed is valid by our own checks.
```

Three stations were repaired, not two. **MANASAROVAR**, in batch 04, had the
same truncation and had never shown up as an error: after all sixteen batches
were merged, a neighbouring batch happened to cover it. Its own batch had
missed it, the final gate could not see that, and nothing would have — the
per-batch check found a silent truncation that the end-to-end gate is
structurally unable to detect.

The downstream *feed* is unchanged: still 152 direct footpaths and 362 after
closure, longest still 7,183 m, and the oracle still agrees on 1000/1000
queries. This fixed coverage, not routing.

What it changed is who can be routed. From `docs/BENCHMARKS.md`, regenerated
on the repaired graph:

| | before | after |
|---|---|---|
| Walk graph reaches | 189 of 191 stations | **191 of 191** |
| Door-to-door sample answered | 88 of 100 | **90 of 100** |
| `/health` `stops_with_walk_access` | 189 | **191** |

Two of the twelve unanswered door-to-door queries were not hard problems; the
origin simply had no walkable path to any station, because the station nearest
it had been left out of the walk network. A query from a street corner 567 m
from Mumbra now returns a journey:

```
option 2: depart 09:00:00, arrive 10:32:40 (1h32m, 1 transfer, 11m walking)
    walk  7m  origin -> MUMBRA (567 m)
    train 48m  MUMBRA 09:11:00 -> DADAR 09:59:00  [96618 Csmt, slow, AC]
    train 17m  DADAR 10:12:00 -> CHURCHGATE 10:29:00  [94026 Churchgate, fast, AC]
    walk  3m  CHURCHGATE -> destination (274 m)
```

Before the repair the nearest walk node to Mumbra was 1,456 m away and the
station was dropped from the network entirely, so this query had no answer at
all — not a slow one, none.

### 12.5 Proving the tests can fail

`pipeline/tests/test_walkgraph_cache.py` grew from 11 to 27 tests. Twelve
deliberate regressions, all caught:

| Mutation | Caught by |
|---|---|
| `uncovered_stations`: `>` becomes `<` | `test_the_lobe_that_batch_eleven_lost` |
| `uncovered_stations`: `min` becomes `max` | `test_the_nearest_node_decides_not_the_first` |
| a graph with no nodes misses nothing | `test_a_graph_with_no_nodes_misses_every_station` |
| the coverage check is skipped entirely | `test_each_uncovered_station_gets_its_own_fetch` |
| only the first missed station is re-fetched | `test_each_uncovered_station_gets_its_own_fetch` |
| an unreachable re-fetch is not counted | `test_an_unreachable_repair_is_counted_so_the_batch_is_not_stamped` |
| an *empty* re-fetch counted as unreachable | `test_an_empty_own_buffer_is_not_an_unreachable_one` |
| a station that stays uncovered goes unreported | `test_a_station_that_stays_uncovered_does_not_block_the_stamp` |
| cached batches skip the coverage check | `test_a_truncated_cache_is_repaired_and_written_back` |
| a repair is never written back to disk | `test_a_truncated_cache_is_repaired_and_written_back` |
| a repair re-invents the part counts as 1/1 | `test_a_truncated_cache_is_repaired_and_written_back` |
| a **partly** repaired cache is written back anyway | `test_a_partly_repaired_cache_is_not_written_back` |

The last one is the subtle one, and it survived the first round of mutation
testing. If three stations are missed and two repair, the graph in memory is
better than the file on disk — but writing it back under a marker that still
says "current" caches a hole, which is §11 again with a nicer cause. It took
a test with a *mixed* outcome to pin down; a test where everything fails and
a test where everything succeeds both pass either way.

## 13. Phase 9 — BEST buses: investigation report

The brief listed city buses as a stretch goal. Metro turned out to be sitting
inside `mumbaidb.zip` already (§10), so the first question was whether buses
were too.

**They are. They are also not routable.** This section is the evidence, and
`make bus-report` reproduces every number in it.

### 13.1 The archive has a second, undocumented format

`mumbaidb.zip` carries two unrelated layouts. Suburban rail is
`local/<LINE>/` — an `index` plus one binary file per station. Buses are
`bus/<OPERATOR>/`, three flat files:

```
bus/BEST/EN_b1   176 KB   routes:  "1(Up),0,0,1,2,2,3,..."   indices into b2
bus/BEST/EN_b2    94 KB   stops:   "MAHIM CHURCH/ BUS STATION:MAHIM (W)"
bus/BEST/EN_b3   6.6 MB   times:   [binary index][JSON blobs]
```

All three are stored as the **bitwise complement** of UTF-8 — every byte is
`255 - b`. `EN_b3`'s index is plain big-endian and is *not* complemented; only
the blobs it points at are. That is obfuscation, not encryption, and the
decoder is `pipeline/busdb.py`.

Six Mumbai-region operators are present (the archive also ships Kolhapur,
Pune and an empty Delhi tree):

| operator | stops | route numbers | directions | trips |
|---|---|---|---|---|
| BEST | 2,705 | 621 | 1,063 | 80,666 |
| TMT | 605 | 97 | 190 | 6,612 |
| NMMT | 1,216 | 137 | 250 | 3,183 |
| VVMT | 380 | 31 | 61 | 2,015 |
| KDMT | 482 | 70 | 116 | 1,670 |
| MBMT | 370 | 22 | 42 | 1,465 |
| **total** | **5,758** | **978** | **1,722** | **95,611** |

### 13.2 Why it cannot be routed: one time per trip

A decoded `EN_b3` blob looks like this, in full:

```json
{"time_text": "12:00 AM MAHIM CHURCH/ BUS STATION:MAHIM (W) - COLABA DEPOT:ELECTRIC HOUSE:COLABA\n
               01:05 AM MAHIM CHURCH/ BUS STATION:MAHIM (W) - COLABA DEPOT:ELECTRIC HOUSE:COLABA\n
               02:00 AM MAHIM CHURCH/ BUS STATION:MAHIM (W) - COLABA DEPOT:ELECTRIC HOUSE:COLABA"}
```

One line per trip, and each line states **when the bus leaves its first stop**
and nothing else. There is no arrival at the terminus, so there is not even a
total running time to spread across the route.

Route 1(Up) has 43 stops. The source states **1 of its 43 times.**

This was checked exhaustively rather than sampled — every blob of every
operator, 95,611 trip lines in all:

```
trip_lines_with_more_than_one_time                  0
```

GTFS `stop_times` needs an arrival and a departure at every stop of every
trip. Building that here means inventing 42 times out of 43, and the project's
rule is that missing data fails loudly and is never filled in. **So buses stay
out of the feed.**

`make bus-report` **exits non-zero** if that ever stops being true. If a
future archive ships running times, the report raises `timetable_shape_changed`
rather than quietly continuing to agree with this section.

### 13.3 The second blocker: no coordinates

Bus stops carry a name and an area — `SHITALADEVI MANDIR:MAHIM (W)` — and no
latitude or longitude. Suburban matching has a safety net in
`all_stations_lat_lon.csv` (§10.5); it covers none of the 5,758 bus stops.

Resolving them would mean fuzzy-matching 5,758 names against OSM with nothing
to check the result against. Metro needed careful work for 68 stations with
two structural checks available. This is 85× the names with neither check.

### 13.4 There is a usable feed elsewhere — and it has a different problem

Since the archive cannot supply times, the obvious next question is whether
anyone else publishes them. BEST has no official GTFS download. Two community
feeds exist:

| source | licence | verdict |
|---|---|---|
| [croyla/mumbai-gtfs](https://github.com/croyla/mumbai-gtfs) | **MIT-0** | usable |
| [reclaimchennai/India_GTFS](https://github.com/reclaimchennai/India_GTFS) | **none** | unusable — no licence means all rights reserved |

The MIT-0 feed is real and current (`feed_start_date` 2026-12-20, end
2027-06-18, published by BLRTransit):

| | this feed | Lokal today |
|---|---|---|
| agencies | 5 (BEST, TMT, NMMT, KDMT, VVMT) | 2 |
| routes | 1,402 | 12 |
| trips | 93,072 | 3,954 |
| stops | 9,482, **all with coordinates** | 191 |
| stop_times | **2,683,250** | 71,110 |

So the data exists. The problem is what it does to the architecture.

### 13.5 The wall: transitive closure does not survive 9,482 stops

RAPTOR requires a **transitively closed** footpath set. That requirement is
load-bearing, not decorative — §8.3 records what happened when it was
bounded — and closure turns every connected component into a clique, costing
`n(n-1)` entries for a component of size `n`.

Today that is affordable: 23 components, the largest 10 stations, 362
footpaths total. Adding the bus feed at the current 1,300 m cap:

| | stops | components | largest | **closure** |
|---|---|---|---|---|
| today | 191 | 23 | 10 | **362** |
| + buses | 9,673 | 41 | **8,834** | **78,499,808** |

Nine out of ten stops collapse into a single component, and the footpath table
goes from 362 entries to **78.5 million** — around 217,000×. RAPTOR relaxes
footpaths from every marked stop on every round, so this is not a storage
problem that a bigger machine fixes; it is the inner loop.

Lowering the cap does not rescue it gently. Sweeping it shows a **percolation
threshold between 300 m and 400 m**:

| cap | direct pairs | components | largest | closure |
|---|---|---|---|---|
| 150 m | 14,796 | 3,416 | 68 | 52,428 |
| 200 m | 20,812 | 2,431 | 153 | 137,722 |
| 300 m | 36,681 | 1,017 | 482 | 1,287,626 |
| 400 m | 57,523 | 487 | **4,336** | 22,333,840 |
| 600 m | 112,395 | 209 | 7,470 | 56,103,520 |
| 1,300 m | 412,043 | 41 | 8,834 | 78,499,808 |

Between 300 m and 400 m a giant component forms and the closure explodes by
17×. Below the threshold the network is a mist of small components; above it,
one blob. There is no comfortable middle.

And the threshold is in the wrong place. Staying under it means a cap around
200 m — but the interchanges Lokal depends on are all longer than that:

| interchange | walk |
|---|---|
| Ghatkopar ↔ Metro Ghatkopar | 134 m |
| Andheri ↔ Metro Andheri | 410 m |
| CSMT ↔ Metro CSMT | 516 m |
| Churchgate ↔ Metro Churchgate | 559 m |
| Dadar ↔ Metro Dadar | 781 m |

A single global cap cannot serve both. At 200 m the metro stops connecting to
the suburban network at all, which is most of what Phase 8 was for.

### 13.6 Conclusion

Buses are **not** a data-sourcing problem, which is what the stretch goal
assumed. They are an architecture problem:

1. The archive we already have cannot supply stop times, and never could.
2. A properly licensed feed that *can* exists and is current.
3. Adding it breaks the footpath design — not at the margin, but by two
   orders of magnitude, and lowering the cap to compensate breaks Metro.

Doing this properly means replacing the global transitive closure with
something that does not form cliques — per-mode caps, a stop-clustering step
that collapses a bus shelter pair into one node before closure, or dropping
the closure requirement and using a RAPTOR variant that relaxes footpaths
differently. Each of those is a redesign of the part of the engine the oracle
currently proves correct, so none of them is a small change.

**Buses are therefore out of scope until that redesign is chosen.** The
decoder, the report and this measurement stay in the repo so the decision can
be revisited with evidence instead of guesses.

### 13.7 Update: the third option is now built

The third option above — dropping the closure requirement — is implemented as
`raptor.DijkstraFootpaths` (docs/ARCHITECTURE.md, "Two footpath strategies,
one answer"). It relaxes a round's footpaths with a multi-source Dijkstra over
the directly routed edges instead of scanning the closed set, so the feed no
longer has to hold the closure at all.

It is verified to the same standard as the rest of the engine: identical
journeys to the closure strategy on 1000 seeded queries over the real feed and
1000 over the generated network, with the single tie documented there. Building
it also exposed a latent inconsistency in this pipeline — the closure was
priced in metres while the engine relaxes whole seconds, so 166 of 362 entries
claimed a walk 1–3 seconds faster than their own legs. That is fixed (§8.3).

**What this does and does not unblock.** It removes the *quadratic storage*
objection, which was the hard one: the engine no longer needs 78,499,808
footpath entries to route over a bus feed. The remaining objections from
§13.1–13.4 stand untouched and are each sufficient on their own:

1. The archive in `data/raw/` still has no intermediate stop times.
2. A licensed feed that does exist (croyla/mumbai-gtfs, MIT-0) would still add
   9,482 stops and 2,683,250 stop_times, which is a different performance
   question this measurement says nothing about.
3. The per-mode cap problem (§13.5) is unchanged: 200 m fragments the bus
   network, 1,300 m is needed for the metro interchanges.

So buses remain out of scope. The difference is that they are now blocked on
work that has been measured rather than on a design that could not be made to
work at all.
