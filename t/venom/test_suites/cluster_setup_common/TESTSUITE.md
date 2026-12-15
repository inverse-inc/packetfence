# cluster_setup_common

Runs on **every** cluster node (`pf[123]*dev`) before the first-server
bootstrap. Covers the "Setup on all servers" section of
`docs/cluster/cluster_setup.asciidoc`.

## Scenario steps

### 00 — sysctl + db replication tools
- `/etc/sysctl.d/99-packetfence-cluster.conf` keeps `net.ipv4.ip_nonlocal_bind = 1`
  (fast VIP failover) and `net.ipv6.conf.all.disable_ipv6 = 1` across reboots.
  The suite applies the file immediately with `sysctl -p` and skips the reboot.
- Install `mariadb-backup` (+ `socat`) with `apt-get` — required for
  galera SST. Idempotent so the suite is safe to re-run.
