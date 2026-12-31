#!/usr/bin/env bash
# One command to install or update Nebula with CloudFormation.
#   launch.sh <stack-name> <params-file> [--review]
# <params-file> has one Key=Value per line (see params.example). A new NebulaVersion in it is an update.
# --review creates the change set and stops, so you can read it (`aws cloudformation describe-change-set`) and execute it yourself.
# Before an update of an existing stack the data volume is snapshotted (set NO_SNAPSHOT=1 to skip; do not).
# Needs the AWS CLI with credentials for the target account. Nothing here runs unless you run it.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
stack="${1:?usage: launch.sh <stack-name> <params-file> [--review]}"
params="${2:?usage: launch.sh <stack-name> <params-file> [--review]}"
review="${3:-}"
[ -f "$params" ] || { echo "no such params file: $params" >&2; exit 2; }
overrides=()
while IFS= read -r line; do
  case "$line" in ''|'#'*) continue ;; NebulaVersion=*) [ -n "${NEBULA_VERSION:-}" ] && continue ;; esac
  overrides+=("$line")
done < "$params"

if [ -z "${NO_SNAPSHOT:-}" ] && vol="$(aws cloudformation describe-stacks --stack-name "$stack" --query "Stacks[0].Outputs[?OutputKey=='DataVolumeId'].OutputValue" --output text 2>/dev/null)" && [ -n "$vol" ] && [ "$vol" != None ]; then
  "$here/../scripts/snapshot-volume.sh" "$vol" "pre-update-$stack"
fi

if [ -n "${NEBULA_VERSION:-}" ]; then overrides+=("NebulaVersion=$NEBULA_VERSION"); fi # an update: the version from the environment wins over the file
extra=()
[ "$review" = "--review" ] && extra+=(--no-execute-changeset)
aws cloudformation deploy --stack-name "$stack" --template-file "$here/nebula.yaml" \
  --capabilities CAPABILITY_IAM --no-fail-on-empty-changeset "${extra[@]}" --parameter-overrides "${overrides[@]}"
aws cloudformation describe-stacks --stack-name "$stack" --query "Stacks[0].Outputs" --output table
