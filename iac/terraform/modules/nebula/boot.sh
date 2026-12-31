#!/bin/bash
# Nebula host bootstrap, shared by the CloudFormation, Terraform and CDK projects (iac/common/boot.sh is the source; `make -C iac sync`
# copies it, and a test fails when a copy differs). The caller writes /etc/nebula/boot.env first (see the project's user data).
#
# What it does, in order: install Docker, attach the encrypted data volume (waiting for the previous instance to let go of it), mount it,
# fetch the optional OIDC client secret into a 0600 file, and run Nebula as a systemd service with a hardened `docker run`.
# Update model: a new instance does this again against the SAME volume. One instance at a time may hold the volume, and Nebula's SQLite
# files must never be opened by two servers, so the old instance is stopped before the new one starts (min healthy 0%).
set -euo pipefail
exec > >(tee -a /var/log/nebula-boot.log) 2>&1
. /etc/nebula/boot.env

dnf install -y docker
systemctl enable --now docker

# IMDSv2 only (the launch template requires tokens and a hop limit of 1, so containers cannot reach the metadata service).
imds() { curl -sS -H "X-aws-ec2-metadata-token: $(curl -sS -X PUT http://169.254.169.254/latest/api/token -H 'X-aws-ec2-metadata-token-ttl-seconds: 60')" "http://169.254.169.254/latest/meta-data/$1"; }
INSTANCE_ID="$(imds instance-id)"
export AWS_DEFAULT_REGION="$AWS_REGION"

# The volume is detached when the previous instance is terminated; wait up to 15 minutes for it.
for i in $(seq 1 90); do
  state="$(aws ec2 describe-volumes --volume-ids "$VOLUME_ID" --query 'Volumes[0].State' --output text)"
  if [ "$state" = available ]; then
    aws ec2 attach-volume --volume-id "$VOLUME_ID" --instance-id "$INSTANCE_ID" --device /dev/sdf && break
  elif [ "$state" = in-use ]; then
    holder="$(aws ec2 describe-volumes --volume-ids "$VOLUME_ID" --query 'Volumes[0].Attachments[0].InstanceId' --output text)"
    [ "$holder" = "$INSTANCE_ID" ] && break
  fi
  sleep 10
done
DEV="/dev/disk/by-id/nvme-Amazon_Elastic_Block_Store_${VOLUME_ID//-/}"
for i in $(seq 1 60); do [ -b "$DEV" ] && break; sleep 5; done
[ -b "$DEV" ] || { echo "the data volume did not appear" >&2; exit 1; }

blkid "$DEV" >/dev/null 2>&1 || mkfs.ext4 -q -L nebula-data "$DEV"
mkdir -p /var/lib/nebula
grep -q ' /var/lib/nebula ' /proc/mounts || mount -o noatime,nodev,nosuid "$DEV" /var/lib/nebula
chown 65532:65532 /var/lib/nebula
chmod 700 /var/lib/nebula

mkdir -p /run/nebula-secrets && chmod 700 /run/nebula-secrets
OIDC_ARGS=""
if [ -n "${OIDC_ISSUER:-}" ]; then
  OIDC_ARGS="--oidc-issuer $OIDC_ISSUER --oidc-client-id $OIDC_CLIENT_ID --oidc-redirect-url ${PUBLIC_URL}/auth/oidc/callback"
  if [ -n "${OIDC_SECRET_ARN:-}" ]; then
    umask 077
    aws secretsmanager get-secret-value --secret-id "$OIDC_SECRET_ARN" --query SecretString --output text > /run/nebula-secrets/oidc
    chown 65532:65532 /run/nebula-secrets /run/nebula-secrets/oidc
    OIDC_ARGS="$OIDC_ARGS --oidc-client-secret-file /secrets/oidc"
  fi
fi

case "$NEBULA_IMAGE" in
  *.dkr.ecr.*) aws ecr get-login-password | docker login --username AWS --password-stdin "${NEBULA_IMAGE%%/*}" ;;
esac
docker pull "$NEBULA_IMAGE"

cat > /etc/systemd/system/nebula.service <<UNIT
[Unit]
Description=Nebula
After=docker.service
Requires=docker.service
RequiresMountsFor=/var/lib/nebula

[Service]
Restart=always
RestartSec=5
ExecStartPre=-/usr/bin/docker rm -f nebula
ExecStart=/usr/bin/docker run --rm --name nebula --user 65532:65532 --read-only --cap-drop ALL \\
  --security-opt no-new-privileges --pids-limit 512 --tmpfs /tmp:rw,noexec,nosuid,size=64m \\
  --log-driver awslogs --log-opt awslogs-region=$AWS_REGION --log-opt awslogs-group=$LOG_GROUP --log-opt awslogs-stream=$INSTANCE_ID \\
  -v /var/lib/nebula:/data -v /run/nebula-secrets:/secrets:ro -p 8210:8210 -e NEBULA_ADDR=0.0.0.0:8210 \\
  $NEBULA_IMAGE serve --auth --auth-trusted-origins $PUBLIC_URL $OIDC_ARGS
ExecStop=/usr/bin/docker stop -t 30 nebula

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now nebula
