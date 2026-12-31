#!/bin/bash
# Installs the broker for its own macOS user. Run with sudo, after `bun run build`.
# Everything it runs belongs to root, so that agents in the owner's account can't change it.
set -euo pipefail
cd "$(dirname "$0")/.."

user=dingovault
root=/Library/DingoVault
bw_version=2026.11.2
bw_sum=845b659c61251c2b6ac88c2f9ddfe72f7d17f28a27cd4c424f0893a6aea9cbc9

fail() { echo "$1" >&2; exit 1; }
signed() { codesign --verify "-R=anchor apple generic and certificate leaf[subject.OU] = \"$2\"" "$1" || fail "$1 isn't signed by who it should be"; }

[ "$(id -u)" = 0 ] || fail "Run this with sudo."
[ "$(uname -m)" = arm64 ] || fail "This is for Macs with Apple silicon."
[ -x dist/dingo-web ] || fail "Run 'bun install && bun run build' in vault/ first."
id "$user" >/dev/null 2>&1 || fail "First add a user named $user in System Settings > Users & Groups. Type: Standard."
dseditgroup -o checkmember -m "$user" admin >/dev/null && fail "$user must not be an administrator."
home=$(dscl . -read "/Users/$user" NFSHomeDirectory | awk '{print $2}')
[ -d "$home/Library" ] || fail "Log in as $user once, then run this again."
[ -d "/Applications/Google Chrome.app" ] || fail "Install Chrome first: brew install --cask google-chrome"
signed "/Applications/Google Chrome.app" EQHXZ8M8AV
claude=$(sudo -u "${SUDO_USER:?}" -i sh -c 'realpath "$HOME/.local/bin/claude"')
[ -f "$claude" ] || fail "Claude Code wasn't found."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/bw.zip" "https://github.com/bitwarden/clients/releases/download/cli-v$bw_version/bw-bit-macos-arm64-$bw_version.zip"
echo "$bw_sum  $tmp/bw.zip" | shasum -a 256 -c - >/dev/null || fail "Bitwarden's program isn't the one expected."
unzip -q "$tmp/bw.zip" -d "$tmp"
cp "$claude" "$tmp/claude"
signed "$tmp/bw" LTZ2PFU5D6
signed "$tmp/claude" Q6L2SF6YDW

install -d -o root -g wheel -m 755 "$root" "$root/bin"
install -o root -g wheel -m 755 dist/dingo-web "$tmp/bw" "$tmp/claude" "$root/bin/"
install -d -o "$user" -g staff -m 750 "$root/run" # the owner's account is in staff
ln -sfn "$root/bin/dingo-web" /usr/local/bin/dingo-web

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

cat <<NEXT
Installed. Now log in as $user on this Mac's screen, open Terminal, and run:

  $root/bin/claude auth login      for the address check
  $root/bin/bw login               with Dingo's own Bitwarden account
  $root/bin/dingo-web setup        connects the Telegram bot for approvals

Then log out and in again. It asks for the vault's master password once per login.
Switch back with the user menu, without logging $user out.
NEXT
