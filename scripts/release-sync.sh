#!/usr/bin/env bash
# release-sync.sh <pr-number>: make a release-please pull request mergeable again.
#
# Each merged release PR changes .release-please-manifest.json, and release-please
# does not rebuild the other open release PRs, so the next one conflicts on that
# one file. This script merges main into the PR branch and resolves the manifest:
# the versions of main, plus the new version of this PR's own component.
# Any other conflict stops it, and nothing is pushed.
set -euo pipefail
cd "$(dirname "$0")/.."

pr="${1:?usage: scripts/release-sync.sh <pr-number>}"
branch=$(gh pr view "$pr" --json headRefName -q .headRefName)
case "$branch" in
  release-please--branches--main--components--*) ;;
  *) echo "PR $pr is not a release-please PR ($branch)" >&2; exit 1 ;;
esac
component=${branch##*--components--}

git fetch -q origin main "$branch"
work=$(mktemp -d)
trap 'git worktree remove --force "$work" 2>/dev/null || true' EXIT
git worktree add -q --detach "$work" "origin/$branch"
cd "$work"

if git merge --no-edit -q origin/main >/dev/null 2>&1; then
  echo "PR $pr: no conflict"
  git diff --quiet "origin/$branch" HEAD || git push -q origin "HEAD:$branch"
  exit 0
fi

conflicts=$(git diff --name-only --diff-filter=U)
if [ "$conflicts" != ".release-please-manifest.json" ]; then
  echo "PR $pr: conflicts in more than the manifest:" >&2
  echo "$conflicts" >&2
  git merge --abort || true
  exit 1
fi

mine=$(git show "origin/$branch:.release-please-manifest.json" | jq -r --arg c "$component" '.[$c]')
git show origin/main:.release-please-manifest.json | jq -c --arg c "$component" --arg v "$mine" '.[$c] = $v' > .release-please-manifest.json
git add .release-please-manifest.json
git commit -q -m "Merge main into the $component release branch"
git push -q origin "HEAD:$branch"
echo "PR $pr: manifest resolved ($component $mine)"
