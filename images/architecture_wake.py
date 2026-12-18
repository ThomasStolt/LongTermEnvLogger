"""Regenerate the wake-cycle part of architecture.svg (to-scale bar, fan, Detail A with callouts and cursor).

The timings, callout texts and animation speeds are set below. Run: python3 images/architecture_wake.py
"""
import math
import re
import sys
from pathlib import Path

p = sys.argv[1] if len(sys.argv) > 1 else Path(__file__).with_name('architecture.svg')
s = open(p).read()
i = s.index('<!-- one wake of one sensor, to scale, with detail A -->')
s = s[:s.rindex('  <g>\n', 0, i)] + s[s.index('</svg>'):]

CY, BG, AMB, AMB_BG = '#7fd1ff', '#0b1e33', '#ffbf3c', '#3a2e0c'
X0, W, Y1, FT = 40, 1120, 488, 592
TY = [614, 646, 678, 710]                       # callout tiers
LY = {'esp': 746, 'sht': 778, 'wifi': 810}       # lanes
LH, CH, CW = 24, 26, 8.45
YA = LY['wifi'] + LH + 14                        # ms axis
H = YA + 50
s = re.sub(r'viewBox="0 0 1200 \d+" width="1200" height="\d+"', f'viewBox="0 0 1200 {H}" width="1200" height="{H}"', s, count=1)
s = re.sub(r'<rect width="1200" height="\d+"', f'<rect width="1200" height="{H}"', s)

# ---- timing (ms) and motion ----
TOT = 1300.0
X = lambda t: X0 + W * t / TOT
BOOT, ADC, SHT, CON, READ, UDP = 140, 145, 153.3, 1245, 1246, 1286
SECTIONS = [  # key, t0, t1, lane, callout, short (cursor stops)
    ('power', 0, 0, 'esp', 'Power on · TPL5111 switches the regulator on', True),
    ('boot', 0, BOOT, 'esp', 'ROM boot + SDK init · ≈ 140 ms', False),
    ('adc', BOOT, ADC, 'esp', 'setup() + ADC battery check · ≈ 5 ms', True),
    ('sht', ADC, SHT, 'sht', 'SHT40 measures · 8.3 ms', True),
    ('wifi', ADC, CON, 'wifi', 'WiFi connect to learned access point · ≈ 1100 ms', False),
    ('read', CON, READ, 'sht', 'Stored result read out (I²C) · ≈ 1 ms', True),
    ('udp', READ, UDP, 'wifi', 'UDP → OK · ≈ 40 ms', True),
    ('done', UDP, UDP, 'esp', 'DONE → power off · at ≈ 1290 ms', True)]
V, STOP, RAMP = TOT / 16.0, 1.0, 0.4             # cruise speed (ms/s), stop length (s), ramp length (s)
ACC = V / RAMP
stops = sorted({(a + b) / 2 for _, a, b, _, _, sh in SECTIONS if sh})
segs, t, pos = [], 0.0, 0.0                       # (anim t0, anim t1, pos0, pos1, kind)


def move(to):
    global t, pos
    D = to - pos
    if D <= 0:
        return
    if D >= V * RAMP:                             # ramp up, cruise, ramp down
        d = V * RAMP / 2
        segs.append((t, t + RAMP, pos, pos + d, 'in')); t += RAMP; pos += d
        cr = (D - 2 * d) / V
        if cr > 0:
            segs.append((t, t + cr, pos, to - d, 'lin')); t += cr; pos = to - d
        segs.append((t, t + RAMP, pos, to, 'out')); t += RAMP; pos = to
    else:                                         # short hop, same acceleration
        th, mid = math.sqrt(D / ACC), pos + D / 2
        segs.append((t, t + th, pos, mid, 'in')); t += th
        segs.append((t, t + th, mid, to, 'out')); t += th; pos = to


for q in stops:
    move(q)
    st = 1.5 if q == 0 else STOP                  # power on holds a little longer
    segs.append((t, t + st, q, q, 'hold')); t += st
move(TOT)
DUR = t


def A(ts, leave=False):
    for a0, a1, p0, p1, k in segs:
        if k == 'hold':
            if ts == p0:
                return a1 if leave else a0
            continue
        if p0 <= ts <= p1 and not (leave and ts == p1):
            f = (ts - p0) / (p1 - p0)
            return a0 + (a1 - a0) * {'in': math.sqrt(f), 'out': 1 - math.sqrt(max(0.0, 1 - f)), 'lin': f}[k]
    return DUR


def span(key):
    _, t0, t1, _, _, short = [x for x in SECTIONS if x[0] == key][0]
    a0 = A(t0, leave=(t0 in stops and key != 'power' and t0 != t1))
    a1 = A((t0 + t1) / 2, leave=True) if short else A(t1)
    return a0 / DUR, max(a1, A(t1)) / DUR if not short else a1 / DUR


def anim(attr, base, hi, key):
    a0, a1 = span(key)
    common = f'attributeName="{attr}" dur="{DUR:.2f}s" repeatCount="indefinite" calcMode="discrete"'
    if a0 <= 0:
        return f'<animate {common} values="{hi};{base}" keyTimes="0;{a1:.4f}"/>'
    return f'<animate {common} values="{base};{hi};{base}" keyTimes="0;{a0:.4f};{min(a1, .9999):.4f}"/>'


# ---- drawing ----
out = ['<!-- one wake of one sensor, to scale, with detail A -->',
       f'<text x="{X0}" y="{Y1 - 12}" class="s" style="letter-spacing:.06em">ONE WAKE OF ONE SENSOR · TO SCALE · ONE CYCLE ≈ 301 S</text>']
awake = 1.3 * W / 301.3; half = (W - awake) / 2; ml, mr = X0 + half, X0 + half + awake; cx = (ml + mr) / 2
out += [f'<polygon points="{ml:.2f},{Y1 + 34} {mr:.2f},{Y1 + 34} {X0 + W + 10},{FT} {X0 - 10},{FT}" fill="{CY}" fill-opacity=".05"/>',
        f'<path d="M{ml:.2f} {Y1 + 34} L{X0 - 10} {FT} M{mr:.2f} {Y1 + 34} L{X0 + W + 10} {FT}" stroke="{CY}" stroke-width="1" stroke-dasharray="6 4" fill="none"/>']
for x, w, lab in [(X0, half, 'Asleep · power cut · 35 nA'), (ml, awake, ''), (mr, half, 'Asleep · until the next wake')]:
    out.append(f'<rect x="{x:.2f}" y="{Y1}" width="{w:.2f}" height="34" fill="{CY}" fill-opacity=".06" stroke="{CY}" stroke-width="1.2"/>')
    if lab:
        out.append(f'<text x="{x + (34 if x > ml else 10):.1f}" y="{Y1 + 21}" class="t" style="font-size:16px">{lab}</text>')
out += [f'<rect x="{cx - 390:.1f}" y="542" width="780" height="22" fill="{BG}"/>',
        f'<text x="{cx:.1f}" y="558" text-anchor="middle" class="s">DETAIL A · AWAKE ≈ 1.3 S (0.4 % OF THE CYCLE) · SCALE ≈ 230 : 1 · TYPICAL VALUES</text>',
        f'<rect x="{X0 - 10}" y="{FT}" width="{W + 20}" height="{H - FT - 10}" fill="none" stroke="{CY}" stroke-width="1" stroke-dasharray="8 4 2 4"/>']
# lane blocks
for key, t0, t1, lane, _, _ in SECTIONS:
    if t0 == t1:
        continue
    x0 = X(t0); w = max(X(t1) - x0, 2.5)
    out.append(f'<rect x="{x0:.1f}" y="{LY[lane]}" width="{w:.1f}" height="{LH}" fill="{CY}" fill-opacity=".08" stroke="{CY}" stroke-width="1.2">'
               + anim('fill-opacity', '.08', '.4', key) + anim('fill', CY, AMB, key) + anim('stroke', CY, AMB, key) + '</rect>')


def idle(lane, t0, t1, lab):
    y = LY[lane] + LH / 2; xm = (X(t0) + X(t1)) / 2
    return [f'<path d="M{X(t0):.1f} {y} H{X(t1):.1f}" stroke="{CY}" stroke-width="1" stroke-dasharray="2 4" fill="none"/>',
            f'<rect x="{xm - len(lab) * 4.3 - 8:.1f}" y="{y - 11}" width="{len(lab) * 8.6 + 16:.1f}" height="22" fill="{BG}"/>',
            f'<text x="{xm:.1f}" y="{y + 5}" text-anchor="middle" class="s" style="font-size:14px">{lab}</text>']


out += idle('esp', ADC, UDP, 'ESP8266 · waits for WiFi') + idle('sht', SHT, CON, 'SHT40 · holds the result')
for t_mark in (0, UDP):                           # power on / power off
    out.append(f'<path d="M{X(t_mark):.1f} {LY["esp"] - 4} V{LY["wifi"] + LH + 4}" stroke="#ffffff" stroke-width="1.5"/>')
out.append(f'<path d="M{X0} {YA} H{X0 + W}" stroke="{CY}" stroke-width="1"/>')
for tt in range(0, 1301, 50):
    x = X(tt)
    out.append(f'<path d="M{x:.1f} {YA} v{6 if tt % 100 == 0 else 3}" stroke="{CY}" stroke-width="1"/>')
    if tt % 200 == 0:
        out.append(f'<text x="{x:.1f}" y="{YA + 22}" text-anchor="middle" class="s" style="font-size:13.5px">{tt} ms</text>')


def callout(key, tx, target_y, tier, side):
    text = [x for x in SECTIONS if x[0] == key][0][4]
    w = len(text) * CW + 16; y = TY[tier]
    bx = tx + 6 if side == 'right' else (tx - 6 - w if side == 'left' else tx - w / 2)
    lead = (f'M{tx:.1f} {target_y} V{y} H{bx:.1f}' if side == 'right' else
            f'M{tx:.1f} {target_y} V{y} H{bx + w:.1f}' if side == 'left' else f'M{tx:.1f} {target_y} V{y + CH / 2}')
    return [f'<circle cx="{tx:.1f}" cy="{target_y}" r="2.6" fill="{CY}"/>',
            f'<path d="{lead}" stroke="{CY}" stroke-width="1" fill="none"/>',
            f'<rect x="{bx:.1f}" y="{y - CH / 2}" width="{w:.1f}" height="{CH}" fill="{BG}" stroke="{CY}" stroke-width="1">'
            + anim('fill', BG, AMB_BG, key) + anim('stroke', CY, AMB, key) + anim('stroke-width', '1', '2', key) + '</rect>',
            f'<text x="{bx + 8:.1f}" y="{y + 5}" class="t" style="font-size:14px">{text}</text>']


top = LY['esp']
out += callout('power', X(0) + 1, top, 0, 'right')
out += callout('boot', X(BOOT / 2), top, 1, 'right')
out += callout('adc', X((BOOT + ADC) / 2), top, 2, 'right')
out += callout('sht', X((ADC + SHT) / 2) + 2, LY['sht'], 3, 'right')
out += callout('wifi', X((ADC + CON) / 2), LY['wifi'], 3, 'center')
out += callout('done', X(UDP), top, 0, 'left')
out += callout('udp', X((READ + UDP) / 2), LY['wifi'], 1, 'left')
out += callout('read', X((CON + READ) / 2), LY['sht'], 2, 'left')
# cursor
kt = [0.0] + [a1 / DUR for _, a1, _, _, _ in segs]; kt[-1] = 1.0
vals = [f'{X(0) - X0:.2f} 0'] + [f'{X(p1) - X0:.2f} 0' for _, _, _, p1, _ in segs]
SPL = {'in': '0.3333 0 0.6667 0.3333', 'out': '0.3333 0.6667 0.6667 1', 'lin': '0 0 1 1', 'hold': '0 0 1 1'}
out.append(f'<rect x="{X0 - 1.5}" y="{LY["esp"] - 8}" width="3" height="{LY["wifi"] + LH + 16 - LY["esp"]}" rx="1.5" fill="#ffffff">'
           f'<animateTransform attributeName="transform" type="translate" dur="{DUR:.2f}s" repeatCount="indefinite" calcMode="spline" '
           f'values="{";".join(vals)}" keyTimes="{";".join(f"{k:.5f}" for k in kt)}" keySplines="{";".join(SPL[k] for *_, k in segs)}"/></rect>')
s = s.replace('</svg>', '  <g>\n    ' + '\n    '.join(out) + '\n  </g>\n</svg>')
open(p, 'w').write(s)
print('ok', round(DUR, 2), 's,', H, 'px high')
