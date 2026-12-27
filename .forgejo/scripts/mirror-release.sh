#!/usr/bin/env bash
# Copies a release from Forgejo to a mirror, with its title, notes and files.
#
# Usage: TOKEN=... mirror-release.sh github|codeberg <tag>
set -euo pipefail

usage="usage: TOKEN=... $0 github|codeberg <tag>"
mirror=${1:?$usage}
tag=${2:?$usage}

repo=hosaka/virga
home=https://code.hosaka.cc

case "$mirror" in
  github)
    web=https://github.com
    api=https://api.github.com/repos/$repo
    ;;
  codeberg)
    web=https://codeberg.org
    api=$web/api/v1/repos/$repo
    ;;
  *)
    echo "$usage" >&2
    exit 2
    ;;
esac

if [ -z "${TOKEN:-}" ]; then
  echo "::warning::No token for $mirror, so $tag isn't copied there."
  exit 0
fi

# The token goes through a file descriptor, so the process list never shows it.
call() {
  curl -sS --fail-with-body --connect-timeout 20 \
    --config <(printf 'header = "Authorization: token %s"\n' "$TOKEN") "$@"
}

tag_object() {
  GIT_TERMINAL_PROMPT=0 git ls-remote "$1/$repo.git" "refs/tags/$tag" | cut -f1
}

status=$(call --output /dev/null --write-out '%{http_code}' "$api/releases/tags/$tag" 2>/dev/null || true)
case "$status" in
  200)
    echo "$mirror has a release $tag already."
    exit 0
    ;;
  404) ;;
  *)
    echo "$mirror answered $status when asked for the release $tag" >&2
    exit 1
    ;;
esac

# A forge makes a tag of its own for a release whose tag it doesn't have.
wanted=$(tag_object "$home")
if [ -z "$wanted" ]; then
  echo "$home has no tag $tag" >&2
  exit 1
fi
for _ in {1..30}; do
  found=$(tag_object "$web" || true)
  if [ -n "$found" ]; then break; fi
  echo "Waiting for the push mirror to bring $tag to $mirror..."
  sleep 10
done
if [ "$found" != "$wanted" ]; then
  echo "The tag $tag is ${found:-missing} on $mirror and $wanted on $home" >&2
  exit 1
fi

files=$(mktemp -d)
draft=""
clean_up() {
  rm -rf "$files"
  if [ -n "$draft" ]; then
    call --request DELETE "$api/releases/$draft" >/dev/null && echo "Deleted the draft on $mirror." >&2
  fi
}
trap clean_up EXIT

release=$(curl -sS --fail "$home/api/v1/repos/$repo/releases/tags/$tag")
while IFS=$'\t' read -r name url; do
  curl -sS --fail --location --output "$files/$name" "$url"
done < <(jq -r '.assets[] | [.name, .browser_download_url] | @tsv' <<<"$release")
(cd "$files" && sha256sum --check --strict checksums.txt)

# A mirror doesn't link !N, which is a pull request on Forgejo.
payload=$(jq --arg pulls "$home/$repo/pulls" '{
  tag_name, name, prerelease,
  draft: true,
  body: (.body | gsub("\\(!(?<n>[0-9]+)\\)"; "([!\(.n)](\($pulls)/\(.n)))"))
}' <<<"$release")

# A draft until it has every file, so nobody sees half a release.
created=$(call --json "$payload" "$api/releases") || {
  echo "$created" >&2
  exit 1
}
draft=$(jq -r .id <<<"$created")

for file in "$files"/*; do
  name=$(basename "$file")
  if [ "$mirror" = github ]; then
    upload=(--header "Content-Type: application/octet-stream" --data-binary "@$file"
      "https://uploads.github.com/repos/$repo/releases/$draft/assets?name=$name")
  else
    upload=(--form "attachment=@$file" "$api/releases/$draft/assets?name=$name")
  fi
  answer=$(call "${upload[@]}") || {
    echo "$answer" >&2
    exit 1
  }
  echo "Copied $name"
done

published=$(call --request PATCH --json '{"draft": false}' "$api/releases/$draft") || {
  echo "$published" >&2
  exit 1
}
draft=""
echo "Published $(jq -r .html_url <<<"$published")"
