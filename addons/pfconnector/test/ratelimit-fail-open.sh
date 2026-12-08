#!/bin/bash
#
# Checks how the authorize section of server pf-remote
# (addons/pfconnector/conf/radiusd/packetfence) reacts to each answer of
# connector-cache's rate limiter (rest-ratelimit):
#
#   cache answers 200          -> accept
#   cache answers 403          -> reject (rate limited: the only hard reject)
#   cache answers 500          -> accept (fail open)
#   cache answers 400          -> accept (fail open)
#   cache too slow (> 2 s)     -> accept (fail open)
#   cache down (port closed)   -> accept (fail open)
#
# The authorize block is taken as is from the connector config. rest-remote
# is a fake that sends every request to a local virtual server that accepts,
# so an Access-Accept means "authorize let the request through".
#
# Needs radiusd and radclient from FreeRADIUS 3.2 and python3.
#   addons/pfconnector/test/ratelimit-fail-open.sh [path/to/conf/radiusd/packetfence]
#
set -u

HERE=$(cd "$(dirname "$0")" && pwd)
CONF=${1:-$HERE/../conf/radiusd/packetfence}
RADIUSD=${RADIUSD:-$(command -v radiusd)}
RADCLIENT=${RADCLIENT:-$(command -v radclient)}
DICTDIR=${DICTDIR:-$(dirname "$RADIUSD")/../share/freeradius}
RAD_PORT=${RAD_PORT:-18120}
REMOTE_PORT=${REMOTE_PORT:-18901}
CACHE_PORT=${CACHE_PORT:-18902}
SECRET=ratelimit-test

[ -x "$RADIUSD" ] && [ -x "$RADCLIENT" ] || { echo "radiusd/radclient not found" >&2; exit 2; }
[ -f "$DICTDIR/dictionary" ] || { echo "no FreeRADIUS dictionary in $DICTDIR (set DICTDIR)" >&2; exit 2; }

WORK=$(mktemp -d)
PIDS=()
cleanup() {
	for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null; done
	[ -n "${RAD_PID:-}" ] && kill "$RAD_PID" 2>/dev/null
	wait 2>/dev/null
	rm -rf "$WORK"
}
trap cleanup EXIT

# The authorize { ... } of server pf-remote, verbatim.
python3 - "$CONF" > "$WORK/authorize.conf" <<'EOF' || exit 2
import re, sys
text = open(sys.argv[1]).read()
server = text[text.index("server pf-remote {"):]
start = server.index("\tauthorize {")
depth = 0
for i in range(start, len(server)):
    if server[i] == "{":
        depth += 1
    elif server[i] == "}":
        depth -= 1
        if depth == 0:
            print(server[start:i + 1])
            break
else:
    sys.exit("authorize block of server pf-remote not found")
EOF
grep -q "rest-ratelimit" "$WORK/authorize.conf" || { echo "authorize block has no rest-ratelimit" >&2; exit 2; }

# Fake HTTP services. MODE_FILE says what the rate limiter answers.
cat > "$WORK/mock.py" <<'EOF'
import http.server, json, sys, time
port, role, mode_file = int(sys.argv[1]), sys.argv[2], sys.argv[3]
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if role == "remote":
            code, body = 200, {"control:Proxy-To-Realm": "accept"}
        else:
            mode = open(mode_file).read().strip()
            if mode == "slow":
                time.sleep(3)
                mode = "200"
            code = int(mode)
            body = {} if code == 200 else {"error": "mock"}
        data = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
http.server.ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
EOF

mkdir -p "$WORK/raddb" "$WORK/log" "$WORK/run"
cat > "$WORK/raddb/radiusd.conf" <<EOF
prefix = $WORK
logdir = $WORK/log
run_dir = $WORK/run
raddbdir = $WORK/raddb
dictdir = $DICTDIR
libdir = $(dirname "$RADIUSD")/../lib
pidfile = $WORK/run/radiusd.pid
name = radiusd
log { destination = files
	file = $WORK/log/radius.log }
security { allow_core_dumps = no }
thread pool { start_servers = 2
	max_servers = 4
	min_spare_servers = 1
	max_spare_servers = 4 }
client localhost { ipaddr = 127.0.0.1
	secret = $SECRET }

modules {
	always ok {
		rcode = ok
	}
	always noop {
		rcode = noop
	}
	rest rest-remote {
		connect_uri = "http://127.0.0.1:$REMOTE_PORT"
		authorize {
			uri = "\${..connect_uri}/remote"
			method = 'post'
			body = 'json'
			timeout = 2.0
		}
		pool { start = 0
			min = 0
			max = 4
			uses = 0
			retry_delay = 0 }
	}
	# Same authorize settings as rest-ratelimit in conf/radiusd/rest.conf.
	rest rest-ratelimit {
		connect_uri = "http://127.0.0.1:$CACHE_PORT"
		authorize {
			uri = "\${..connect_uri}/api/v1/ratelimit/"
			method = 'post'
			body = 'json'
			timeout = 2.000000
			attr_num = 'true'
			raw_value ='true'
			chunk = '8192'
		}
		pool { start = 0
			min = 0
			max = 4
			uses = 0
			retry_delay = 30 }
	}
}

home_server accept { virtual_server = accept }
home_server_pool accept_pool { home_server = accept }
realm accept { auth_pool = accept_pool }
realm degraded { auth_pool = accept_pool }

server accept {
	authorize { update control { Auth-Type := Accept } }
	authenticate { }
}

server pf-remote {
	listen {
		type = auth
		ipaddr = 127.0.0.1
		port = $RAD_PORT
	}
$(cat "$WORK/authorize.conf")
	authenticate { }
}
EOF

echo 200 > "$WORK/mode"
python3 "$WORK/mock.py" "$REMOTE_PORT" remote "$WORK/mode" & PIDS+=($!)

wait_port() {
	for _ in $(seq 50); do
		python3 -c 'import socket,sys; socket.create_connection(("127.0.0.1", int(sys.argv[1])), 1)' "$1" 2>/dev/null && return 0
		sleep 0.1
	done
	echo "mock on port $1 did not start" >&2; exit 2
}
start_cache() { python3 "$WORK/mock.py" "$CACHE_PORT" cache "$WORK/mode" & CACHE_PID=$!; PIDS+=($CACHE_PID); wait_port "$CACHE_PORT"; }
start_radiusd() {
	"$RADIUSD" -f ${DEBUG:+-X} -d "$WORK/raddb" -n radiusd >"$WORK/log/radiusd.out" 2>&1 & RAD_PID=$!
	for _ in $(seq 50); do
		grep -q "Ready to process requests" "$WORK/log/radius.log" "$WORK/log/radiusd.out" 2>/dev/null && return 0
		kill -0 "$RAD_PID" 2>/dev/null || break
		sleep 0.1
	done
	echo "radiusd did not start:" >&2; cat "$WORK/log/radiusd.out" "$WORK/log/radius.log" >&2; exit 2
}
stop_radiusd() { kill "$RAD_PID" 2>/dev/null; wait "$RAD_PID" 2>/dev/null; }

# One MAB Access-Request, as a switch sends it. Prints Access-Accept or Access-Reject.
mab() {
	printf 'User-Name = "aabbccddeeff"\nUser-Password = "aabbccddeeff"\nCalling-Station-Id = "aa-bb-cc-dd-ee-ff"\nNAS-IP-Address = 127.0.0.1\nService-Type = Call-Check\n' |
		"$RADCLIENT" -r 1 -t 6 -x "127.0.0.1:$RAD_PORT" auth "$SECRET" 2>&1 |
		sed -n 's/^Received \(Access-[A-Za-z]*\) .*/\1/p' | head -1 | grep . || echo "no answer"
}

FAILED=0
check() { # name, cache mode, expected answer
	local name=$1 mode=$2 want=$3 got
	if [ "$mode" = down ]; then
		kill "$CACHE_PID" 2>/dev/null; wait "$CACHE_PID" 2>/dev/null
	else
		echo "$mode" > "$WORK/mode"
	fi
	start_radiusd
	got=$(mab)
	stop_radiusd
	if [ "$got" = "$want" ]; then
		printf 'ok    %-26s %s\n' "$name" "$got"
	else
		printf 'FAIL  %-26s got %s, want %s\n' "$name" "$got" "$want"
		FAILED=1
		[ -n "${DEBUG:-}" ] && sed -n '/Received Access-Request/,$p' "$WORK/log/radiusd.out"
	fi
	RAD_PID=
	: > "$WORK/log/radius.log"
	: > "$WORK/log/radiusd.out"
}

wait_port "$REMOTE_PORT"
start_cache
check "cache answers 200"        200  Access-Accept
check "cache answers 403"        403  Access-Reject
check "cache answers 500"        500  Access-Accept
check "cache answers 400"        400  Access-Accept
check "cache too slow"           slow Access-Accept
check "cache down"               down Access-Accept

exit $FAILED
