#!/usr/bin/python3
# Leert die Verbindungstabelle des aktuellen Netzwerk-Namespace (wie mwan3_flush_conntrack auf der G5TS).
import os, socket, struct, sys
if os.stat("/proc/self/ns/net").st_ino == os.stat("/proc/1/ns/net").st_ino:
    sys.exit("Abbruch: nur in einem benannten Test-Namespace, nicht im Netz von PID 1")
s = socket.socket(socket.AF_NETLINK, socket.SOCK_RAW, 12)  # NETLINK_NETFILTER
s.bind((0, 0))
# IPCTNL_MSG_CT_DELETE ohne Filter = alles, Flags REQUEST|ACK
s.send(struct.pack("IHHII", 20, (1 << 8) | 2, 0x5, 1, 0) + struct.pack("BBH", 0, 0, 0))
err = struct.unpack_from("i", s.recv(4096), 16)[0]
sys.exit(err and f"Fehler {err}")
