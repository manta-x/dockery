#!/bin/sh
set -eu

# Run as the account that owns the Dockery data. Only the install and
# launchctl operations need root privileges.
if [ "$(id -u)" -eq 0 ]; then
  echo "Run this script as the Dockery user without sudo." >&2
  exit 1
fi

repo_dir=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
binary=${1:-"$repo_dir/bin/dockery"}
test -x "$binary" || { echo "Build Dockery with make build first." >&2; exit 1; }

label=local.dockery
service="system/$label"
target="/Library/LaunchDaemons/$label.plist"
plist=$(mktemp -t dockery-launchd)
trap 'rm "$plist"' EXIT
plutil -create xml1 "$plist"
plutil -insert Label -string "$label" "$plist"
plutil -insert ProgramArguments -xml '<array><string>/usr/local/bin/dockery</string></array>' "$plist"
plutil -insert UserName -string "$(id -un)" "$plist"
plutil -insert WorkingDirectory -string "$HOME" "$plist"
plutil -insert EnvironmentVariables -xml '<dict/>' "$plist"
plutil -insert EnvironmentVariables.HOME -string "$HOME" "$plist"
plutil -insert RunAtLoad -bool true "$plist"
plutil -insert KeepAlive -bool true "$plist"
plutil -insert StandardOutPath -string /var/log/dockery.log "$plist"
plutil -insert StandardErrorPath -string /var/log/dockery.log "$plist"
plutil -lint "$plist"

sudo -v
sudo touch /var/log/dockery.log
sudo chown "$(id -un):$(id -gn)" /var/log/dockery.log
sudo chmod 0640 /var/log/dockery.log
sudo install -d -o root -g wheel -m 0755 /usr/local/bin
if sudo launchctl print "$service" >/dev/null 2>&1; then
  sudo launchctl bootout "$service"
fi
sudo install -o root -g wheel -m 0755 "$binary" /usr/local/bin/dockery
sudo install -o root -g wheel -m 0644 "$plist" "$target"
session_service="gui/$(id -u)/local.dockery.session"
if launchctl print "$session_service" >/dev/null 2>&1; then
  launchctl bootout "$session_service"
fi
sudo launchctl enable "$service"
sudo launchctl bootstrap system "$target"
