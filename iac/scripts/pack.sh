#!/usr/bin/env bash
# Build the versioned IaC bundle: dist/nebula-iac-<version>.tgz and dist/SHA256SUMS.
#   VERSION=0.1.0 DIST=dist HELM=helm bash iac/scripts/pack.sh        (run from the iac directory; `make pack` does)
# The bundle holds the Helm chart (source and, when helm is installed, the packaged chart), the rendered manifests, the CloudFormation
# template and launch script, the Terraform module and example, the CDK app source (no node_modules, no cdk.out), the shared boot script,
# the Makefile, the helper scripts and the docs. The tar is reproducible: sorted names, fixed owner and times, no gzip timestamp.
# PACK_NO_HELM=1 skips the chart package (used by the test, which has no helm).
set -euo pipefail
iac="$(cd "$(dirname "$0")/.." && pwd)"
version="${VERSION:-$(cat "$iac/../VERSION")}"
dist="${DIST:-$iac/dist}"
helm="${HELM:-helm}"
case "$version" in [0-9]*.[0-9]*.[0-9]*) ;; *) echo "version must look like 1.2.3: $version" >&2; exit 2 ;; esac
case "$dist" in /*) ;; *) dist="$PWD/$dist" ;; esac

name="nebula-iac-$version"
stage="$(mktemp -d)"
trap 'rm -rf -- "$stage"' EXIT
root="$stage/$name"
mkdir -p "$root" "$dist"

copy() { # copy <relative path in iac> [<relative path in bundle>]
  local src="$iac/$1" dst="$root/${2:-$1}"
  mkdir -p "$(dirname "$dst")"
  cp -a "$src" "$dst"
}
echo "$version" > "$root/VERSION"
copy README.md
copy Makefile
copy common
copy scripts
copy k8s/helm
copy k8s/rendered
copy cloudformation
copy terraform
for f in package.json package-lock.json tsconfig.json cdk.json context.example.json bin lib test assets; do copy "cdk/$f"; done
[ -f "$iac/../docs/IAC.md" ] && cp "$iac/../docs/IAC.md" "$root/IAC.md"
# nothing local or secret goes into a bundle
find "$root" \( -name node_modules -o -name cdk.out -o -name .terraform -o -name '*.tfstate*' -o -name '*.tfvars' -o -name params.txt -o -name cdk.context.json \) -prune -exec rm -rf -- {} +

if [ -z "${PACK_NO_HELM:-}" ]; then
  command -v "$helm" >/dev/null || { echo "helm is needed to package the chart (or set PACK_NO_HELM=1)" >&2; exit 2; }
  "$helm" package "$iac/k8s/helm/nebula" --version "$version" --app-version "$version" --destination "$root/k8s" >/dev/null
fi

out="$dist/$name.tgz"
(cd "$stage" && find "$name" -print0 | LC_ALL=C sort -z | tar -c --null --no-recursion --owner=0 --group=0 --numeric-owner --mtime='2026-01-01 00:00:00 UTC' -T - -f - | gzip -n -9) > "$out"
(cd "$dist" && sha256sum "$name.tgz" > SHA256SUMS)
echo "wrote $out"
echo "wrote $dist/SHA256SUMS"
tar -tzf "$out"
