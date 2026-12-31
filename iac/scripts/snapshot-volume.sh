#!/usr/bin/env bash
# Take an EBS snapshot of the Nebula data volume and wait until it is complete. Run before every update that changes the version.
#   snapshot-volume.sh <volume-id> [label]
# Uses the AWS CLI with your current credentials and region. Creates one snapshot (a small cost); never deletes anything.
set -euo pipefail
vol="${1:?usage: snapshot-volume.sh <volume-id> [label]}"
label="${2:-pre-update}"
case "$vol" in vol-*) ;; *) echo "not a volume id: $vol" >&2; exit 2 ;; esac
snap="$(aws ec2 create-snapshot --volume-id "$vol" --description "nebula $label $(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --tag-specifications "ResourceType=snapshot,Tags=[{Key=nebula-backup,Value=$label}]" --query SnapshotId --output text)"
echo "snapshot $snap started for $vol; waiting until it is complete"
aws ec2 wait snapshot-completed --snapshot-ids "$snap"
echo "snapshot $snap complete"
