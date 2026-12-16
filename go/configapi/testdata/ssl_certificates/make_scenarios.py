#!/usr/bin/env python3
# Writes scenarios.json: the requests replayed against the Perl API
# (../capture.pl, on a dev server) and against Go (ssl_certificates_test.go)
import json

C = "/api/v1/config/ssl_certificates"
R = "/api/v1/config/ssl_certificate/"
PEM = "-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIU\nZm9vYmFy\n-----END CERTIFICATE-----"
KEY = "-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49\n-----END PRIVATE KEY-----"
MINE = ("[mine]\ncert=<<EOT\n" + PEM + "\nEOT\nkey=/usr/local/pf/conf/ssl/mine.key\n"
        "intermediate=<<EOT\nline one\nline two\nEOT\nprivate_key_password=secret\n")
OVERRIDE = "[radius]\nca=/tmp/other-ca.pem\n"

S = {}
S["reads"] = {"file": "", "steps": [
    ["GET", C, None],
    ["GET", C + "?raw=1", None],
    ["GET", R + "radius", None],
    ["GET", R + "nope", None],
    ["OPTIONS", C, None],
    ["OPTIONS", R + "radius", None],
    ["OPTIONS", R + "nope", None],
    ["POST", C + "/search", {"query": {"op": "equals", "field": "id", "value": "radius"}}],
]}
S["custom_reads"] = {"file": MINE + OVERRIDE, "steps": [
    ["GET", C, None],
    ["GET", C + "?raw=1", None],
    ["GET", C + "?fields=id,cert", None],
    ["GET", R + "mine", None],
    ["GET", R + "radius", None],
    ["OPTIONS", R + "mine", None],
    ["OPTIONS", R + "radius", None],
    ["POST", C + "/search", {"query": {"op": "contains", "field": "cert", "value": "Zm9v"}}],
]}

I = "/i.pem"
creates = [
    {"id": "a", "cert": "/c.crt", "key": "/c.key"},
    {"id": "a", "cert": "/c.crt", "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": PEM, "key": KEY, "ca": PEM, "private_key_password": "pw", "intermediate": I},
    {"id": "a", "cert": PEM.replace("\n", "\r\n"), "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": "  /c.crt\n\n", "key": " /c.key ", "intermediate": I},
    {"id": "a", "cert": "/c.crt", "intermediate": I},
    {"id": "a", "key": "/c.key", "intermediate": I},
    {"cert": "/c.crt", "key": "/c.key", "intermediate": I},
    {"id": "", "cert": "/c.crt", "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": "", "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": "/c.crt", "key": "/c.key", "ca": "", "intermediate": I},
    {"id": "a", "cert": "/c.crt", "key": "/c.key", "ca": None, "intermediate": I},
    {"id": "a", "cert": ["l1", "l2"], "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": 12, "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": "/c.crt", "key": "/c.key", "intermediate": "x\ny", "junk": "y"},
    {"id": "radius", "cert": "/c.crt", "key": "/c.key", "intermediate": I},
    {"id": "mine", "cert": "/c.crt", "key": "/c.key", "intermediate": I},
    {"id": "a", "cert": "/c.crt", "key": "/c.key", "intermediate": ""},
    {"id": "a b", "cert": "/c.crt", "key": "/c.key", "intermediate": I},
]
for i, body in enumerate(creates):
    S["create_%02d" % i] = {"file": MINE, "steps": [["POST", C, body], ["GET", R + "a", None]]}

patches = [
    ("mine", {"cert": "/new.crt"}),
    ("mine", {"cert": PEM + "\nextra"}),
    ("mine", {"cert": ""}),
    ("mine", {"cert": None}),
    ("mine", {"ca": PEM}),
    ("mine", {"private_key_password": None}),
    ("mine", {"intermediate": "x"}),
    ("mine", {"id": "renamed"}),
    ("radius", {"ca": "/tmp/new-ca.pem"}),
    ("radius", {"ca": "/tmp/new-ca.pem", "intermediate": "/i.pem"}),
    ("radius", {"ca": "/usr/local/pf/raddb/certs/ca.pem", "intermediate": "/i.pem"}),
    ("radius", {"cert": "/usr/local/pf/raddb/certs/server.crt", "key": "/k", "intermediate": "/i.pem"}),
    ("radius", {"ca": None, "intermediate": "/i.pem"}),
    ("radius", {"ca": "", "intermediate": "/i.pem"}),
    ("mine", {"intermediate": None}),
    ("mine", {"key": "  "}),
    ("nope", {"ca": "/x"}),
]
for i, (id, body) in enumerate(patches):
    S["patch_%02d" % i] = {"file": MINE + OVERRIDE, "steps": [["PATCH", R + id, body], ["GET", R + id, None]]}

S["put"] = {"file": MINE, "steps": [
    ["PUT", R + "mine", {"cert": "/p.crt", "key": "/p.key", "intermediate": "/i.pem"}], ["GET", R + "mine", None],
]}
S["put_missing"] = {"file": MINE, "steps": [["PUT", R + "mine", {"cert": "/p.crt"}]]}
S["put_radius"] = {"file": OVERRIDE, "steps": [
    ["PUT", R + "radius", {"cert": "/usr/local/pf/raddb/certs/server.crt", "key": "/usr/local/pf/raddb/certs/server.key", "intermediate": "/i.pem"}],
    ["GET", R + "radius", None],
]}
S["delete"] = {"file": MINE + OVERRIDE, "steps": [
    ["DELETE", R + "radius", None], ["DELETE", R + "mine", None], ["DELETE", R + "mine", None],
]}
S["bulk_update"] = {"file": MINE + OVERRIDE, "steps": [
    ["PATCH", C + "/bulk_update", {"items": [
        {"id": "mine", "cert": "/b.crt"},
        {"id": "radius", "ca": "/b-ca.pem", "intermediate": "/i.pem"},
        {"id": "mine", "key": ""},
        {"id": "nope", "cert": "/x"},
    ]}],
    ["GET", R + "mine", None],
]}
S["bulk_delete"] = {"file": MINE + OVERRIDE, "steps": [
    ["POST", C + "/bulk_delete", {"items": ["mine", "radius", "nope"]}],
]}
S["bulk_import"] = {"file": MINE, "steps": [
    ["POST", C + "/bulk_import", {"items": [
        {"id": "x1", "cert": PEM, "key": "/x1.key", "intermediate": "/i.pem"},
        {"id": "x2", "cert": "/x2.crt"},
        {"id": "mine", "cert": "/m.crt", "key": "/m.key", "intermediate": "/i.pem"},
        {"id": "radius", "ca": "/r-ca.pem", "intermediate": "/i.pem"},
    ]}],
    ["GET", R + "x1", None],
]}
S["bulk_import_new"] = {"file": "", "steps": [
    ["POST", C + "/bulk_import", {"ignoreInsertIfNotExists": False, "items": [
        {"id": "new", "cert": "/n.crt", "key": "/n.key", "intermediate": "/i.pem"},
    ]}],
    ["GET", R + "new", None],
]}
S["bulk_import_ignore_conflict"] = {"file": MINE, "steps": [
    ["POST", C + "/bulk_import", {"ignoreUpdateIfExists": True, "items": [
        {"id": "mine", "cert": "/m.crt", "key": "/m.key"},
    ]}],
    ["POST", C + "/bulk_import", {"ignoreInsertIfNotExists": True, "items": [
        {"id": "new", "cert": "/n.crt", "key": "/n.key", "intermediate": "/i.pem"},
    ]}],
]}
S["sort"] = {"file": MINE + "[other]\ncert=/o\nkey=/o\n", "steps": [
    ["PATCH", C + "/sort_items", {"items": ["other", "mine"]}],
    ["GET", C + "?fields=id", None],
]}

json.dump(S, open("scenarios.json", "w"), indent=1, sort_keys=True)
print(len(S), "scenarios")
