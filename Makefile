# Device address (set on the command line: make deploy HOST=192.168.1.50)
HOST ?= pm3.local
SSH  := ssh root@$(HOST)
SCP  := scp -O
DIR  := /init/pm3tap
BIN  := build/pm3tap

.PHONY: build test preview examples usb-kit deploy push-config pull-config install-service uninstall-service logs stop-stock probe

build:
	GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BIN) ./cmd/pm3tap

test:
	go vet ./... && go test ./...

# agencies.json and cards.json are your own (cards.json holds your cards'
# UIDs), so they are not in the repository. A fresh clone starts from the
# examples (US agencies only, fake UIDs); these only run when the file is
# missing, never overwriting it.
agencies.json:
	cp agencies.example.json agencies.json
	@echo "Created agencies.json from agencies.example.json; add your own agencies (see README)."

cards.json:
	cp cards.example.json cards.json
	@echo "Created cards.json from cards.example.json; enrol your own cards (see README)."

# Regenerate the shareable examples (agencies, cards, asset sources) from
# your own files: US agencies only, card UIDs replaced.
examples:
	scripts/make-examples

# Render every screen to preview/*.png on this computer.
preview: agencies.json cards.json
	go run ./cmd/pm3tap preview -config agencies.json -cards cards.json -out preview

# Files to copy to the root of a FAT32 (MBR) USB stick for the PROXdongl3.
# Optional: PM3_PING_IP=<your computer's IP> (environment or command line)
# makes the stick's heartbeat log check that the PM3 can reach it.
PM3_PING_IP ?=
usb-kit:
	rm -rf build/usb-kit && mkdir -p build/usb-kit
	cp tools/enable-ssh/usb/autorun.sh build/usb-kit/
	printf 'PM3_PING_IP=%s\n' '$(PM3_PING_IP)' > build/usb-kit/autorun.env
	@keys="$(wildcard $(HOME)/.ssh/id_ed25519.pub $(HOME)/.ssh/id_rsa.pub)"; \
	if [ -z "$$keys" ]; then \
		echo "No SSH public key found (~/.ssh/id_ed25519.pub or ~/.ssh/id_rsa.pub). Create one with ssh-keygen -t ed25519." >&2; \
		rm -rf build/usb-kit; exit 1; \
	fi; \
	cat $$keys > build/usb-kit/authorized_keys
	@echo "Copy build/usb-kit/* to the root of the USB stick."

# Binary, assets, agencies.json and service files. Does NOT overwrite the
# device's cards.json (enrolment edits it there); use push-config for that.
# The assets are not in the repository either: without a local assets/
# folder, the device's copy is left as it is.
#
# Everything is uploaded to $(DIR)/new first and only then moved into place,
# in one command on the device: an upload that is cut short changes nothing,
# a running binary can be replaced (it can't be written to), and whether
# cards.json exists is decided there, not from ssh's exit status, which is
# also non-zero when the connection fails. The service is restarted if it was
# running.
deploy: build agencies.json cards.json
	$(SSH) 'rm -rf $(DIR)/new && mkdir -p $(DIR)/new'
	$(SCP) $(BIN) deploy/pm3tap-pre.sh deploy/pm3tap.service agencies.json cards.json root@$(HOST):$(DIR)/new/
	@if [ -d assets ]; then $(SCP) -r assets root@$(HOST):$(DIR)/new/; \
	else echo "No local assets/ folder: leaving the device's assets as they are."; fi
	$(SSH) 'set -e; cd $(DIR); \
		if [ -e cards.json ]; then rm new/cards.json; fi; \
		if [ -d new/assets ]; then \
			rm -rf assets.old; \
			if [ -e assets ]; then mv assets assets.old; fi; \
			mv new/assets assets; rm -rf assets.old; \
		fi; \
		mv -f new/* .; rmdir new; sync; \
		if systemctl is-active --quiet pm3tap; then systemctl restart pm3tap; echo "pm3tap restarted; ready in about a minute"; fi'

push-config: agencies.json cards.json
	$(SCP) agencies.json cards.json root@$(HOST):$(DIR)/

pull-config:
	$(SCP) root@$(HOST):$(DIR)/cards.json cards.json

# Stop the stock app for interactive testing (it comes back on reboot).
stop-stock:
	$(SSH) '$(DIR)/pm3tap-pre.sh'

# The pm3tap service is stopped while probing (two processes can't share
# the reader's serial port) and started again afterwards, also after Ctrl-C,
# if it was running.
probe:
	$(SSH) -t 'was=$$(systemctl is-active pm3tap); systemctl stop pm3tap 2>/dev/null; \
		trap true INT; $(DIR)/pm3tap-pre.sh; $(DIR)/pm3tap probe -log $(DIR)/probe.log; \
		[ "$$was" = active ] && systemctl start pm3tap; true'

install-service:
	# The root fs is read-only: install, mask and enable while it is writable.
	# nx is masked, not disabled: it is wanted from /usr/lib, which disable
	# cannot undo. Any pm3tap started by hand is stopped first.
	$(SSH) 'mount -o rw,remount / && cp $(DIR)/pm3tap.service /etc/systemd/system/ && \
		systemctl daemon-reload && systemctl mask nx init-abtproxy && systemctl enable pm3tap; \
		sync; mount -o ro,remount /; killall pm3tap 2>/dev/null; sleep 1; \
		systemctl restart pm3tap && systemctl is-enabled pm3tap && systemctl is-active pm3tap'

uninstall-service:
	$(SSH) 'systemctl stop pm3tap; mount -o rw,remount / && \
		systemctl disable pm3tap; systemctl unmask nx init-abtproxy; \
		rm -f /etc/systemd/system/pm3tap.service; sync; mount -o ro,remount /; systemctl daemon-reload'

logs:
	$(SSH) 'journalctl -u pm3tap -f'
