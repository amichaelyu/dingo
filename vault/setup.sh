#!/bin/bash
# Installs the broker, after `bun install`. Without arguments it runs in your own account.
# `sudo ./setup.sh --own-user` gives it a macOS user of its own, and has root own what it runs, so
# that agents in your account can't get at it.
set -euo pipefail
cd "$(dirname "$0")"

bw_version=2026.11.2
bw_sum=845b659c61251c2b6ac88c2f9ddfe72f7d17f28a27cd4c424f0893a6aea9cbc9
bun_version=1.4.4
bun_sum=c240d7f0ccb90c263a849fcdb09b7ee62630d921348ed6aafda86b9d577bc510

fail() { echo "$1" >&2; exit 1; }
signed() { codesign --verify "-R=anchor apple generic and certificate leaf[subject.OU] = \"$2\"" "$1" || fail "$1 isn't signed by who it should be"; }

[ "$(uname -m)" = arm64 ] || fail "This is for Macs with Apple silicon."
[ -d node_modules/playwright-core ] || fail "Run 'bun install' in vault/ first."
[ -d "/Applications/Google Chrome.app" ] || fail "Install Chrome first: brew install --cask google-chrome"
signed "/Applications/Google Chrome.app" EQHXZ8M8AV

if [ "${1:-}" = --own-user ]; then
	[ "$(id -u)" = 0 ] || fail "Run this with sudo."
	user=dingovault root=/Library/DingoVault owner=root group=wheel
	id "$user" >/dev/null 2>&1 || fail "First add a user named $user in System Settings > Users & Groups. Type: Standard."
	dseditgroup -o checkmember -m "$user" admin >/dev/null && fail "$user must not be an administrator."
	home=$(dscl . -read "/Users/$user" NFSHomeDirectory | awk '{print $2}')
	[ -d "$home/Library" ] || fail "Log in as $user once, then run this again."
	claude=$(sudo -u "${SUDO_USER:?}" -i sh -c 'realpath "$HOME/.local/bin/claude"')
else
	[ "$(id -u)" != 0 ] || fail "Run this without sudo, or with --own-user."
	[ ! -e /Library/DingoVault ] || fail "The broker already has its own user: run sudo ./setup.sh --own-user."
	user=$(id -un) home=$HOME root="$HOME/Library/Application Support/DingoVault" owner=$(id -un) group=staff
	claude=$(realpath "$HOME/.local/bin/claude")
fi
[ -f "$claude" ] || fail "Claude Code wasn't found."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/bw.zip" "https://github.com/bitwarden/clients/releases/download/cli-v$bw_version/bw-bit-macos-arm64-$bw_version.zip"
echo "$bw_sum  $tmp/bw.zip" | shasum -a 256 -c - >/dev/null || fail "Bitwarden's program isn't the one expected."
unzip -q "$tmp/bw.zip" -d "$tmp"
cp "$claude" "$tmp/claude"
curl -fsSL -o "$tmp/bun.zip" "https://github.com/oven-sh/bun/releases/download/bun-v$bun_version/bun-darwin-aarch64.zip"
echo "$bun_sum  $tmp/bun.zip" | shasum -a 256 -c - >/dev/null || fail "Bun isn't the one expected."
unzip -qj "$tmp/bun.zip" '*/bun' -d "$tmp"
cat > "$tmp/dingo-web" <<'WEB'
#!/bin/bash
root=$(cd "$(dirname "$0")/.." && pwd)
exec "$root/bin/bun" "$root/app/src/main.ts" "$@"
WEB
signed "$tmp/bw" LTZ2PFU5D6
signed "$tmp/claude" Q6L2SF6YDW
signed "$tmp/bun" 7FRXF46ZSN

install -d -o "$owner" -g "$group" -m 755 "$root" "$root/bin"
install -o "$owner" -g "$group" -m 755 "$tmp/dingo-web" "$tmp/bun" "$tmp/bw" "$tmp/claude" "$root/bin/"
rm -rf "$root/app"
install -d -o "$owner" -g "$group" -m 755 "$root/app" "$root/app/node_modules"
cp -R src package.json "$root/app/"
cp -R node_modules/playwright-core "$root/app/node_modules/"
chown -R "$owner:$group" "$root/app"
chmod -R go-w,a+rX "$root/app"
install -d -o "$user" -g staff -m 750 "$root/run" # the owner's account is in staff

install -d -o "$user" -g staff -m 700 "$home/Library/LaunchAgents"
plist="$home/Library/LaunchAgents/com.dingo.vault.plist"
cat > "$plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>Label</key><string>com.dingo.vault</string>
	<key>ProgramArguments</key><array><string>$root/bin/dingo-web</string><string>serve</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ThrottleInterval</key><integer>30</integer>
	<key>LimitLoadToSessionType</key><string>Aqua</string>
	<key>StandardErrorPath</key><string>$home/Library/Logs/dingo-vault.log</string>
</dict></plist>
PLIST
chown "$user:staff" "$plist"
chmod 600 "$plist"

if [ "$owner" = root ]; then
	echo "Installed. Now log in as $user on this Mac's screen and run these in Terminal:"
else
	echo "Installed. Now run these in Terminal on this Mac's screen:"
fi
cat <<NEXT

  "$root/bin/bw" login               with Dingo's own Bitwarden account
  "$root/bin/dingo-web" setup        connects the Telegram bot for approvals
NEXT
if [ "$owner" = root ]; then
	cat <<NEXT
  "$root/bin/claude" auth login      for the address check

Then log out and in again. It asks for the vault's master password once per login.
Switch back with the user menu, without logging $user out.
NEXT
else
	cat <<NEXT
  launchctl bootstrap gui/$(id -u) "$plist"

It asks for the vault's master password now, and after each restart.
NEXT
fi
