import glob
import json
import os
import sys


def main():
    dirs = sys.argv[1:]
    per_file = {}
    for d in dirs:
        for path in sorted(glob.glob(f"{d}/*.json")):
            name = os.path.basename(path)[:-5]
            try:
                with open(path) as fh:
                    data = json.load(fh)
            except (OSError, ValueError):
                continue
            if isinstance(data, dict):
                per_file.setdefault(name, []).append(data)
    report = {"runs": dirs, "keys": {}}
    for name, runs in per_file.items():
        if len(runs) < 2:
            continue
        keys = set()
        for r in runs:
            for k, v in r.items():
                if isinstance(v, (int, float)) and not isinstance(v, bool):
                    keys.add(k)
                elif isinstance(v, dict):
                    for k2, v2 in v.items():
                        if isinstance(v2, (int, float)) and not isinstance(v2, bool):
                            keys.add(f"{k}.{k2}")
        def lookup(r, key):
            if "." in key:
                a, b = key.split(".", 1)
                return r.get(a, {}).get(b)
            return r.get(key)
        for key in sorted(keys):
            vals = [float(lookup(r, key)) for r in runs if isinstance(lookup(r, key), (int, float)) and not isinstance(lookup(r, key), bool)]
            if len(vals) < 2:
                continue
            delta = (max(vals) - min(vals)) / min(vals) * 100 if min(vals) else 0.0
            report["keys"][f"{name}.{key}"] = {
                "values": [round(v, 4) for v in vals],
                "delta_pct": round(delta, 2),
            }
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
