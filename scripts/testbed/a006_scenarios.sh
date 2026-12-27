# A-006: mwan3 leert bei WAN-Ereignissen die Verbindungstabelle, dazu Abstuerze mit Waechter.
# Wird von datapath_netns_test.sh nach dem Aufbau eingelesen (SCEN=a006), nutzt dessen Funktionen.
HERE_A6=$SCRIPTS
flush() { $Z python3 "$HERE_A6/ctflush.py"; }
ctn()   { $Z sh -c "wc -l </proc/net/nf_conntrack 2>/dev/null || echo ?"; }
# fw3 weist unbekannte TCP-Pakete aus der WAN-Zone mit RST ab, nicht mit ICMP
fw3rst(){ $Z iptables -I INPUT 1 -i rmnet_data0 -p tcp -m conntrack --ctstate NEW -j REJECT --reject-with tcp-reset; }
slow()  { "$@" curl -s -m 25 --limit-rate 500k -o $T/slow -w "%{http_code} %{size_download} %{errormsg}" http://8.8.8.8/big >$T/slow.res 2>&1; }
during(){ # Name, Kommando waehrend eines laufenden Downloads (3 MB mit 500 kB/s)
  slow $L & local P=$!; sleep 1.5; "$2"; sleep 1; "$2"; wait $P; local r=$?
  if [ $r = 0 ] && cmp -s $T/slow $T/www/big; then echo "INFO  $1: laufender Download ueberlebt"; else echo "INFO  $1: laufender Download bricht ab (curl $r: $(cat $T/slow.res))"; fi
  check "$1: neuer Download sofort danach" dl $L
}
quiet() { grep -c "datapath: ip\|datapath: iptables" $T/agent.log; }
# wie 15-mwan3 bei ifdown/ifup: Regeln und Tabelle der Schnittstelle weg bzw. neu, danach Leeren
ifdown(){ ip -n zte rule del pref 1001; ip -n zte rule del pref 2001; ip -n zte route flush table 1; flush; }
ifup()  { ip -n zte route add table 1 default via 10.20.30.41 dev rmnet_data0; ip -n zte route add table 1 192.168.1.0/24 dev br-lan
          ip -n zte rule add pref 1001 iif rmnet_data0 lookup 1; ip -n zte rule add pref 2001 fwmark 0x100/0x3f00 lookup 1; flush; }
updown(){ ifdown; sleep .3; ifup; }

echo "== A-006/2: Verbindungstabelle geleert"
echo "INFO  Eintraege vorher: $(ctn)"; check "Leeren funktioniert" flush; echo "INFO  Eintraege nachher: $(ctn)"
N=$(quiet)
$L ping -i 0.2 -c 40 -W1 8.8.8.8 >$T/ping1 & PP=$!; sleep 2; flush; sleep 2; flush; wait $PP
echo "INFO  Ping durch GRE mit zweimaligem Leeren: $(grep "packet loss" $T/ping1)"
check "Ping laeuft durch (hoechstens 1 Verlust)" sh -c "[ \$(grep -c "bytes from" $T/ping1) -ge 39 ]"
during "Leeren, Abweisung per ICMP" flush
during "mwan3 ifdown+ifup, Abweisung per ICMP" updown
fw3rst
during "Leeren, Abweisung per TCP-RST (fw3)" flush
during "mwan3 ifdown+ifup, Abweisung per TCP-RST (fw3)" updown
slow $C & P=$!; sleep 1.5; flush; wait $P; R=$?; echo "INFO  Vergleich ohne Agent-Weg: Download des ZTE-LAN-Clients beim Leeren: curl $R"
ifdown; check "mwan3-Regeln der Schnittstelle fehlen: UX7-Client bleibt online" dl $L; ifup
check "Quelladresse bleibt die Zell-IP" sh -c "tail -1 $T/web.log | grep -q ^10.20.30.40 "
check "Agent musste nichts reparieren" test "$N" = "$(quiet)"
echo "== WAN-Wechsel mit neuer Zell-IP und Leeren"
A0=$(date +%s%N)
ip -n zte addr del 10.20.30.40/28 dev rmnet_data0; ip -n zte addr add 10.20.30.45/28 dev rmnet_data0
ip -n zte route replace default via 10.20.30.41 dev rmnet_data0; ip -n zte route flush table 1; ifup 2>/dev/null
sed -i "s/10\.20\.30\.40/10.20.30.45/" $T/obj.json
check "Internet fuer UX7-Client kommt zurueck" wait_for $L ping -c1 -W1 8.8.8.8
echo "INFO  Unterbrechung: $(( ($(date +%s%N)-A0)/1000000 )) ms (Abfrageintervall des Test-Controllers)"
check "danach Download durch GRE" dl $L
check "Quelladresse ist die neue Zell-IP" sh -c "tail -1 $T/web.log | grep -q ^10.20.30.45 "
flush; check "noch einmal geleert: Download sofort" dl $L
kill $AP; wait $AP 2>/dev/null

echo "== A-006/4: Absturz ohne und mit Waechter"
sed -i "s/10\.20\.30\.40/10.20.30.45/" $T/before; state >$T/before
start -datapath apply; wait_for up; sleep 1; kill -9 $AP; wait $AP 2>/dev/null; sleep 3
if up >/dev/null 2>&1; then echo "INFO  ohne Waechter: Tunnel und Regeln bleiben nach dem Absturz stehen ($($Z iptables -S | grep -c G5TS) Filterzeilen)"; else bad "ohne Waechter: Tunnel unerwartet weg"; fi
$Z "$AGENT" -datapath-down >/dev/null 2>&1
start -datapath apply -guard; check "mit Waechter: Tunnel steht" wait_for up; sleep 1
kill -9 $(pgrep -P $AP); wait $AP; R=$?
check "Agent abgestuerzt: Waechter endet mit Fehler (procd zaehlt)" test $R = 1
check "Agent abgestuerzt: kein Rest" clean
start -datapath apply -guard; wait_for up; sleep 1; kill -9 $AP; wait $AP 2>/dev/null
check "Waechter hart beendet: Agent baut selbst ab" wait_for clean
start -datapath apply -guard; wait_for up; sleep 1; kill $AP; wait $AP; R=$?
check "SIGTERM an den Waechter: sauberes Ende (0)" test $R = 0
check "kein Rest" clean
check "ZTE-LAN-Client am Ende online" dl $C
