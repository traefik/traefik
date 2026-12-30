#!/usr/bin/env bash

# Checks that the toolchain directive of go.mod is the latest patch of the Go version in .go-version.
# The release binaries are built with that patch, and scanners read the directive to find the standard library version.
# With --fix, the script updates go.mod instead of failing.

set -eu -o pipefail

cd "$(dirname "${0}")/.."

go_minor="go$(tr -d '[:space:]' < .go-version)"

# go.dev lists the newest releases first.
latest=$(curl -sSfL 'https://go.dev/dl/?mode=json&include=all' \
  | jq -r --arg v "${go_minor}." '[.[] | select(.stable) | .version | select(startswith($v))] | first // empty')
if [ -z "${latest}" ]; then
  echo "No stable Go release found on go.dev for ${go_minor}." >&2
  exit 1
fi

go_directive=$(awk '$1 == "go" {print "go" $2}' go.mod)
pinned=$(awk '$1 == "toolchain" {print $2}' go.mod)
# go mod tidy removes a toolchain directive equal to the go directive.
pinned="${pinned:-${go_directive}}"

if [ "${pinned}" = "${latest}" ]; then
  echo "The toolchain is the latest Go patch: ${latest}."
  exit 0
fi

if [ "${1:-}" != "--fix" ]; then
  echo "The toolchain is ${pinned}, but the latest Go patch is ${latest}: run 'make update-go-toolchain'." >&2
  exit 1
fi

if [ "${latest}" = "${go_directive}" ]; then
  GOTOOLCHAIN=local go mod edit -toolchain=none
else
  GOTOOLCHAIN=local go mod edit -toolchain="${latest}"
fi
echo "The toolchain is now ${latest}."
