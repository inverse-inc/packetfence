#!/bin/bash
#
# Checks that a MAB through the connector's FreeRADIUS (server pf-remote in
# addons/pfconnector/conf/radiusd/packetfence) does not depend on
# connector-cache being up. The server calls connector-cache twice:
#
#   authorize   rest-ratelimit  /api/v1/ratelimit/    (rate limiter)
#   post-proxy  rest            /api/v1/radcache/set  (answers kept for the
#                                                      degraded mode)
#
# Expected:
#   cache answers 200 to both                 -> accept
#   rate limiter answers 403                  -> reject (the only hard reject)
#   cache answers 500 to both                 -> accept (fail open)
#   cache answers 400 to both                 -> accept (fail open)
#   cache too slow (3 s) on both              -> accept (fail open)
#   cache down (port closed)                  -> accept (fail open)
#   only /radcache/set fails (500)            -> accept (fail open)
#
# The whole server pf-remote block is taken as is from the connector config.
# rest-remote is a fake that answers "remote", and realm remote proxies over
# UDP to a second listener of the same radiusd that accepts everything, so
# pre-proxy and post-proxy run as they do on a connector.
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
UPSTREAM_PORT=${UPSTREAM_PORT:-18121}
REMOTE_PORT=${REMOTE_PORT:-18901}
CACHE_PORT=${CACHE_PORT:-18902}
SECRET=ratelimit-test

[ -x "$RADIUSD" ] && [ -x "$RADCLIENT" ] || { echo "radiusd/radclient not found" >&2; exit 2; }
[ -f "$DICTDIR/dictionary" ] || { echo "no FreeRADIUS dictionary in $DICTDIR (set DICTDIR)" >&2; exit 2; }

WORK=$(mktemp -d)
PIDS=()
RAD_PID=
cleanup() {
	for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null; done
	[ -n "$RAD_PID" ] && kill "$RAD_PID" 2>/dev/null
	wait 2>/dev/null
	rm -rf "$WORK"
}
trap cleanup EXIT

# server pf-remote { ... }, verbatim except the %connector_id% placeholder.
python3 - "$CONF" > "$WORK/pf-remote.conf" <<'EOF' || exit 2
import sys
text = open(sys.argv[1]).read()
start = text.index("server pf-remote {")
depth = 0
for i in range(start, len(text)):
    if text[i] == "{":
        depth += 1
    elif text[i] == "}":
        depth -= 1
        if depth == 0:
            print(text[start:i + 1].replace("%connector_id%", "test-connector"))
            break
else:
    sys.exit("server pf-remote not found")
EOF
grep -q "rest-ratelimit" "$WORK/pf-remote.conf" || { echo "server pf-remote has no rest-ratelimit" >&2; exit 2; }

# Fake HTTP services. $WORK/mode-ratelimit and $WORK/mode-set say what the
# cache answers on each endpoint: an HTTP code, or "slow" (3 s, then 200).
cat > "$WORK/mock.py" <<'EOF'
import http.server, json, sys, time
port, role, work = int(sys.argv[1]), sys.argv[2], sys.argv[3]
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if role == "remote":
            code, body = 200, {"control:Proxy-To-Realm": "remote"}
        else:
            name = "set" if "radcache/set" in self.path else "ratelimit"
            mode = open(f"{work}/mode-{name}").read().strip()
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
: > "$WORK/raddb/attrs.packetfence_post_auth"
cat > "$WORK/raddb/dictionary" <<'EOF'
# From raddb/dictionary.inverse
VENDOR		Inverse				29464
BEGIN-VENDOR	Inverse
ATTRIBUTE	PacketFence-Proxied-To		26	string
ATTRIBUTE	PacketFence-ConnectorID		40	string
END-VENDOR	Inverse
EOF

cat > "$WORK/raddb/radiusd.conf" <<EOF
prefix = $WORK
logdir = $WORK/log
run_dir = $WORK/run
raddbdir = $WORK/raddb
dictdir = $DICTDIR
libdir = $(dirname "$RADIUSD")/../lib
pidfile = $WORK/run/radiusd.pid
name = radiusd
proxy_requests = yes
log { destination = files
	file = $WORK/log/radius.log
	auth = yes }
security {
	allow_core_dumps = no
	reject_delay = 0
}
thread pool { start_servers = 2
	max_servers = 8
	min_spare_servers = 1
	max_spare_servers = 8 }
client localhost { ipaddr = 127.0.0.1
	secret = $SECRET }

policy {
	rewrite_calling_station_id {
		noop
	}
	rewrite_called_station_id {
		noop
	}
}

modules {
	always ok {
		rcode = ok
	}
	always noop {
		rcode = noop
	}
	always reject {
		rcode = reject
	}
	attr_filter attr_filter.packetfence_post_auth {
		key = "%{User-Name}"
		filename = $WORK/raddb/attrs.packetfence_post_auth
		relaxed = yes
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
			max = 8
			uses = 0
			retry_delay = 0 }
	}
	# Same settings as conf/radiusd/rest.conf, with the cache on CACHE_PORT.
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
			max = 8
			uses = 0
			retry_delay = 30 }
	}
	rest {
		connect_uri = "http://127.0.0.1:$CACHE_PORT"
		post-proxy {
			uri = "\${..connect_uri}/api/v1/radcache/set"
			method = 'post'
			body = 'json'
			attr_num = 'true'
			raw_value ='true'
			chunk = '8192'
		}
		pool { start = 0
			min = 0
			max = 8
			uses = 0
			retry_delay = 30 }
	}
}

home_server upstream {
	type = auth
	ipaddr = 127.0.0.1
	port = $UPSTREAM_PORT
	secret = $SECRET
	response_window = 8
	status_check = none
}
home_server_pool upstream_pool { home_server = upstream }
realm remote { auth_pool = upstream_pool }

home_server degraded { virtual_server = degraded }
home_server_pool degraded_pool { home_server = degraded }
realm degraded { auth_pool = degraded_pool }

listen {
	type = auth
	ipaddr = 127.0.0.1
	port = $RAD_PORT
	virtual_server = pf-remote
}
listen {
	type = auth
	ipaddr = 127.0.0.1
	port = $UPSTREAM_PORT
	virtual_server = upstream
}

# Stands for PacketFence: accepts everything.
server upstream {
	authorize { update control { Auth-Type := Accept } }
	authenticate { }
}
# Never used here: the fake rest-remote always answers "remote".
server degraded {
	authorize {
		reject
	}
	authenticate { }
}

$(cat "$WORK/pf-remote.conf")
EOF

wait_port() {
	for _ in $(seq 50); do
		python3 -c 'import socket,sys; socket.create_connection(("127.0.0.1", int(sys.argv[1])), 1)' "$1" 2>/dev/null && return 0
		sleep 0.1
	done
	echo "mock on port $1 did not start" >&2; exit 2
}
start_radiusd() {
	"$RADIUSD" -f ${DEBUG:+-X} -d "$WORK/raddb" -n radiusd >"$WORK/log/radiusd.out" 2>&1 & RAD_PID=$!
	for _ in $(seq 50); do
		grep -q "Ready to process requests" "$WORK/log/radius.log" "$WORK/log/radiusd.out" 2>/dev/null && return 0
		kill -0 "$RAD_PID" 2>/dev/null || break
		sleep 0.1
	done
	echo "radiusd did not start:" >&2; cat "$WORK/log/radiusd.out" "$WORK/log/radius.log" >&2 2>/dev/null; "$RADIUSD" -XC -d "$WORK/raddb" -n radiusd 2>&1 | grep -i -B2 error >&2; exit 2
}
stop_radiusd() { kill "$RAD_PID" 2>/dev/null; wait "$RAD_PID" 2>/dev/null; RAD_PID=; }

# One MAB Access-Request, as a switch sends it. Prints Access-Accept or Access-Reject.
mab() {
	printf 'User-Name = "aabbccddeeff"\nUser-Password = "aabbccddeeff"\nCalling-Station-Id = "aa-bb-cc-dd-ee-ff"\nNAS-IP-Address = 127.0.0.1\nService-Type = Call-Check\n' |
		"$RADCLIENT" -r 1 -t 12 -x "127.0.0.1:$RAD_PORT" auth "$SECRET" 2>&1 |
		sed -n 's/^Received \(Access-[A-Za-z]*\) .*/\1/p' | head -1 | grep . || echo "no answer"
}

FAILED=0
check() { # name, rate limiter answer, radcache/set answer (or "down" for both), expected
	local name=$1 rl=$2 set=$3 want=$4 got
	if [ "$rl" = down ]; then
		kill "$CACHE_PID" 2>/dev/null; wait "$CACHE_PID" 2>/dev/null
	else
		echo "$rl" > "$WORK/mode-ratelimit"
		echo "$set" > "$WORK/mode-set"
	fi
	start_radiusd
	got=$(mab)
	stop_radiusd
	if [ "$got" = "$want" ]; then
		printf 'ok    %-34s %s\n' "$name" "$got"
	else
		printf 'FAIL  %-34s got %s, want %s\n' "$name" "$got" "$want"
		FAILED=1
		[ -n "${DEBUG:-}" ] && sed -n '/Received Access-Request/,$p' "$WORK/log/radiusd.out"
	fi
	: > "$WORK/log/radius.log"
	: > "$WORK/log/radiusd.out"
}

echo 200 > "$WORK/mode-ratelimit"
echo 200 > "$WORK/mode-set"
python3 "$WORK/mock.py" "$REMOTE_PORT" remote "$WORK" 2>/dev/null & PIDS+=($!)
python3 "$WORK/mock.py" "$CACHE_PORT" cache "$WORK" 2>/dev/null & CACHE_PID=$!; PIDS+=($CACHE_PID)
wait_port "$REMOTE_PORT"
wait_port "$CACHE_PORT"

check "cache answers 200"                  200  200  Access-Accept
check "rate limiter answers 403"           403  200  Access-Reject
check "cache answers 500"                  500  500  Access-Accept
check "cache answers 400"                  400  400  Access-Accept
check "cache too slow"                     slow slow Access-Accept
check "only radcache/set fails (500)"      200  500  Access-Accept
check "cache down"                         down down Access-Accept

exit $FAILED
