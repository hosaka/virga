#!/bin/sh -eu

echo "Checking for oneline assign & test..."

! git grep --untracked -P -n '^\s+if.*:=.*;.*{\s*$' -- '*.go'
