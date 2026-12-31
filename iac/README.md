# Nebula infrastructure as code

Four ways to run Nebula, one folder each. Every one is one command to install and one command to update. The full guide is `docs/IAC.md` (also in the bundle as `IAC.md`); this page is the quick reference.

None of these has been applied to a real cluster or account by the authors. They were validated offline (lint, validate, synth, unit assertions). Read "What was not verified" in `docs/IAC.md` before the first real use, and try each on a throwaway account or cluster first.

## Rules every project follows

- **One replica, one volume.** Nebula keeps its state in SQLite files in one data directory. Two servers on one directory are unsafe, so there is one pod or one instance, on a persistent encrypted volume, and an update stops the old one before it starts the new one. An update has a short downtime (seconds to a few minutes), not zero downtime.
- **The version is one plain value** (image tag, or a digest for a pin): `NEBULA_VERSION` here, `image.tag`, `NebulaVersion`, `nebula_version`, `nebulaVersion`.
- **A snapshot before an update.** Kubernetes: a pre-upgrade hook Job makes a `VolumeSnapshot` (needs CSI snapshots). AWS: `make update-*` takes an EBS snapshot first, and a daily snapshot policy keeps 14 days.
- **Rolling back** to the previous version works only when the new version applied no schema change: migrations are append-only and forward only. If it did, restore the snapshot (see each row below and `docs/IAC.md`, "Roll back").
- **Security defaults:** sign-in on (`--auth`), no secret in any file (the OIDC client secret is a Kubernetes Secret reference or a Secrets Manager ARN), TLS ends at the ingress or load balancer, non-root, read-only root filesystem, default-deny network policy (Kubernetes), IMDSv2 required with one hop, encrypted volumes, no SSH (Session Manager), no wildcard IAM actions, the load balancer reachable only from a CIDR you give (no default).
- **The image.** The Dockerfile builds it. Push it to a registry you control and give the repository as `IMAGE_REPOSITORY` / `image.repository` (there is no public image). Releases also attach `nebula-*` binaries and `SHA256SUMS`.
- **Health** is `/healthz` (the image's own `HEALTHCHECK` runs `nebula healthcheck`).

## At a glance

| Tool | One-command install | One-command update | What it creates | Running cost (rough) | Roll back | Delete |
|---|---|---|---|---|---|---|
| Kubernetes (Helm) | `make install-k8s IMAGE_REPOSITORY=registry.example.com/nebula` | `make update-k8s IMAGE_REPOSITORY=registry.example.com/nebula NEBULA_VERSION=0.2.0 KUBECTL_IMAGE=<image with kubectl>` | StatefulSet (1 replica), Service, optional Ingress, NetworkPolicy, ServiceAccount, a PVC (20Gi) and, on upgrade, a snapshot Job | Your cluster's price for one small pod and 20Gi of storage (no extra load balancer unless your ingress makes one) | `helm rollback nebula` when no schema change; otherwise restore the `VolumeSnapshot` into a new claim | `helm uninstall nebula -n nebula` keeps the data claim; `kubectl delete pvc -n nebula data-nebula-0` erases it |
| CloudFormation | `iac/cloudformation/launch.sh nebula params.txt` | `NEBULA_VERSION=0.2.0 iac/cloudformation/launch.sh nebula params.txt` (snapshot, then a change set) | Encrypted EBS data volume, one EC2 instance in an Auto Scaling group of 1, ALB with HTTPS, security groups, IAM roles, log group, daily snapshot policy | about 40 to 50 USD a month in a typical region (t3.small, ALB, 20 GiB gp3, snapshots, logs), plus the NAT gateway you already need | Deploy the previous version when no schema change; otherwise deploy with `RestoreFromSnapshotId=snap-...` | `aws cloudformation delete-stack` (the volume is snapshotted first; the snapshots stay until you delete them) |
| Terraform | `make install-tf` (`terraform init && terraform apply` in `terraform/examples/basic`) | `make update-tf NEBULA_VERSION=0.2.0` (snapshot, then apply) | The same AWS resources as CloudFormation | same as CloudFormation | Set the previous `nebula_version` and apply; otherwise `restore_snapshot_id` (see `docs/IAC.md`) | `terraform state rm` the volume (it is protected by `prevent_destroy`), snapshot it, then `terraform destroy` |
| CDK (TypeScript) | `make install-cdk` (`cd cdk && npm ci && npx cdk deploy`) | `make update-cdk NEBULA_VERSION=0.2.0` (snapshot, then `cdk deploy -c nebulaVersion=0.2.0`) | The same AWS resources as CloudFormation | same as CloudFormation | Deploy the previous version; otherwise `-c restoreFromSnapshotId=snap-...` | `cdk destroy` (the volume is snapshotted first) |

Costs are list prices rounded for a quick comparison; use your provider's calculator for a real number. Data transfer, the NAT gateway and your data sources are not included.

## Pack

`make pack` builds `dist/nebula-iac-<version>.tgz` and `dist/SHA256SUMS` (chart package and source, rendered manifests, CloudFormation template and launch script, Terraform module and example, CDK app source, the boot script, the helper scripts, the docs). The archive is reproducible. Verify and unpack:

```
sha256sum -c SHA256SUMS && tar -xzf nebula-iac-<version>.tgz && cd nebula-iac-<version> && make help
```

## Layout

```
iac/
  Makefile            install-*, update-*, pack, check, sync
  common/boot.sh      the host bootstrap shared by CloudFormation, Terraform and CDK (a test keeps the copies equal: make sync)
  k8s/helm/nebula     the chart; k8s/rendered/nebula.yaml plain manifests (make render-k8s)
  cloudformation/     nebula.yaml, launch.sh, params.example
  terraform/          modules/nebula and examples/basic
  cdk/                its own package.json and lockfile; the repository's root package.json never sees these dependencies
  scripts/            pack.sh, snapshot-volume.sh, sync-boot.mjs
```

`make check` runs the offline checks for whichever of helm, terraform, cfn-lint and the CDK dependencies are installed.
