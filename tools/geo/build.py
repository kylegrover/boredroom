#!/usr/bin/env python3
"""Rebuild the world-flags and world-map packs from public source data.

Inputs (download them yourself; they are not committed):
  --countries  ne_50m_admin_0_countries.geojson   (Natural Earth, public domain)
  --places     ne_10m_populated_places_simple.geojson (Natural Earth, public domain)
  --flags      flags/4x3 folder from the flag-icons npm package (MIT)

Outputs: packs/world-flags/notes.jsonl, packs/world-flags/assets/flags/*.svg,
packs/world-map/notes.jsonl. Standard library only; run with python3 -I.
"""
import argparse, json, math, os, shutil, sys

# 193 UN member states plus the two UN observer states and two widely
# quizzed partially recognised states.
STATES = set("""
AD AE AF AG AL AM AO AR AT AU AZ BA BB BD BE BF BG BH BI BJ BN BO BR BS BT BW BY BZ
CA CD CF CG CH CI CL CM CN CO CR CU CV CY CZ DE DJ DK DM DO DZ EC EE EG ER ES ET FI FJ
FM FR GA GB GD GE GH GM GN GQ GR GT GW GY HN HR HT HU ID IE IL IN IQ IR IS IT JM JO JP
KE KG KH KI KM KN KP KR KW KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MG MH MK ML
MM MN MR MT MU MV MW MX MY MZ NA NE NG NI NL NO NP NR NZ OM PA PE PG PH PK PL PT PW PY
QA RO RS RU RW SA SB SC SD SE SG SI SK SL SM SN SO SR SS ST SV SY SZ TD TG TH TJ TL TM
TN TO TR TT TV TZ UA UG US UY UZ VC VE VN VU WS YE ZA ZM ZW
VA PS XK TW
""".split())

NAMES = {  # short, common English names
    "CN": "China", "US": "United States", "CZ": "Czechia", "BS": "Bahamas",
    "GM": "Gambia", "CV": "Cabo Verde", "TL": "Timor-Leste", "CI": "Côte d'Ivoire",
    "FM": "Micronesia", "VA": "Vatican City", "CG": "Republic of the Congo",
    "CD": "DR Congo", "ST": "São Tomé and Príncipe", "SZ": "Eswatini",
}
ALIASES = {
    "CI": ["Ivory Coast"], "CZ": ["Czech Republic"], "TL": ["East Timor"],
    "CV": ["Cape Verde"], "US": ["USA", "United States of America"],
    "GB": ["UK", "Great Britain"], "MM": ["Burma"], "CD": ["Democratic Republic of the Congo", "Congo-Kinshasa"],
    "CG": ["Congo", "Congo-Brazzaville"], "SZ": ["Swaziland"], "MK": ["Macedonia"],
    "KR": ["Korea"], "VA": ["Vatican", "Holy See"], "TR": ["Türkiye"], "NL": ["Holland"],
}
# Capital fixes where the source has none or several for one country.
CAPITALS = {
    "BO": ["Sucre", "La Paz"], "ZA": ["Pretoria", "Cape Town", "Bloemfontein"],
    "NL": ["Amsterdam"], "MY": ["Kuala Lumpur"], "CI": ["Yamoussoukro", "Abidjan"],
    "LK": ["Sri Jayawardenepura Kotte", "Colombo"], "BN": ["Bandar Seri Begawan"],
    "PS": ["Ramallah", "East Jerusalem"], "IL": ["Jerusalem"], "XK": ["Pristina"],
    "TW": ["Taipei"], "VA": ["Vatican City"], "MC": ["Monaco"], "SG": ["Singapore"],
    "NR": ["Yaren"], "KI": ["South Tarawa", "Tarawa"], "TV": ["Funafuti"], "PW": ["Ngerulmud"],
    "MH": ["Majuro"], "FM": ["Palikir"], "BI": ["Gitega", "Bujumbura"], "EG": ["Cairo"],
    "ID": ["Jakarta"], "BJ": ["Porto-Novo", "Cotonou"], "TZ": ["Dodoma", "Dar es Salaam"],
    "MM": ["Naypyidaw"], "CH": ["Bern"], "SZ": ["Mbabane", "Lobamba"], "YE": ["Sanaa"],
    "DK": ["Copenhagen"], "KZ": ["Astana"], "JP": ["Tokyo"], "PH": ["Manila"], "MA": ["Rabat"],
    "NG": ["Abuja"], "CL": ["Santiago"], "CO": ["Bogotá"], "US": ["Washington, D.C.", "Washington"],
}


def slug(s):
    out = []
    for ch in s.lower():
        out.append(ch if ch.isalnum() else "-")
    return "-".join(p for p in "".join(out).split("-") if p)


def dp(points, tol):
    """Douglas-Peucker simplification of an open polyline."""
    if len(points) < 3:
        return points
    keep = [False] * len(points)
    keep[0] = keep[-1] = True
    stack = [(0, len(points) - 1)]
    while stack:
        a, b = stack.pop()
        ax, ay = points[a]; bx, by = points[b]
        dx, dy = bx - ax, by - ay
        norm = math.hypot(dx, dy)
        best, idx = -1.0, -1
        for i in range(a + 1, b):
            px, py = points[i]
            if norm == 0:
                d = math.hypot(px - ax, py - ay)
            else:
                d = abs(dy * px - dx * py + bx * ay - by * ax) / norm
            if d > best:
                best, idx = d, i
        if best > tol and idx > 0:
            keep[idx] = True
            stack.append((a, idx)); stack.append((idx, b))
    return [p for p, k in zip(points, keep) if k]


def ring_area(r):
    return abs(sum(r[i][0] * r[i - 1][1] - r[i - 1][0] * r[i][1] for i in range(len(r)))) / 2


def polygons(geom):
    if geom["type"] == "Polygon":
        return [geom["coordinates"]]
    return geom["coordinates"]


def shape_path(geom, tol=0.04, min_area=0.02):
    rings = []
    for poly in polygons(geom):
        for i, ring in enumerate(poly):
            rings.append((i == 0, ring))
    outers = [r for o, r in rings if o]
    largest = max(outers, key=ring_area)
    parts = []
    minx = miny = math.inf; maxx = maxy = -math.inf
    for outer, ring in rings:
        a = ring_area(ring)
        if ring is not largest and a < min_area:
            continue
        pts = dp(ring, tol if a > 1 else tol / 4)
        if len(pts) < 4:
            pts = ring if len(ring) <= 12 else dp(ring, tol / 8)
        cmd = []
        for j, (x, y) in enumerate(pts[:-1]):
            cmd.append(("M" if j == 0 else "L") + f"{x:.2f} {-y:.2f}".replace(".00", ""))
            minx, maxx = min(minx, x), max(maxx, x)
            miny, maxy = min(miny, -y), max(maxy, -y)
        parts.append("".join(cmd) + "Z")
    if maxx - minx > 180:
        # Crosses the antimeridian (Russia, Fiji, Kiribati): frame the
        # largest ring so map views stay local.
        xs = [p[0] for p in largest]; ys = [-p[1] for p in largest]
        minx, maxx, miny, maxy = min(xs), max(xs), min(ys), max(ys)
    return "".join(parts), [round(minx, 2), round(miny, 2), round(maxx, 2), round(maxy, 2)]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--countries", required=True)
    ap.add_argument("--places", required=True)
    ap.add_argument("--flags", required=True)
    ap.add_argument("--out", default=os.path.join(os.path.dirname(__file__), "..", "..", "packs"))
    a = ap.parse_args()

    feats = json.load(open(a.countries, encoding="utf-8"))["features"]
    places = json.load(open(a.places, encoding="utf-8"))["features"]
    caps = {}
    for p in places:
        q = p["properties"]
        if q.get("featurecla") in ("Admin-0 capital", "Admin-0 capital alt"):
            iso = q.get("iso_a2")
            if iso:
                caps.setdefault(iso, []).append((q["featurecla"] != "Admin-0 capital", q["name"]))

    flags_out = os.path.join(a.out, "world-flags", "assets", "flags")
    os.makedirs(flags_out, exist_ok=True)
    flag_rows, map_rows, seen = [], [], set()
    for f in feats:
        q = f["properties"]
        iso = q["ISO_A2_EH"]
        if iso == "-99":
            iso = "X-" + slug(q["NAME"])[:12]
        name = NAMES.get(iso, q["NAME_EN"])
        region = q["SUBREGION"]
        path, bbox = shape_path(f["geometry"])
        state = iso in STATES
        if iso in seen:
            continue
        seen.add(iso)
        map_rows.append({
            "kind": "world-map/country",
            "fields": {"code": iso, "name": name, "region": region if state else "",
                       "state": "yes" if state else "", "shape": path, "bbox": bbox},
        })
        if not state:
            continue
        cap = CAPITALS.get(iso) or [n for _, n in sorted(caps.get(iso, []))]
        if not cap:
            print("no capital for", iso, name, file=sys.stderr)
        src = os.path.join(a.flags, iso.lower() + ".svg")
        if not os.path.exists(src):
            print("no flag for", iso, file=sys.stderr)
            continue
        shutil.copyfile(src, os.path.join(flags_out, iso.lower() + ".svg"))
        pop = max(int(q.get("POP_EST") or 1), 1)
        flag_rows.append({
            "kind": "world-flags/country",
            "difficulty": round(max(-1.5, min(1.5, (7.0 - math.log10(pop)) / 1.5)), 2),
            "fields": {"code": iso, "name": name, "aliases": ALIASES.get(iso, []),
                       "flag": f"assets/flags/{iso.lower()}.svg",
                       "capital": " | ".join(dict.fromkeys(cap)), "region": region,
                       "continent": q["CONTINENT"], "wikidata": q.get("WIKIDATAID", "")},
        })
    missing = STATES - {r["fields"]["code"] for r in flag_rows}
    if missing:
        print("missing states:", sorted(missing), file=sys.stderr)
    flag_rows.sort(key=lambda r: r["fields"]["code"])
    map_rows.sort(key=lambda r: r["fields"]["code"])
    for name, rows in (("world-flags", flag_rows), ("world-map", map_rows)):
        with open(os.path.join(a.out, name, "notes.jsonl"), "w", encoding="utf-8") as out:
            for r in rows:
                out.write(json.dumps(r, ensure_ascii=False, separators=(",", ":")) + "\n")
    print(f"{len(flag_rows)} flag notes, {len(map_rows)} map notes")


if __name__ == "__main__":
    main()
