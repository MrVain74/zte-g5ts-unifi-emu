# G5TS Agent: Installation and Removal

> ⚠️ **Tested only against a copy of the firmware, never yet on a real device.**
> Use at your own risk. Before you start, make sure you have backups (see Prerequisites)
> and a second way into the device that does not depend on the agent.

## Prerequisites
1. `manufacture`, `etc_rw` (including `nv`) and `overlay` are backed up, copied off the device and verified by SHA256.
2. A second way into the device exists that does not go through the agent.
3. The path to root is decided. This package does not contain one (see the README for a link to the separate privilege-escalation project).

## What the package creates (everything in the overlay only)
| File | Purpose |
|---|---|
| `/usr/bin/g5ts-agent` | the program |
| `/etc/init.d/g5ts-agent` | procd service |
| `/etc/config/g5ts-agent` | settings, `enabled 0` |
| `/etc/g5ts-agent/` | adoption state with the authkey (root-readable only) and an install marker |

Left untouched: `etc_rw`, `manufacture`, the system partitions, existing ZTE files.

## Installation in stages
Copy the package to `/tmp`, compare the SHA256, unpack it, change into the directory.
1. `sh install.sh pruefen` (check)
2. `sh install.sh installieren` (install) only copies. It starts and enables nothing.
3. Inspect the payload, sends nothing: `/usr/bin/g5ts-agent -source local-ubus -print`
4. In `/etc/config/g5ts-agent` set `enabled 1`, `inform_url` and `mac`, leave `datapath off`.
   `/etc/init.d/g5ts-agent start`, then adopt it in UniFi. Log: `logread | grep g5ts-agent`
5. Set `datapath dry-run`, `/etc/init.d/g5ts-agent reload`, check the logged commands.
6. Set `datapath apply`, `reload`, check the cellular failover path and the normal ZTE network.
7. Only after stable operation: `/etc/init.d/g5ts-agent enable`. Until then, after every reboot of the device everything is back to its original state and the agent does not run.

## Behaviour on crashes
With `datapath apply` the agent runs under a guard (`-guard`). If the agent crashes, the guard removes the data path immediately. procd then restarts it after 30 s. On the 6th crash in a row procd gives up (verified with the original procd) and does not call `stop`. The cellular failover path is then off, the ZTE network keeps running. To restart: find the cause with `logread | grep g5ts-agent`, then `/etc/init.d/g5ts-agent start`. A hung agent that does not crash is not detected by this.

## Removal
- Stop and remove the data path: `/etc/init.d/g5ts-agent stop`
- Remove completely: `sh uninstall.sh`. Also tell UniFi to forget the device.
- No access any more: power the device off. Without `enable` the agent does not start again.
- Last resort: factory reset (hold the button for at least 5 s). It wipes the whole overlay, including all your own ZTE settings, and requires a running system. Not yet confirmed on the device.
