#!/bin/sh
# Runs before pm3tap starts: take the hardware back from the stock app.

# Some units only get a working speaker after nx has initialised the audio
# path once. If `pm3tap play <agency>` is silent, uncomment the next 3 lines.
#systemctl start --no-block nx
#sleep 20
#systemctl stop nx

systemctl stop nx init-abtproxy 2>/dev/null
NxExe watchdog 0 2>/dev/null

# Quiet the Codecorp CR8200 barcode scanner (its red light is distracting and
# pm3tap never reads barcodes): aimer off, illumination 0, trigger mode instead
# of presentation mode. The "S" form isn't saved in the scanner, so a power
# cycle or the stock app's own setup restores it.
if [ -c /dev/ttyUSB0 ]; then
	stty -F /dev/ttyUSB0 115200 raw -echo cs8 -cstopb -parenb 2>/dev/null
	for c in CDOPSUT0 RDILSMB0 CDOPSMD0; do
		printf '++++%s\r' "$c" > /dev/ttyUSB0
		sleep 0.3
	done
fi
exit 0
