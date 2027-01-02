#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Puts one secret into the server's .env, typed hidden in your own terminal: it never goes into chat, a command line or the shell history.
# Then it checks a Gemini key against Google and restarts the server so that it reads the new .env.
#   tools/set-key.sh root@your.server                      GEMINI_API_KEY into /opt/sensusllm/server/.env
#   tools/set-key.sh root@your.server NAME [folder]        another variable, or another folder
set -eu
host=${1:?usage: set-key.sh ssh-host [NAME] [folder on the server]}
name=${2:-GEMINI_API_KEY}
dir=${3:-/opt/sensusllm/server}
case $name in '' | *[!A-Z0-9_]*) echo "the name may have only A-Z, 0-9 and _" >&2; exit 2 ;; esac
case $dir in *"'"*) echo "the folder must not contain '" >&2; exit 2 ;; esac

printf '%s (nothing shows while you type or paste): ' "$name"
trap 'stty echo 2>/dev/null' EXIT INT TERM
stty -echo 2>/dev/null || true
IFS= read -r value
stty echo 2>/dev/null || true
echo
[ -n "$value" ] || { echo "nothing was typed" >&2; exit 1; }

# the value goes over ssh's standard input only
printf '%s\n' "$value" | ssh "$host" "set -eu
cd '$dir'
IFS= read -r v
if [ '$name' = GEMINI_API_KEY ]; then
  code=\$(printf 'x-goog-api-key: %s\n' \"\$v\" | curl -s -o /dev/null -w '%{http_code}' -H @- https://generativelanguage.googleapis.com/v1beta/models || true)
  [ \"\$code\" = 200 ] || { echo \"Google does not accept this key (HTTP \$code): nothing was changed\" >&2; exit 1; }
  echo 'Google accepts the key'
fi
umask 077
touch .env
grep -v '^$name=' .env > .env.new || true
printf '%s=%s\n' '$name' \"\$v\" >> .env.new
chmod 600 .env.new
mv .env.new .env
docker compose up -d >/dev/null
echo \"$name is set (\${#v} characters) and the server was restarted\""
