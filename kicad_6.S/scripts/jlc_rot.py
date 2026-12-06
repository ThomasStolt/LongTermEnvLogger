"""Rotation/offset of JLCPCB (EasyEDA) footprints vs. our KiCad footprints, by pad-number matching.

Run with KiCad's Python after any placement change; it also rewrites production/CPL_JLCPCB.csv:
  python3 ee_pads.py ee_pads.json <LCSC codes from production/BOM_JLCPCB.csv>
  /Applications/KiCad/KiCad.app/Contents/Frameworks/Python.framework/Versions/3.9/bin/python3 jlc_rot.py
Writes jlc_fix.json: ref -> (mid_x, mid_y_kicad, rot, rms); CPL Mid Y = -mid_y_kicad."""
import csv, json, math, os, sys
import pcbnew
HERE = os.path.dirname(os.path.abspath(__file__))
P = os.path.dirname(HERE)
ee = json.load(open(os.path.join(HERE, 'ee_pads.json')))
code = {}
for r in csv.DictReader(open(P + '/production/BOM_JLCPCB.csv')):
    for d in r['Designator'].split(','): code[d.strip()] = r['LCSC Part #']
import glob
b = pcbnew.LoadBoard(glob.glob(P + '/*.kicad_pcb')[0]); mm = pcbnew.ToMM   # the project's only board
res = {}
for f in b.GetFootprints():
    ref = f.GetReference()
    if ref not in code: continue
    ours = {}
    for p in f.Pads():
        if p.GetNumber(): ours.setdefault(p.GetNumber(), []).append((mm(p.GetPosition().x), mm(p.GetPosition().y)))
    theirs = {}
    for x, y, n in ee[code[ref]]['pads']:
        theirs.setdefault(n, []).append((x, y))
    common = [n for n in ours if n in theirs and len(ours[n]) == len(theirs[n])]
    geo = not common
    if geo:   # numbering differs (e.g. switch pads 1-4 vs 1/1/2/2): match by position only
        ours = {'*': [q for v in ours.values() for q in v]}; theirs = {'*': [q for v in theirs.values() for q in v]}
        common = ['*'] if len(ours['*']) == len(theirs['*']) else []
    if not common:
        print(f'{ref}: cannot match pads'); continue
    best = None
    for th in (0, 90, 180, 270):
        c, s = math.cos(math.radians(th)), math.sin(math.radians(th))
        R = lambda x, y: (x * c + y * s, -x * s + y * c)       # KiCad: positive angle = counter-clockwise on screen
        # translation from per-number centroids
        dx = dy = 0; k = 0
        for n in common:
            ox = sum(p[0] for p in ours[n]) / len(ours[n]); oy = sum(p[1] for p in ours[n]) / len(ours[n])
            rx, ry = zip(*[R(*p) for p in theirs[n]]); dx += ox - sum(rx) / len(rx); dy += oy - sum(ry) / len(ry); k += 1
        dx /= k; dy /= k
        err = 0; m = 0
        for n in common:
            for p in theirs[n]:
                tx, ty = R(*p); tx += dx; ty += dy
                err += min((tx - q[0]) ** 2 + (ty - q[1]) ** 2 for q in ours[n]); m += 1
        rms = math.sqrt(err / m)
        cand = (rms, th, dx, dy)
        if best is None or rms < best[0] - 1e-3 or (abs(rms - best[0]) < 1e-3 and th == round(f.GetOrientationDegrees()) % 360):
            best = cand
    rms, th, dx, dy = best
    kx, ky, kr = mm(f.GetPosition().x), mm(f.GetPosition().y), round(f.GetOrientationDegrees()) % 360
    res[ref] = (round(dx, 4), round(dy, 4), th, round(rms, 3))
    flag = '' if (th == kr and math.hypot(dx - kx, dy - ky) < 0.05) else '  <-- differs'
    if len(common) > 2 or flag or geo:
        print(f"{ref:7} {code[ref]:9} pads {('geo' if geo else len(common)):>3}  kicad rot {kr:3} @({kx:.2f},{ky:.2f})  jlc rot {th:3} @({dx:.2f},{dy:.2f}) rms {rms:.3f}{flag}")
json.dump(res, open(os.path.join(HERE, 'jlc_fix.json'), 'w'), indent=1)
with open(P + '/production/CPL_JLCPCB.csv', 'w', newline='\r\n') as f:
    f.write('Designator,Mid X,Mid Y,Layer,Rotation\n')
    key = lambda r: (''.join(c for c in r if not c.isdigit()), int(''.join(c for c in r if c.isdigit()) or 0))
    for ref in sorted(res, key=key):
        x, y, rot, _ = res[ref]
        f.write('%s,%.4fmm,%.4fmm,Top,%.1f\n' % (ref, x, -y, rot))
