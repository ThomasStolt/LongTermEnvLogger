"""Fetch EasyEDA footprint pads (mm, relative to footprint origin, y down) for LCSC codes."""
import json, sys, urllib.request, time
UA = {'User-Agent': 'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130 Safari/537.36'}
out = {}
for code in sys.argv[2:]:
    d = json.loads(urllib.request.urlopen(urllib.request.Request(f'https://easyeda.com/api/products/{code}/components', headers=UA), timeout=60).read())['result']
    ds = d['packageDetail']['dataStr']; hx, hy = float(ds['head']['x']), float(ds['head']['y'])
    pads = []
    for s in ds['shape']:
        if s.startswith('PAD~'):
            f = s.split('~'); pads.append([round((float(f[2]) - hx) * 0.254, 4), round((float(f[3]) - hy) * 0.254, 4), f[8]])
    out[code] = {'title': d['packageDetail']['title'], 'pads': pads}
    print(code, d['packageDetail']['title'], len(pads), 'pads'); time.sleep(0.3)
json.dump(out, open(sys.argv[1], 'w'), indent=1)
