# Installing and updating Nebula with infrastructure as code (`iac/`)

Status: built and validated offline only (2026-12-31). Nothing here has been applied to a real cluster or cloud account by its authors. Quick reference: `iac/README.md`. Backlog: IAC-1 in `docs/BACKLOG.md`.

Four independent projects give the same result, each with one command to install and one to update:

| Folder | Tool | Result |
|---|---|---|
| `iac/k8s` | Helm chart (and rendered plain manifests) | one StatefulSet pod with a persistent volume, Service, optional Ingress, NetworkPolicy |
| `iac/cloudformation` | CloudFormation template and `launch.sh` | one EC2 instance, an encrypted EBS data volume, an HTTPS load balancer |
| `iac/terraform` | Terraform module and an example root | the same AWS design |
| `iac/cdk` | AWS CDK app in TypeScript, with its own `package.json` | the same AWS design |

`iac/Makefile` has `install-k8s`, `install-cfn`, `install-tf`, `install-cdk`, the matching `update-*`, `pack`, `check` and `sync`. `make pack` builds `nebula-iac-<version>.tgz` with a `SHA256SUMS` file (reproducible: sorted names, fixed owner and time, no gzip timestamp).

## Why it looks like this

1. **One writer.** Nebula keeps its state in SQLite files in one data directory (`NEBULA_HOME`, `/data` in the image). Two servers on one directory are unsafe (backlog X49.1 will make the server refuse). So every project runs exactly one pod or instance on one persistent volume, and an update stops the old one before it starts the new one. That is why an update has a short downtime (seconds to a few minutes) and not zero downtime: a rolling update with two pods or instances on one volume would be the danger, not the cure.
2. **Kubernetes: a StatefulSet, `replicas: 1`.** It deletes the old pod before it creates the new one with the same name, so two pods never share the claim. The claim comes from `volumeClaimTemplates`, so `helm uninstall` does not delete it (`persistentVolumeClaimRetentionPolicy: Retain`).
3. **AWS: an Auto Scaling group of one instance, not Fargate.** The data volume is a separate `AWS::EC2::Volume` that the instance attaches at boot (`iac/common/boot.sh`). An update replaces the instance and keeps the volume. A volume managed by an ECS task is created with the task and is not reused by the next one, so it cannot carry state across an update; this is why the older sketch `deploy/aws/silo.yaml` is not the base here (it stays as the multi-tenant design sketch, `docs/AWS.md`). The group uses minimum healthy 0 and batch size 1: the old instance is terminated first, then the new one boots, waits for the volume to be released, attaches it and passes the health check.
4. **The version is a plain parameter.** The image is `<repository>:<version>`, or `<repository>@<digest>` when you give a digest (a pin; the version is then only a label). The chart, the template, the module and the CDK app all take the same value.

## What you need before the first install

- The image. The `Dockerfile` builds it (`docker build --build-arg VERSION=0.1.0 -t nebula:local .`). Push it to a registry you control (a private one for AWS: the instance role may pull from your ECR repositories; for another registry put credentials in a Kubernetes image pull secret or arrange the pull yourself). The repository name goes in `IMAGE_REPOSITORY` / `image.repository` / `ImageRepository` / `image_repository` / `imageRepository`. There is no default and no public image. Releases (`gh release create`, CI job `release`) attach `dist/nebula-*` binaries and `SHA256SUMS`; those are for hosts, the image is for these projects.
- Kubernetes: a cluster, an ingress controller if you want an Ingress, a certificate Secret (for example from cert-manager) if you want https, and a CSI driver with snapshots if you want the upgrade snapshot.
- AWS: a VPC, at least two subnets for the load balancer, one private subnet for the instance with HTTPS egress (NAT gateway or VPC endpoints), the Availability Zone of that subnet, an ACM certificate in the same region, and a DNS name that you point at the load balancer after the first install. An optional Secrets Manager secret (plain string) for the single sign-on client secret.

## Install

Kubernetes:

```
make -C iac install-k8s IMAGE_REPOSITORY=registry.example.com/nebula
# the same command by hand
helm upgrade --install nebula iac/k8s/helm/nebula --namespace nebula --create-namespace \
  --set image.repository=registry.example.com/nebula --set image.tag=0.1.0 --wait --timeout 10m
```

Put the other values (host, storage class, size, single sign-on, egress rules) in a file and add `VALUES=my-values.yaml`. Without Helm: `kubectl apply -n nebula -f iac/k8s/rendered/nebula.yaml` after editing the image, host and storage (`make render-k8s` regenerates it; the rendered bundle has no upgrade snapshot hook).

CloudFormation:

```
cp iac/cloudformation/params.example iac/cloudformation/params.txt   # fill in; params.txt is not tracked
iac/cloudformation/launch.sh nebula iac/cloudformation/params.txt
```

Terraform:

```
cp iac/terraform/examples/basic/terraform.tfvars.example iac/terraform/examples/basic/terraform.tfvars   # fill in
make -C iac install-tf
```

CDK:

```
cp iac/cdk/context.example.json iac/cdk/cdk.context.json   # fill in
make -C iac install-cdk
```

After the first AWS install: point your DNS name at the `LoadBalancerDnsName` output, then read the one-time setup token from the log group (`LogGroupName` output; the first start prints it) and create the first administrator with `POST /auth/setup` (`docs/GETTING-STARTED.md`). On Kubernetes the token is in `kubectl logs nebula-0`.

## Update

Change the version and run the same command. The makefile targets add the snapshot.

| Tool | Command |
|---|---|
| Kubernetes | `make -C iac update-k8s IMAGE_REPOSITORY=registry.example.com/nebula NEBULA_VERSION=0.2.0 KUBECTL_IMAGE=<image that ships kubectl>` |
| CloudFormation | `NEBULA_VERSION=0.2.0 iac/cloudformation/launch.sh nebula iac/cloudformation/params.txt` (add `--review` to stop at the change set) |
| Terraform | `make -C iac update-tf NEBULA_VERSION=0.2.0` |
| CDK | `make -C iac update-cdk NEBULA_VERSION=0.2.0` |

What happens: the volume is snapshotted (Kubernetes: a pre-upgrade hook Job creates a `VolumeSnapshot` and waits until it is ready; if that fails the upgrade stops before anything is touched; AWS: `scripts/snapshot-volume.sh` makes an EBS snapshot and waits), then the compute is replaced and the new version starts on the same volume. Expect downtime of a few seconds (Kubernetes, a small image already pulled) to a few minutes (AWS: instance boot, Docker install, volume attach, health check). Migrations run when the new version starts.

Without `KUBECTL_IMAGE` the Kubernetes update takes no snapshot and says so. A daily snapshot policy (14 days) runs on AWS regardless.

## Roll back

Migrations are append-only and forward only. So:

- **The new version applied no schema change** (check the release notes): run the update with the previous version. On Kubernetes `helm rollback nebula` also works.
- **It did** (or you are not sure): the old version cannot read the new schema. Restore the snapshot taken before the update into a new volume, then run the previous version on it.
  - Kubernetes: create a claim from the `VolumeSnapshot` (`dataSource` of the claim, name `data-nebula-0` after deleting the StatefulSet with `--cascade=orphan`; the exact steps depend on your CSI driver), then upgrade to the previous version.
  - CloudFormation and CDK: deploy with the previous version and `RestoreFromSnapshotId=snap-...` (`-c restoreFromSnapshotId=snap-...` for CDK). The volume is replaced, the old one is snapshotted first, and the instance attaches the restored one. Clear the value afterwards.
  - Terraform: the volume has `prevent_destroy`. Remove that line, apply with `restore_snapshot_id` and the previous `nebula_version`, put the line back and apply again.
- A failed CloudFormation or CDK update rolls the stack back by itself (the previous launch template, the same volume). That is safe only if the failed version did not migrate the data before it failed.

## Security defaults

| Area | What the projects do |
|---|---|
| Sign-in | `--auth` is always on. The first administrator is made with the one-time setup token. Optional OIDC; the client secret is a Kubernetes Secret reference or a Secrets Manager ARN, read on the host or by an init step into a 0400 or 0600 file (Nebula refuses a secret file others can read). No secret is in a template, a values file, a parameter, user data or an environment variable. |
| TLS | Ends at the ingress or the load balancer (TLS 1.3 policy). The listener is HTTPS only. |
| Containers | Non-root (65532), read-only root filesystem, all capabilities dropped, no privilege escalation, seccomp default, a small tmpfs for `/tmp`, process limit on AWS. Kubernetes' prepare step runs as root with only the capabilities it needs and then exits. |
| Network (Kubernetes) | Default deny. Ingress only on port 8210 from the peers you name (the ingress controller's namespace by default); egress only to cluster DNS plus the rules you add (`networkPolicy.egressExtra`) for your identity provider and data sources. Needs a CNI that enforces NetworkPolicy. |
| Network (AWS) | The load balancer accepts 443 only from `AllowedCidr` (no default). The instance accepts 8210 only from the load balancer, has no SSH (use Session Manager) and opens HTTPS only. Put the instance in a private subnet. |
| Metadata | IMDSv2 required, hop limit 1, so containers on the instance cannot reach the metadata service. |
| Storage | Encrypted EBS (your key or the AWS managed key), encrypted root volume, encrypted snapshots, no public bucket (none is created). |
| IAM | The instance role can describe volumes, attach its own volume, write its log group, pull images and read the one OIDC secret you name; no wildcard action. The describe and registry-login calls cannot be limited to a resource. |
| Hygiene | No real host names, account ids or home paths in tracked files; examples use `123456789012`, `example.com` and documentation IP ranges. |

## Things the projects deliberately do not do

- No second replica, no autoscaling, no zero-downtime update (see "Why it looks like this").
- No database server. State is SQLite on the volume; `docs/AWS.md` describes the Postgres target that does not exist yet.
- No WAF, no DNS records, no ACM certificate, no VPC (you bring them), no multi-tenant control plane (`docs/AWS.md`).
- No automatic deletion of anything: snapshots and the data claim stay until you delete them.

## What was not verified

Validated offline: `helm lint` and `helm template` (default values and with the snapshot hook, the single sign-on settings and a digest), `terraform fmt -check`, `terraform init -backend=false` and `terraform validate`, `cfn-lint` on the CloudFormation template and on the template that `cdk synth` produces, `cdk synth`, the CDK assertions (`iac/cdk/test`), and the repository test that parses every file and checks the invariants (`tests/unit/iac.test.mjs`).

Not verifiable without a real cluster or account, and therefore not verified: that an install and an update actually work end to end; the boot script on a real Amazon Linux 2023 instance (Docker install, volume attach timing, NVMe device path, awslogs driver); the old instance releasing the volume in time; the auto scaling replacement order; the ALB health check against a real start; the snapshot hook against a real CSI driver and the `kubectl` image you choose; the NetworkPolicy with your CNI; that the single sign-on redirect works behind your ingress; real costs. The first run of each project should be on a throwaway cluster or account.

## Keeping the copies equal

The host bootstrap `iac/common/boot.sh` exists in three places (the Terraform module, the CDK assets and the CloudFormation user data). `node iac/scripts/sync-boot.mjs` copies it; `--check` (and the test) fails when a copy differs. The chart and the OpenAPI version follow `VERSION` (`node scripts/version.mjs check`).
