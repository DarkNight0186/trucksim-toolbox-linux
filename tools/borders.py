"""Makes app/borders.json from the Natural Earth borders (public domain) in the npm packages world-atlas and us-atlas.
borders.py countries-50m.json states-10m.json"""
import json, sys
EUROPE = {"008":"al","040":"at","056":"be","070":"ba","100":"bg","112":"by","191":"hr","196":"cy","203":"cz","208":"dk","233":"ee","246":"fi","250":"fr","268":"ge","276":"de","300":"gr",
 "348":"hu","352":"is","372":"ie","380":"it","428":"lv","440":"lt","442":"lu","498":"md","499":"me","528":"nl","578":"no","616":"pl","620":"pt","642":"ro","643":"ru","688":"rs","703":"sk",
 "705":"si","724":"es","752":"se","756":"ch","792":"tr","804":"ua","807":"mk","826":"gb","020":"ad","438":"li","051":"am","031":"az"}
STATES = dict(zip("Alabama Arizona Arkansas California Colorado Connecticut Delaware Florida Georgia Idaho Illinois Indiana Iowa Kansas Kentucky Louisiana Maine Maryland Massachusetts Michigan Minnesota Mississippi Missouri Montana Nebraska Nevada New_Hampshire New_Jersey New_Mexico New_York North_Carolina North_Dakota Ohio Oklahoma Oregon Pennsylvania Rhode_Island South_Carolina South_Dakota Tennessee Texas Utah Vermont Virginia Washington West_Virginia Wisconsin Wyoming".split(),
 "al az ar ca co ct de fl ga id il in ia ks ky la me md ma mi mn ms mo mt ne nv nh nj nm ny nc nd oh ok or pa ri sc sd tn tx ut vt va wa wv wi wy".split()))
def arcs(t):
    sx, sy = t["transform"]["scale"]; tx, ty = t["transform"]["translate"]; out = []
    for a in t["arcs"]:
        x = y = 0; line = []
        for p in a:
            x += p[0]; y += p[1]; line.append((x * sx + tx, y * sy + ty))
        out.append(line)
    return out
def simplify(p, e):
    if len(p) < 3: return p
    (ax, ay), (bx, by) = p[0], p[-1]; dx, dy = bx - ax, by - ay; n = (dx * dx + dy * dy) ** .5; best, at = 0, 0
    for i in range(1, len(p) - 1):
        d = abs((p[i][0] - ax) * dy - (p[i][1] - ay) * dx) / n if n else ((p[i][0] - ax) ** 2 + (p[i][1] - ay) ** 2) ** .5
        if d > best: best, at = d, i
    return [p[0], p[-1]] if best <= e else simplify(p[:at + 1], e)[:-1] + simplify(p[at:], e)
def shapes(file, name, code, box):
    t = json.load(open(file)); lines = [simplify(a, .015) for a in arcs(t)]; out = {}
    for g in t["objects"][name]["geometries"]:
        c = code(g)
        if not c: continue
        for poly in [g["arcs"]] if g["type"] == "Polygon" else g["arcs"]:
            ring = []
            for i in poly[0]: # holes do not matter: the country inside is found first by its own, smaller shape
                a = lines[i] if i >= 0 else lines[~i][::-1]; ring += a[1:] if ring else a
            xs, ys = [p[0] for p in ring], [p[1] for p in ring]
            if len(ring) < 4 or max(xs) < box[0] or min(xs) > box[2] or max(ys) < box[1] or min(ys) > box[3]: continue
            out.setdefault(c, []).append([round(v * 100) for p in ring for v in p])
    return out
sys.setrecursionlimit(100000)
e = shapes(sys.argv[1], "countries", lambda g: "xk" if g["properties"]["name"] == "Kosovo" else EUROPE.get(g.get("id")), (-25, 33, 46, 72))
u = shapes(sys.argv[2], "states", lambda g: STATES.get(g["properties"]["name"].replace(" ", "_")), (-126, 24, -66, 50))
json.dump({"ets2": e, "ats": u}, open("app/borders.json", "w"), separators=(",", ":"))
print(len(e), len(u))
