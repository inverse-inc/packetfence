#!/usr/bin/env python3
# Writes scenarios.json: the requests replayed against the Perl API (../capture.pl,
# on a dev server) and against Go (maintenance_tasks_test.go)
import json

C = "/api/v1/config/maintenance_tasks"
R = "/api/v1/config/maintenance_task/"
IP4 = R + "ip4log_cleanup"
CUSTOM = "[my_task]\ntype=ip4log_cleanup\nbatch=5\nwindow=3h\n"
BADTYPE = "[bad_task]\ntype=nope\nschedule=@every 1m\n"
NOTYPE = "[no_type]\nschedule=@every 1m\n"


def patch(body):
    return ["PATCH", IP4, body]


S = {}
S["reads"] = {"file": "", "steps": [
    ["GET", C + "?limit=5&fields=id,window,status", None],
    ["GET", C + "?sort=id+DESC&limit=3", None],
    ["GET", R + "nope", None],
    ["POST", C + "/search", {"query": {"op": "equals", "field": "status", "value": "disabled"}, "fields": ["id"], "limit": 100}],
    ["POST", C + "/search", {"query": {"op": "equals", "field": "type", "value": "node_cleanup"}}],
    ["OPTIONS", R + "nope", None],
]}
S["custom_reads"] = {"file": CUSTOM, "steps": [
    ["GET", R + "my_task", None],
    ["GET", C + "?limit=100&fields=id", None],
    ["GET", C + "?limit=100&raw=1&fields=id,batch,window", None],
    ["OPTIONS", R + "my_task", None],
    ["OPTIONS", C + "?type=ip4log_cleanup", None],
]}
S["bad_type_reads"] = {"file": BADTYPE, "steps": [
    ["GET", R + "bad_task", None],
    ["GET", C + "?limit=100&fields=id", None],
    ["OPTIONS", R + "bad_task", None],
    ["PATCH", R + "bad_task", {"schedule": "@every 2m"}],
    ["DELETE", R + "bad_task", None],
]}
S["no_type_reads"] = {"file": NOTYPE, "steps": [
    ["GET", R + "no_type", None],
    ["OPTIONS", R + "no_type", None],
    ["PATCH", R + "no_type", {"schedule": "@every 2m"}],
]}

# one scenario per PATCH: each starts from the same file
patches = [
    {"batch": 200}, {"batch": -1}, {"batch": "abc"}, {"batch": None}, {"batch": ""},
    {"window": {"interval": 2, "unit": "D"}}, {"window": {"interval": "2", "unit": "h"}},
    {"window": {"interval": "x", "unit": "D"}}, {"window": {"interval": -2, "unit": "D"}},
    {"window": {"interval": 2, "unit": "Q"}}, {"window": "2D"}, {"window": {"interval": 2}},
    {"window": {"unit": "D"}}, {"window": None}, {"window": {}}, {"window": ""},
    {"window": {"interval": 1, "unit": "W"}},
    {"window": {"interval": 1, "unit": "W", "operator": "subtract"}},
    {"window": {"interval": 0, "unit": "s"}}, {"window": [1, "D"]},
    {"rotate": "enabled"}, {"rotate": "disabled"}, {"rotate": "yes"}, {"rotate": "no"},
    {"rotate": True}, {"rotate": False}, {"rotate": None}, {"rotate": ""}, {"rotate": "junk"},
    {"status": "disabled"}, {"status": "enabled"},
    {"schedule": "bad"}, {"schedule": "*/5 * * * *"}, {"schedule": "@every 5m"},
    {"schedule": "@daily"}, {"schedule": ""}, {"schedule": None}, {"schedule": "0 0 1 jan mon"},
    {"schedule": "0 0 1 1 1 2026"}, {"schedule": "0 0 1 1"}, {"schedule": "61-x * * * *"},
    {"schedule": "@every 1h30m"}, {"schedule": "1,2,3 * * * *"},
    {"description": "new description"}, {"description": None},
    {"type": "node_cleanup"}, {"type": "nope"}, {"type": None}, {"type": ""},
    {"unknown": "x"}, {"id": "other"}, {"not_deletable": False},
    {},
]
for i, p in enumerate(patches):
    S[f"patch_{i:02d}"] = {"file": "", "steps": [patch(p), ["GET", IP4, None]]}

S["patch_custom"] = {"file": CUSTOM, "steps": [
    ["PATCH", R + "my_task", {"rotate": "enabled", "window": {"interval": 4, "unit": "D"}}],
    ["GET", R + "my_task", None],
    ["PATCH", R + "my_task", {"batch": None, "window": None}],
    ["GET", R + "my_task", None],
]}

creates = [
    {"id": "my_task", "type": "ip4log_cleanup"},
    {"id": "my_task", "type": "ip4log_cleanup", "batch": 5, "window": {"interval": 3, "unit": "h"},
     "rotate": "enabled", "status": "disabled", "description": "mine", "schedule": "@every 2m"},
    {"id": "my_task", "type": "ip4log_cleanup", "rotate": "yes", "status": "no"},
    {"id": "my_task"}, {"id": "my_task", "type": "nope"}, {"type": "ip4log_cleanup"},
    {"id": "", "type": "ip4log_cleanup"}, {"id": "ip4log_cleanup", "type": "ip4log_cleanup"},
    {"id": "my_task", "type": "ip4log_cleanup", "window": {"interval": "x", "unit": "Q"}, "batch": "b", "schedule": "x"},
    {"id": "my_task", "type": "acct_maintenance", "batch": 5},
    {"id": "my task", "type": "acct_maintenance"},
]
for i, c in enumerate(creates):
    S[f"create_{i:02d}"] = {"file": "", "steps": [["POST", C, c], ["GET", R + "my_task", None]]}

S["put"] = {"file": "", "steps": [
    ["PUT", IP4, {"type": "ip4log_cleanup", "batch": 7}], ["GET", IP4, None],
]}
S["put_no_type"] = {"file": "", "steps": [["PUT", IP4, {"batch": 7}], ["GET", IP4, None]]}
S["put_custom"] = {"file": CUSTOM, "steps": [
    ["PUT", R + "my_task", {"type": "ip4log_cleanup", "status": "disabled"}], ["GET", R + "my_task", None],
]}
S["put_custom_type_change"] = {"file": CUSTOM, "steps": [
    ["PUT", R + "my_task", {"type": "acct_maintenance"}], ["GET", R + "my_task", None],
]}
S["delete"] = {"file": CUSTOM, "steps": [
    ["DELETE", IP4, None], ["DELETE", R + "my_task", None], ["DELETE", R + "my_task", None],
]}
S["bulk_update"] = {"file": CUSTOM, "steps": [
    ["PATCH", C + "/bulk_update", {"items": [
        {"id": "ip4log_cleanup", "batch": 3},
        {"id": "node_cleanup", "window": {"interval": 1, "unit": "D"}},
        {"id": "my_task", "window": {"interval": "x", "unit": "D"}},
        {"id": "acct_maintenance", "status": "enabled"},
        {"id": "auth_log_cleanup", "type": "nope"},
    ]}],
    ["GET", R + "node_cleanup", None],
]}
S["bulk_delete"] = {"file": CUSTOM, "steps": [
    ["POST", C + "/bulk_delete", {"items": ["my_task", "ip4log_cleanup"]}],
]}
S["bulk_import"] = {"file": "", "steps": [
    ["POST", C + "/bulk_import", {"items": [
        {"id": "x1", "type": "ip4log_cleanup", "batch": 3},
        {"id": "x2"},
        {"id": "ip4log_cleanup", "type": "ip4log_cleanup", "window": {"interval": 2, "unit": "D"}},
        {"id": "x3", "type": "ip4log_cleanup", "window": "5D"},
    ]}],
    ["GET", R + "x1", None],
]}
S["sort"] = {"file": CUSTOM, "steps": [
    ["PATCH", C + "/sort_items", {"items": ["my_task"]}],
]}

json.dump(S, open("scenarios.json", "w"), indent=1, sort_keys=True)
print(len(S), "scenarios")
