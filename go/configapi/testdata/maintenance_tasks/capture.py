#!/usr/bin/env python3
# Replays scenarios.json against a Perl API on a dev server and writes
# golden.json, the expected responses and files for maintenance_tasks_test.go.
#
#   capture.py http://127.0.0.1:22298 /usr/local/pf/conf/pfcron.conf
#
# The config file is overwritten for each scenario and restored at the end;
# expire config::Cron afterwards.
import json, os, sys, urllib.error, urllib.request

base, conf = sys.argv[1], sys.argv[2]
scenarios = json.load(open("scenarios.json"))
st = os.stat(conf)
original = open(conf).read()


def call(method, path, body):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=data, method=method, headers={
        "X-PacketFence-Username": "configapi-test", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=120) as r:
            code, raw = r.status, r.read()
    except urllib.error.HTTPError as e:
        code, raw = e.code, e.read()
    try:
        return code, json.loads(raw)
    except Exception:
        return code, raw.decode(errors="replace")


golden = {}
try:
    for name, s in sorted(scenarios.items()):
        with open(conf, "w") as f:
            f.write(s["file"])
        os.chown(conf, st.st_uid, st.st_gid)
        results = []
        for method, path, body in s["steps"]:
            code, out = call(method, path, body)
            results.append({"code": code, "body": out})
        golden[name] = {"results": results, "file": open(conf).read()}
        print(name, [r["code"] for r in results])
finally:
    with open(conf, "w") as f:
        f.write(original)
    os.chown(conf, st.st_uid, st.st_gid)

json.dump(golden, open("golden.json", "w"), indent=1, sort_keys=True)
