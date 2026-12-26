#!/bin/sh
# Enable root SSH on a PROXmobil3 via a PROXdongl3 + FAT32 USB stick.
# Follows https://wiki.pm3.dev/ssh, plus: logs to the stick (including the
# unit's IP address) and disables the PIC32 watchdog, since with the stick
# present this runs instead of the stock app (which normally feeds it).
# Kept fast (a few seconds): the dongle's launcher reports slow scripts as
# failed.
#
# Stick layout (root of a FAT32/MBR stick, label MP_SD):
#   autorun.sh        this file
#   authorized_keys   your SSH public key(s)
#   autorun.env       optional settings, as shell variables (make usb-kit
#                     writes it):
#                       PM3_PING_IP  your computer's IP address. The
#                                    heartbeat log pings it, to show whether
#                                    the PM3 can reach the machine you SSH
#                                    from. Unset: no such check.
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=/dev/null
[ -f "$HERE/autorun.env" ] && . "$HERE/autorun.env"
LOG="$HERE/pm3-autorun.log"

# "autorun.sh heartbeat": background status logger (started below), so we
# can see whether the unit stays up and on the network after this script
# exits. Writes pm3-heartbeat.log every 5 s for 5 minutes.
if [ "$1" = heartbeat ]; then
	HB="$HERE/pm3-heartbeat.log"
	gw=$(ip route | sed -n 's/^default via \([0-9.]*\).*/\1/p' | head -n 1)
	{
		echo "##### one-time diagnostics"
		for k in arp_ignore arp_announce arp_filter rp_filter accept_local; do
			echo "$k: all=$(cat /proc/sys/net/ipv4/conf/all/$k 2>/dev/null) eth0=$(cat /proc/sys/net/ipv4/conf/eth0/$k 2>/dev/null)"
		done
		echo "speed=$(cat /sys/class/net/eth0/speed 2>/dev/null) duplex=$(cat /sys/class/net/eth0/duplex 2>/dev/null)"
		ethtool eth0 2>&1 | head -30
		echo "--- ip6tables / ebtables / arptables / nft"
		ip6tables -S 2>&1 | head -20
		ebtables -L 2>&1 | head -20
		arptables -L 2>&1 | head -20
		nft list ruleset 2>&1 | head -40
		echo "--- iptables (all tables)"
		for t in filter nat mangle raw; do echo "# $t"; iptables -t $t -S 2>&1 | head -20; done
		echo "--- kernel log (network)"
		dmesg 2>/dev/null | grep -i -E 'eth0|fec|link|phy' | tail -30
		echo "--- networkd journal"
		journalctl -b --no-pager -u systemd-networkd 2>/dev/null | tail -30
		echo "--- sysctl net (non-default candidates)"
		ls /etc/sysctl.d /usr/lib/sysctl.d 2>/dev/null
		cat /etc/sysctl.conf /etc/sysctl.d/*.conf 2>/dev/null | grep -v '^#' | grep -v '^$' | head -40
	} >>"$HB" 2>&1
	sync
	i=0
	while [ $i -lt 60 ]; do
		{
			echo "=== $(date +%T) uptime=$(cut -d' ' -f1 /proc/uptime)s carrier=$(cat /sys/class/net/eth0/carrier 2>/dev/null) carrier_changes=$(cat /sys/class/net/eth0/carrier_changes 2>/dev/null)"
			ip -4 -o addr show eth0 | sed 's/\\.*//'
			ip -s link show eth0
			if ping -c 1 -W 1 "$gw" >/dev/null 2>&1; then echo "ping gateway $gw: ok"; else echo "ping gateway $gw: FAIL"; fi
			if [ -n "${PM3_PING_IP:-}" ]; then
				if ping -c 1 -W 1 "$PM3_PING_IP" >/dev/null 2>&1; then echo "ping computer $PM3_PING_IP: ok"; else echo "ping computer $PM3_PING_IP: FAIL"; fi
			fi
			arping -c 1 -w 1 -I eth0 "$gw" 2>&1 | tail -2
			echo "arp table:"; cat /proc/net/arp
		} >>"$HB" 2>&1
		sync
		sleep 5
		i=$((i + 1))
	done
	echo "=== heartbeat finished" >>"$HB"
	sync
	exit 0
fi
# Log to the stick, or to /init if it can't be written (write-protected or
# full). Tested in a subshell first: a redirection that fails in `exec` ends
# the whole script, whatever follows it.
for f in "$LOG" /init/pm3-autorun.log /dev/null; do
	if ( : >"$f" ) 2>/dev/null; then
		exec >"$f" 2>&1
		break
	fi
done
set -x
date

NxExe watchdog 0

if [ ! -s "$HERE/authorized_keys" ]; then
	echo "ERROR: $HERE/authorized_keys missing or empty; SSH not changed"
	sync
	exit 0
fi

mount -o remount,rw /
[ -f /etc/ssh/sshd_config.stock ] || cp /etc/ssh/sshd_config /etc/ssh/sshd_config.stock
cat >/etc/ssh/sshd_config <<'CONF'
Port 22
PermitRootLogin without-password
PubkeyAuthentication yes
PasswordAuthentication no
ChallengeResponseAuthentication no
AuthorizedKeysFile .ssh/authorized_keys
Subsystem sftp internal-sftp
CONF
mkdir -p /root/.ssh
cp "$HERE/authorized_keys" /root/.ssh/authorized_keys
chmod 0700 /root/.ssh
chmod 0600 /root/.ssh/authorized_keys
# Enable while / is still writable: this creates a symlink under /etc.
systemctl enable sshd.socket
sync
mount -o remount,ro /

systemctl restart sshd.socket
systemctl is-enabled sshd.socket
systemctl is-active sshd.socket

set +x
echo "--- interfaces"
ip addr 2>/dev/null || ifconfig -a
echo "--- link state"
for dev in $(ls /sys/class/net); do
	echo "$dev: operstate=$(cat /sys/class/net/$dev/operstate 2>/dev/null) carrier=$(cat /sys/class/net/$dev/carrier 2>/dev/null)"
done
echo "--- routes"
ip route 2>/dev/null
echo "--- network config"
for f in /etc/systemd/network/*; do echo "# $f"; cat "$f"; done 2>/dev/null
cat /etc/network/interfaces 2>/dev/null
echo "--- firewall"
iptables -S 2>/dev/null | head -30
echo "--- starting heartbeat logger (pm3-heartbeat.log)"
rm -f "$HERE/pm3-heartbeat.log"
if command -v setsid >/dev/null 2>&1; then
	setsid sh "$0" heartbeat </dev/null >/dev/null 2>&1 &
else
	nohup sh "$0" heartbeat </dev/null >/dev/null 2>&1 &
fi
echo "DONE: root SSH enabled (key only). Stock app not running; reboot without the stick to restore it."
sync
exit 0
