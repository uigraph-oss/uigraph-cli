#!/bin/sh
# Checks that the CLI image reads the commit of a repository another user owns, which is what
# a CI runner mounts. Usage: tests/image-git.sh <image>
set -eu

image=$1
volume=$(docker volume create)
trap 'docker volume rm "$volume" >/dev/null' EXIT

# A volume, not a host folder: Docker Desktop hides the owner of files mounted from the host.
want=$(docker run --rm -i -v "$volume:/workspace" -w /workspace --entrypoint sh "$image" <<'SETUP'
set -eu
cat > .uigraph.yaml <<'YAML'
version: 1
service:
  name: image-git-test
  category: Test
  description: Checks that the image can read git.
  repository:
    provider: github
    url: https://github.com/example/image-git-test
  ownership:
    team: test
YAML
git init -q .
git add .
git -c user.name=test -c user.email=test@example.com commit -q -m test
git rev-parse HEAD
chown -R 1001:1001 .
SETUP
)

out=$(docker run --rm -v "$volume:/workspace" -w /workspace "$image" sync --dry-run)
if ! echo "$out" | grep -q "Commit: $want"; then
  echo "$out"
  echo "FAIL: the image did not read commit $want"
  exit 1
fi
echo "ok: the image read commit $want"
