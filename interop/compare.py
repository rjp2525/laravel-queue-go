import json, sys

def norm(v):
    if isinstance(v, bool) or v is None or isinstance(v, str):
        return v
    if isinstance(v, (int, float)):
        return float(v) + 0.0 if float(v) == v else v
    if isinstance(v, list):
        return [norm(x) for x in v]
    return {k: norm(x) for k, x in v.items()}

def load(path):
    rows = [norm(json.loads(l)) for l in open(path) if l.strip()]
    return sorted(json.dumps(r, sort_keys=True, ensure_ascii=False) for r in rows)

want, got = load(sys.argv[1]), load(sys.argv[2])
missing = [r for r in want if r not in got]
extra = [r for r in got if r not in want]
for r in missing: print("  missing:", r[:400])
for r in extra: print("  unexpected:", r[:400])
print(f"{sys.argv[3]}: {len(got)} records, {'PASS' if not missing and not extra else 'FAIL'}")
sys.exit(1 if missing or extra else 0)
