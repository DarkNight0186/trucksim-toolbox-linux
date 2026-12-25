"""Makes a few mods, a profile, a log of a crashed session and one of the game's own archives. mods.py <documents folder> <game folder>"""
import sys, time, zipfile
d = sys.argv[1]
def mod(file, name, made, files, category="truck"):
    with zipfile.ZipFile(f"{d}/mod/{file}.scs", "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("manifest.sii", 'SiiNunit\n{\nmod_package : .package_name\n{\n package_version: "2.1"\n display_name: "%s"\n author: "Someone"\n category[]: "%s"\n%s}\n}\n'
                   % (name, category, ''.join(' compatible_versions[]: "%s"\n' % m for m in made)))
        for n, t in files.items(): z.writestr(n, t)
mod("volvo_fh6", "Volvo FH6 by Example", ["1.61.*"], {"vehicle/truck/volvo_fh6/interior.pmd": "x", "def/vehicle/truck/volvo.fh6/data.sii": "x", "def/economy_data.sii": "a"})
mod("real_economy", "Realistic Economy", [], {"def/economy_data.sii": "b", "def/police_data.sii": "b"}, "other")
mod("city_map", "Lakeside Map", ["1.62.*"], {"def/city/lakeside.sii": "x", "map/europe/sec+0001+0001.base": "x", "def/police_data.sii": "c"}, "map")
with zipfile.ZipFile(sys.argv[2] + "/def.scs", "w") as z:
    for t, n, p in [("germany", "Germany", 1.709), ("poland", "Poland", 1.499)]:
        z.writestr(f"def/country/{t}.sui", f'country_data : country.data.{t}\n{{\n\tname: "{n}"\n\tpos: (0, 0, 0)\n\tfuel_price: {p}\t# per litre\n}}\n')
mods = [("city_map", "Lakeside Map"), ("volvo_fh6", "Volvo FH6 by Example"), ("real_economy", "Realistic Economy")]
open(d + "/profiles/4A6F/profile.sii", "w").write("SiiNunit\n{\nuser_profile : _nameless.1 {\n active_mods: 3\n" + "".join(f' active_mods[{i}]: "{p}|{n}"\n' for i, (p, n) in enumerate(mods)) + "}\n\n}\n")
t = time.time() + 5
open(d + "/game.log.txt", "w").write(f"""************ : log created on : {time.strftime('%A %B %d %Y @ %H:%M:%S')}
00:00:00.000 : [sys] running on x86_64 / Linux
00:00:00.858 : Euro Truck Simulator 2 init ver.1.62.1.3s (rev. e03a6b98df74)
00:00:14.763 : <ERROR> [sdk] prism::sdk::lookup_channel: channel 'truck.adblue.consumption.average' not found
00:00:20.466 : [mods] Active 3 mods (local: 3, workshop: 0)
""" + "".join(f"00:00:20.466 : [mods] Active local mod {p} (name: {n}, version: 2.1, author: Someone)\n" for p, n in reversed(mods)) + """00:00:31.002 : <ERROR> [tobj] Can not open file '/material/ui/lakeside/sign.tobj'
00:41:07.120 : Game has been auto-saved.
00:43:59.871 : <ERROR> [model] Failed to load model geometry '/vehicle/truck/volvo_fh6/interior.pmd'
""")
