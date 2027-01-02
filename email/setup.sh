#!/bin/bash
# Puts the Worker that receives mail on Cloudflare, and tells Dingo where it is.
#   bun install && bunx wrangler login   once, before the first time
#   ./setup.sh [address]                 also sends that address to the Worker, if no rule has it yet
# Running it again updates the Worker and keeps its mail. DINGO_DATA is Dingo's data folder,
# if this isn't somewhere below Dingo's own. With several Cloudflare accounts, set
# CLOUDFLARE_ACCOUNT_ID.
set -eo pipefail
umask 077

data=$DINGO_DATA
[ -z "$data" ] || data=$(cd "$data" && pwd)
cd "$(dirname "$0")"
above=$PWD
while [ -z "$data" ] && [ "$above" != / ]; do
	above=$(dirname "$above")
	if [ -x "$above/bin/dingo" ] && [ -d "$above/data" ]; then data=$above/data; fi
done
if [ -z "$data" ]; then
	echo "Set DINGO_DATA to Dingo's data folder, which is next to its bin/." >&2
	exit 1
fi
address=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
if [ -n "$address" ] && ! [[ $address =~ ^[a-z0-9._+-]+@[a-z0-9.-]+\.[a-z]{2,}$ ]]; then
	echo "\"$1\" isn't an address this can set up." >&2
	exit 1
fi

name=dingo-mail # as in wrangler.json, also for the database
config=wrangler.local.json # wrangler.json with the database's id, which stays out of git
out=$(mktemp)
new=
trap 'rm -f "$out" ${new:+"$new"}' EXIT
export WRANGLER_HIDE_BANNER=true

bun install --frozen-lockfile
# It prints why if it can't, as when nobody is signed in.
database() {
	bunx wrangler d1 list --json >"$out" || { cat "$out" >&2; echo "Sign in with: bunx wrangler login" >&2; exit 1; }
	bun -e 'const all = JSON.parse(await Bun.file(process.argv[1]).text());
		console.log(all.find((d) => d.name === process.argv[2])?.uuid ?? "")' "$out" "$name"
}
id=$(database)
if [ -z "$id" ]; then
	bunx wrangler d1 create "$name" --update-config=false
	id=$(database)
fi
[ -n "$id" ] || { echo "The database $name wasn't created." >&2; exit 1; }
bun -e 'const config = JSON.parse(await Bun.file("wrangler.json").text());
	config.d1_databases[0].database_id = process.argv[2];
	await Bun.write(process.argv[1], JSON.stringify(config, null, 2) + "\n")' "$config" "$id"
bunx wrangler d1 execute "$name" --config "$config" --remote --yes --file schema.sql

: >"$out"
WRANGLER_OUTPUT_FILE_PATH=$out bunx wrangler deploy --config "$config"
host=$(bun -e 'const lines = (await Bun.file(process.argv[1]).text()).split("\n").filter(Boolean).map((l) => JSON.parse(l));
	const hosts = lines.flatMap((l) => (l.type === "deploy" && l.targets) || []).map((t) => t.replace(/^https:\/\//, ""));
	console.log(hosts.find((t) => /^[a-z0-9.-]+\.workers\.dev$/.test(t)) ?? "")' "$out")
[ -n "$host" ] || { echo "Wrangler didn't say where the Worker is." >&2; exit 1; }

# The Worker refuses everyone until it has the token. printf is part of bash, so other
# programs can't see the token among its arguments.
file=$data/email.json
token=
if [ -f "$file" ]; then
	token=$(bun -e 'try { console.log(JSON.parse(await Bun.file(process.argv[1]).text()).token ?? "") } catch {}' "$file")
fi
[[ $token =~ ^[0-9a-f]{64}$ ]] || token=$(openssl rand -hex 32)
printf '%s' "$token" | bunx wrangler secret put TOKEN --config "$config"
new=$(mktemp "$file.XXXXXX")
printf '{"url":"https://%s","token":"%s"}\n' "$host" "$token" >"$new"
chmod 600 "$new"
mv -f "$new" "$file"

routed=
if [ -n "$address" ]; then
	domain=${address#*@}
	if rules=$(bunx wrangler email routing rules list "$domain"); then
		has=$(printf '%s\n' "$rules" | awk -v want="matchers: to:$address" '
			{ line = tolower($0); gsub(/^ +| +$/, "", line) }
			found && line ~ /^actions:/ { sub(/^actions: */, "", line); print line; found = 0 }
			line == want { found = 1 }')
		if [ "$has" = "worker:$name" ]; then
			routed=1
		elif [ -n "$has" ]; then
			echo "A rule already sends $address to $has, so I left it."
		elif bunx wrangler email routing rules create "$domain" --name "Dingo" --match-type literal --match-field to \
			--match-value "$address" --action-type worker --action-value "$name"; then
			routed=1
		fi
	else
		printf '%s\n' "$rules"
	fi
fi

echo
echo "Dingo has what it needs now, in $file."
if [ -n "$routed" ]; then
	echo "$address goes to the Worker, if Email Routing is on for the domain."
else
	echo "One step is left. On dash.cloudflare.com, open your domain, then Email Routing and Routing rules."
	echo "Send the address you want to the action \"Send to a Worker\", and pick $name."
fi
echo "Then text Dingo anything, so it knows the chat to send the mail to."
