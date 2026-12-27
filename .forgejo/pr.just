# Pull requests opened on GitHub, taken in on Forgejo

set working-directory := '..'

[arg('n', pattern='[0-9]+', help='The number on GitHub')]
[doc('open a pull request on Forgejo for one on GitHub')]
create n: (onpath 'gh') (onpath 'fj') (update n)
    #!/usr/bin/env bash
    set -euo pipefail
    title=$(gh pr view {{ n }} --repo hosaka/virga --json title --jq .title)
    fj pr create --repo hosaka/virga --base main --head github-{{ n }} --body https://github.com/hosaka/virga/pull/{{ n }} -- "$title"

[arg('n', pattern='[0-9]+', help='The number on GitHub')]
[doc('bring the newest commits from a GitHub pull request to Forgejo')]
update n: (onpath 'git')
    git fetch https://github.com/hosaka/virga.git pull/{{ n }}/head
    git push --force origin FETCH_HEAD:refs/heads/github-{{ n }}

[private]
@onpath tool:
    echo 'using {{ require(tool) }}' > /dev/null
