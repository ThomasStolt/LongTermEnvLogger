"""Grid A* router used for the LTL V6.S routing (from the V5 router; keepout areas below are board-specific).
Top layer preferred; bottom layer (ground plane) only at high cost, so it is used for short hops.
Usage: router.py <board in> <board out> [net order...]"""
import heapq, math, sys, time
from array import array
import pcbnew

SRC, DST = sys.argv[1], sys.argv[2]
b = pcbnew.LoadBoard(SRC)
mm, MM = pcbnew.ToMM, pcbnew.FromMM

# ---- grid --------------------------------------------------------------------------------
X0, Y0, ST = 74.5, 67.5, 0.1
NX, NY = int(round((171 - X0) / ST)) + 1, int(round((139 - Y0) / ST)) + 1
N = NX * NY
F, B = 0, 1
CLR, MARGIN = 0.2, 0.09
W_THIN, W_PWR, VIA_D, VIA_DRILL = 0.25, 0.5, 0.6, 0.3
POWER = {'+3V3', '+4V2', '/BAT+', '/BAT_FUSED'}
# per class: radius around foreign copper where a track/via centre may not be
RAD = {'thin': CLR + W_THIN / 2 + MARGIN, 'pwr': CLR + W_PWR / 2 + MARGIN, 'via': CLR + VIA_D / 2 + MARGIN}
EDGE = {'thin': 0.5 + W_THIN / 2 + 0.05, 'pwr': 0.5 + W_PWR / 2 + 0.05, 'via': 0.5 + VIA_D / 2 + 0.05}
import os
COST_F, COST_B, COST_VIA = 1.0, 8.0, float(os.environ.get('COST_VIA', 150.0))   # COST_VIA: detour (in 0.1 mm) accepted to avoid one via

own = {c: [array('i', [0]) * N, array('i', [0]) * N] for c in RAD}   # 0 free, -1 blocked, >0 net id
no_via = bytearray(N)
netid, netname = {}, {}
copper = {}   # net -> [set(F cells), set(B cells)]

def nid(name):
    if name not in netid:
        netid[name] = len(netid) + 1; netname[netid[name]] = name
    return netid[name]

def cell(x, y): return int(round((y - Y0) / ST)) * NX + int(round((x - X0) / ST))
def xy(rem): return X0 + (rem % NX) * ST, Y0 + (rem // NX) * ST

def mark(dist, bbox, layers, net, exact=True, real=None):
    """dist(x,y) -> distance to copper edge (<=0 inside). Marks owner arrays (and exact copper)."""
    x0, y0, x1, y1 = bbox
    rmax = RAD['via']
    i0, i1 = int((x0 - rmax - X0) / ST) - 1, int((x1 + rmax - X0) / ST) + 2
    j0, j1 = int((y0 - rmax - Y0) / ST) - 1, int((y1 + rmax - Y0) / ST) + 2
    n = nid(net) if net else -1
    cu = copper.setdefault(net, [set(), set()]) if net else None
    for j in range(max(j0, 0), min(j1, NY)):
        y = Y0 + j * ST
        for i in range(max(i0, 0), min(i1, NX)):
            d = dist(X0 + i * ST, y)
            if d > rmax:
                continue
            r = j * NX + i
            for c, rad in RAD.items():
                if d <= rad:
                    for L in layers:
                        a = own[c][L]
                        v = a[r]
                        if v == 0: a[r] = n
                        elif v != n: a[r] = -1
            if exact and cu is not None and (real(X0 + i * ST, y) if real else d) <= 0:
                for L in layers: cu[L].add(r)

def seg_dist(ax, ay, bx, by, hw):
    dx, dy = bx - ax, by - ay
    L2 = dx * dx + dy * dy or 1e-12
    def f(x, y):
        t = max(0.0, min(1.0, ((x - ax) * dx + (y - ay) * dy) / L2))
        return math.hypot(x - ax - t * dx, y - ay - t * dy) - hw
    return f

# ---- obstacles: pads, tracks, vias --------------------------------------------------------
# hand-soldered through-hole parts: tracks of other nets keep this much extra distance from their pads
HAND_SOLDERED = ('R4', 'R5', 'R6', 'R8', 'R9', 'R10', 'R11', 'R14', 'R15', 'R18', 'Flash1', 'Wake1', 'Reset1', 'C8', 'J3', 'J4')
HAND_EXTRA = 0.25
pad_cells = {}   # (ref, number, net) -> cells, for same-number pads that are internally connected
for fp in b.GetFootprints():
    ref = fp.GetReference()
    for p in fp.Pads():
        net = p.GetNetname() or None
        layers = [L for L, lid in ((F, pcbnew.F_Cu), (B, pcbnew.B_Cu)) if p.IsOnLayer(lid)]
        if not layers:   # NPTH: keep everything away from the hole
            r = mm(p.GetDrillSize().x) / 2; cx, cy = mm(p.GetPosition().x), mm(p.GetPosition().y)
            mark(lambda x, y, cx=cx, cy=cy, r=r: math.hypot(x - cx, y - cy) - r, (cx - r, cy - r, cx + r, cy + r), [F, B], None)
            continue
        cx, cy = mm(p.GetPosition().x), mm(p.GetPosition().y)
        sx, sy = mm(p.GetSize(pcbnew.F_Cu if F in layers else pcbnew.B_Cu).x), mm(p.GetSize(pcbnew.F_Cu if F in layers else pcbnew.B_Cu).y)
        grow = HAND_EXTRA if ref in HAND_SOLDERED else 0.0
        ang = -math.radians(p.GetOrientation().AsDegrees())
        ca, sa = math.cos(ang), math.sin(ang)
        shape = p.GetShape(pcbnew.F_Cu if F in layers else pcbnew.B_Cu)
        def dist0(x, y, cx=cx, cy=cy, sx=sx, sy=sy, ca=ca, sa=sa, shape=shape):
            lx = (x - cx) * ca - (y - cy) * sa; ly = (x - cx) * sa + (y - cy) * ca
            if shape == pcbnew.PAD_SHAPE_CIRCLE:
                return math.hypot(lx, ly) - sx / 2
            if shape == pcbnew.PAD_SHAPE_OVAL:
                if sx >= sy: return math.hypot(max(abs(lx) - (sx - sy) / 2, 0), ly) - sy / 2
                return math.hypot(lx, max(abs(ly) - (sy - sx) / 2, 0)) - sx / 2
            dx, dy = abs(lx) - sx / 2, abs(ly) - sy / 2
            return math.hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0)
        dist = (lambda x, y, d0=dist0, g=grow: d0(x, y) - g) if grow else dist0
        e = max(sx, sy) / 2 * 1.42 + grow
        if net == 'GND' or net is None or net.startswith('unconnected'):
            mark(dist, (cx - e, cy - e, cx + e, cy + e), layers, net or 'NC_%s_%s' % (ref, p.GetNumber()), exact=False)
        else:
            before = [set(s) for s in copper.get(net, [set(), set()])]
            mark(dist, (cx - e, cy - e, cx + e, cy + e), layers, net, real=dist0)
            new = [copper[net][L] - before[L] for L in (F, B)]
            pad_cells.setdefault((ref, p.GetNumber(), net), [set(), set()])
            for L in (F, B): pad_cells[(ref, p.GetNumber(), net)][L] |= new[L]

for t in b.GetTracks():
    net = t.GetNetname()
    if t.GetClass() == 'PCB_VIA':
        cx, cy, r = mm(t.GetPosition().x), mm(t.GetPosition().y), mm(t.GetWidth(pcbnew.F_Cu)) / 2
        mark(lambda x, y, cx=cx, cy=cy, r=r: math.hypot(x - cx, y - cy) - r, (cx - r, cy - r, cx + r, cy + r), [F, B], net)
    else:
        L = F if t.GetLayer() == pcbnew.F_Cu else B
        ax, ay, bx, by, w = mm(t.GetStart().x), mm(t.GetStart().y), mm(t.GetEnd().x), mm(t.GetEnd().y), mm(t.GetWidth())
        mark(seg_dist(ax, ay, bx, by, w / 2), (min(ax, bx) - w, min(ay, by) - w, max(ax, bx) + w, max(ay, by) + w), [L], net)

# ---- board edge, keepouts, no-go areas ----------------------------------------------------
poly = pcbnew.SHAPE_POLY_SET()
b.GetBoardPolygonOutlines(poly, False)
edges = []
for oi in range(poly.OutlineCount()):
    chains = [poly.Outline(oi)] + [poly.Hole(oi, h) for h in range(poly.HoleCount(oi))]
    for ch in chains:
        pts = [(mm(ch.CPoint(k).x), mm(ch.CPoint(k).y)) for k in range(ch.PointCount())]
        edges += list(zip(pts, pts[1:] + pts[:1]))
def block_all(r, L=(F, B)):
    for c in own:
        for l in L: own[c][l][r] = -1
for j in range(NY):   # outside the board (even-odd scanline)
    y = Y0 + j * ST
    xs = sorted(ax + (y - ay) * (bx - ax) / (by - ay) for (ax, ay), (bx, by) in edges if (ay <= y < by) or (by <= y < ay))
    inside = [(xs[k], xs[k + 1]) for k in range(0, len(xs) - 1, 2)]
    for i in range(NX):
        x = X0 + i * ST
        if not any(a <= x <= c for a, c in inside): block_all(j * NX + i)
for (ax, ay), (bx, by) in edges:   # edge clearance per class
    f = seg_dist(ax, ay, bx, by, 0)
    rmax = EDGE['via']
    for j in range(max(int((min(ay, by) - rmax - Y0) / ST) - 1, 0), min(int((max(ay, by) + rmax - Y0) / ST) + 2, NY)):
        for i in range(max(int((min(ax, bx) - rmax - X0) / ST) - 1, 0), min(int((max(ax, bx) + rmax - X0) / ST) + 2, NX)):
            d = f(X0 + i * ST, Y0 + j * ST)
            for c, rad in EDGE.items():
                if d <= rad:
                    own[c][F][j * NX + i] = own[c][B][j * NX + i] = -1

def block_rect(x0, y0, x1, y1, layers=(F, B), classes=('thin', 'pwr', 'via'), grow=True):
    for c in classes:
        g = RAD[c] - CLR if grow else 0
        for j in range(max(int((y0 - g - Y0) / ST), 0), min(int((y1 + g - Y0) / ST) + 1, NY)):
            for i in range(max(int((x0 - g - X0) / ST), 0), min(int((x1 + g - X0) / ST) + 1, NX)):
                for L in layers: own[c][L][j * NX + i] = -1
for fp in b.GetFootprints():   # footprint keepouts (ESP antenna)
    for z in fp.Zones():
        if z.GetIsRuleArea() and z.GetDoNotAllowTracks():
            r = z.GetBoundingBox(); block_rect(mm(r.GetLeft()), mm(r.GetTop()), mm(r.GetRight()), mm(r.GetBottom()))
block_rect(117.6, 67.5, 126.4, 76.1)            # SHT40 island + slots (north edge): finished
block_rect(100.6, 71.9, 116.7, 88.9)            # solar block at its V5 place
block_rect(145.2, 84.4, 170.5, 100.0, layers=(F,))   # nothing on top under the ESP module
WEST_NETS = set()                               # no one-way walls on this board
wall = bytearray(N)

# ---- clusters of one net --------------------------------------------------------------------
def clusters(net):
    cu = copper[net]
    lab = {}
    k = 0
    for L in (F, B):
        for r in cu[L]:
            if (L, r) in lab: continue
            k += 1; stack = [(L, r)]; lab[(L, r)] = k
            while stack:
                l, q = stack.pop()
                nb = [(l, q + 1), (l, q - 1), (l, q + NX), (l, q - NX)]
                if q in cu[1 - l]: nb.append((1 - l, q))   # THT pad / via joins both layers
                for m in nb:
                    if m not in lab and m[1] in cu[m[0]]:
                        lab[m] = k; stack.append(m)
    # same-number pads of one footprint are connected inside the part (buttons)
    parent = list(range(k + 1))
    def find(a):
        while parent[a] != a: parent[a] = parent[parent[a]]; a = parent[a]
        return a
    groups = {}
    for (ref, num, n), cells in pad_cells.items():
        if n != net: continue
        ids = {lab[(L, r)] for L in (F, B) for r in cells[L] if (L, r) in lab}
        groups.setdefault((ref, num), set()).update(ids)
    for ids in groups.values():
        ids = list(ids)
        for a in ids[1:]: parent[find(a)] = find(ids[0])
    out = {}
    for key, v in lab.items(): out.setdefault(find(v), []).append(key)
    return list(out.values())

# ---- A* -------------------------------------------------------------------------------------
DIRS = [(1, 0, 1.0), (-1, 0, 1.0), (NX, 0, 1.0), (-NX, 0, 1.0),
        (NX + 1, 0, 1.4142), (NX - 1, 0, 1.4142), (-NX + 1, 0, 1.4142), (-NX - 1, 0, 1.4142)]
def route(net, starts, targets):
    n = netid[net]
    cls = 'pwr' if net in POWER else 'thin'
    walled = net in WEST_NETS
    ownF, ownB = own[cls][F], own[cls][B]
    vF, vB = own['via'][F], own['via'][B]
    tset = set(L * N + r for L, r in targets)
    txs = [xy(r) for _, r in targets]
    tx0, tx1 = min(p[0] for p in txs), max(p[0] for p in txs)
    ty0, ty1 = min(p[1] for p in txs), max(p[1] for p in txs)
    def h(r):
        x, y = xy(r)
        dx = max(tx0 - x, 0, x - tx1) / ST; dy = max(ty0 - y, 0, y - ty1) / ST
        return (max(dx, dy) + 0.4142 * min(dx, dy)) * 1.15
    g = {}; par = {}; pq = []
    for L, r in starts:
        s = L * N + r; g[s] = 0.0; par[s] = -1; heapq.heappush(pq, (h(r), 0.0, s))
    t0 = time.time()
    while pq:
        f, gc, s = heapq.heappop(pq)
        if gc > g.get(s, 1e18): continue
        if s in tset:
            path = []
            while s != -1: path.append(s); s = par[s]
            return path[::-1]
        L, r = divmod(s, N)
        arr = ownF if L == F else ownB
        mul = COST_F if L == F else COST_B
        for d, _, c in DIRS:
            q = r + d; v = arr[q]
            if v != 0 and v != n: continue
            if walled and wall[q]: continue
            ng = gc + c * mul; t = L * N + q
            if ng < g.get(t, 1e18):
                g[t] = ng; par[t] = s; heapq.heappush(pq, (ng + h(q), ng, t))
        if not no_via[r]:
            a, bb = vF[r], vB[r]
            if (a == 0 or a == n) and (bb == 0 or bb == n):
                t = (1 - L) * N + r; ng = gc + COST_VIA
                if ng < g.get(t, 1e18):
                    g[t] = ng; par[t] = s; heapq.heappush(pq, (ng + h(r), ng, t))
        if time.time() - t0 > 120: break
    return None

# ---- route all nets ---------------------------------------------------------------------------
# short local nets first, then the two supply rails, then the long signals: fewest layer changes of the orders tried
ORDER = sys.argv[3:] or ['Net-(U1-~{DRV})', '/FLASH', 'Net-(U3-RXD)', 'Net-(U3-CH_PD)', 'Net-(U3-TXD)', 'Net-(Q3-D)', 'Net-(U1-DONE)',
                         '/DRIVE', 'Net-(Q2-D)', '+4V2', '+3V3', '/RESET', '/DONE', 'Net-(Flash1-Pad1)', '/SOLAR_IN', '/BAT_DIV',
                         '/SDA', '/DELAY', '/SCL', '/RxD', '/TxD']
new_items = []
failed = []
for net in ORDER:
    if net not in copper: print('skip', net); continue
    hw = (W_PWR if net in POWER else W_THIN) / 2
    while True:
        cl = clusters(net)
        if len(cl) < 2: break
        cl.sort(key=len, reverse=True)
        t1 = time.time()
        path = route(net, cl[0], [c for other in cl[1:] for c in other])
        if path is None:
            print(f'FAIL {net}: {len(cl)} clusters left'); failed.append(net); break
        # path -> segments / vias
        pts = [(s // N, s % N) for s in path]
        segs, vias = [], []
        run = [pts[0]]
        for a, c in zip(pts, pts[1:]):
            if a[0] != c[0]:
                segs.append(run); vias.append(a[1]); run = [c]
            else:
                run.append(c)
        segs.append(run)
        nvia = len(vias)
        for run in segs:
            L = run[0][0]
            cells = [r for _, r in run]
            # merge collinear steps
            keep = [cells[0]]
            for k in range(1, len(cells) - 1):
                if cells[k] - cells[k - 1] != cells[k + 1] - cells[k]: keep.append(cells[k])
            if len(cells) > 1: keep.append(cells[-1])
            for a, c in zip(keep, keep[1:]):
                (ax, ay), (bx, by) = xy(a), xy(c)
                new_items.append(('seg', net, L, ax, ay, bx, by, 2 * hw))
                mark(seg_dist(ax, ay, bx, by, hw), (min(ax, bx) - 1, min(ay, by) - 1, max(ax, bx) + 1, max(ay, by) + 1), [L], net)
        for r in vias:
            vx, vy = xy(r)
            new_items.append(('via', net, None, vx, vy, None, None, None))
            mark(lambda x, y, vx=vx, vy=vy: math.hypot(x - vx, y - vy) - VIA_D / 2, (vx - 1, vy - 1, vx + 1, vy + 1), [F, B], net)
        print(f'{net}: routed {len(path)} cells, {nvia} vias, {time.time() - t1:.1f}s')

# ---- GND pads of the reworked parts: stub + via to the bottom plane ------------------------------
NO_GND_STUB = ('U5', 'L1', 'C1', 'C2', 'C3', 'C13', 'R2', 'R3', 'R7', 'R19', 'R20', 'R21', 'U6', 'C15', 'BT1')   # finished blocks
GND_REFS = tuple(fp.GetReference() for fp in b.GetFootprints() if fp.GetReference() not in NO_GND_STUB)
gid = nid('GND')
def free(arr, r): return arr[r] == 0 or arr[r] == gid
vias_gnd = [(mm(t.GetPosition().x), mm(t.GetPosition().y)) for t in b.GetTracks() if t.GetClass() == 'PCB_VIA' and t.GetNetname() == 'GND']
for fp in b.GetFootprints():
    if fp.GetReference() not in GND_REFS: continue
    for p in fp.Pads():
        if p.GetNetname() != 'GND' or p.IsOnLayer(pcbnew.B_Cu): continue
        px, py = mm(p.GetPosition().x), mm(p.GetPosition().y)
        if any(math.hypot(px - vx, py - vy) < 1.6 for vx, vy in vias_gnd): continue
        best = None
        for rad in (0.9, 1.1, 1.3, 1.5, 1.8, 2.1, 2.5, 3.0):
            for k in range(24):
                a = k * math.pi / 12
                vx, vy = round((px + rad * math.cos(a)) / ST) * ST, round((py + rad * math.sin(a)) / ST) * ST
                if not (X0 < vx < X0 + (NX - 1) * ST and Y0 < vy < Y0 + (NY - 1) * ST): continue
                r = cell(vx, vy)
                if no_via[r] or not free(own['via'][F], r) or not free(own['via'][B], r): continue
                n = int(rad / ST) + 1
                if all(free(own['thin'][F], cell(px + (vx - px) * q / n, py + (vy - py) * q / n)) for q in range(n + 1)):
                    best = (vx, vy); break
            if best: break
        if not best:   # crowded: let A* find a way to the nearest spot where a via fits (within 5 mm)
            box = [(B, j * NX + i) for j in range(int((py - 5 - Y0) / ST), int((py + 5 - Y0) / ST)) for i in range(int((px - 5 - X0) / ST), int((px + 5 - X0) / ST))
                   if 0 <= i < NX and 0 <= j < NY and not no_via[j * NX + i] and free(own['via'][F], j * NX + i) and free(own['via'][B], j * NX + i)]
            path = route('GND', [(F, cell(px, py))], box) if box else None
            if not path:
                print('no GND via for', fp.GetReference(), p.GetNumber()); continue
            cells = [q % N for q in path[:-1]]
            keep = [cells[0]] + [cells[k] for k in range(1, len(cells) - 1) if cells[k] - cells[k - 1] != cells[k + 1] - cells[k]] + [cells[-1]]
            for a, c in zip(keep, keep[1:]):
                (ax, ay), (bx, by) = xy(a), xy(c)
                new_items.append(('seg', 'GND', F, ax, ay, bx, by, 0.3))
                mark(seg_dist(ax, ay, bx, by, 0.15), (min(ax, bx) - 1, min(ay, by) - 1, max(ax, bx) + 1, max(ay, by) + 1), [F], 'GND', exact=False)
            vx, vy = xy(cells[-1])
            new_items.append(('seg', 'GND', F, px, py, *xy(cells[0]), 0.3))
        else:
            vx, vy = best
            new_items.append(('seg', 'GND', F, px, py, vx, vy, 0.3))
            mark(seg_dist(px, py, vx, vy, 0.15), (min(px, vx) - 1, min(py, vy) - 1, max(px, vx) + 1, max(py, vy) + 1), [F], 'GND', exact=False)
        new_items.append(('via', 'GND', None, vx, vy, None, None, None))
        mark(lambda x, y, vx=vx, vy=vy: math.hypot(x - vx, y - vy) - VIA_D / 2, (vx - 1, vy - 1, vx + 1, vy + 1), [F, B], 'GND', exact=False)
        vias_gnd.append((vx, vy))

NO_POUR = [(mm(z.GetBoundingBox().GetLeft()), mm(z.GetBoundingBox().GetTop()), mm(z.GetBoundingBox().GetRight()), mm(z.GetBoundingBox().GetBottom()))
           for z in b.Zones() if z.GetIsRuleArea() and z.GetDoNotAllowZoneFills()]
# ---- stitching vias: top pour to the bottom plane, 6 mm grid, where nothing else is ---------------
n_st = 0
for j in range(15):
    for i in range(17):
        vx, vy = 77.0 + 6 * i - (3 if j % 2 else 0), 70.5 + 4.5 * j
        if not (X0 < vx < 170.5 and vy < 138): continue
        r = cell(vx, vy)
        if no_via[r] or own['via'][F][r] != 0 or own['via'][B][r] not in (0, gid): continue   # not in pads, not next to anything
        if any(math.hypot(vx - x, vy - y) < 3.5 for x, y in vias_gnd): continue
        if any(l <= vx <= r and t <= vy <= bt for l, t, r, bt in NO_POUR): continue       # would connect on one layer only
        new_items.append(('via', 'GND', None, vx, vy, None, None, None)); vias_gnd.append((vx, vy)); n_st += 1
print('stitching vias added:', n_st)

for kind, net, L, ax, ay, bx, by, w in new_items:
    if kind == 'seg':
        t = pcbnew.PCB_TRACK(b); t.SetStart(pcbnew.VECTOR2I(MM(ax), MM(ay))); t.SetEnd(pcbnew.VECTOR2I(MM(bx), MM(by)))
        t.SetWidth(MM(w)); t.SetLayer(pcbnew.F_Cu if L == F else pcbnew.B_Cu)
    else:
        t = pcbnew.PCB_VIA(b); t.SetPosition(pcbnew.VECTOR2I(MM(ax), MM(ay))); t.SetLayerPair(pcbnew.F_Cu, pcbnew.B_Cu)
        t.SetWidth(MM(VIA_D)); t.SetDrill(MM(VIA_DRILL))
    t.SetNet(b.FindNet(net)); b.Add(t)
pcbnew.SaveBoard(DST, b)
print('failed:', failed)
