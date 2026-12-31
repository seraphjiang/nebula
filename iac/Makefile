# One command per job. Nothing here runs unless you run it; install and update targets need credentials for YOUR cluster or account.
# Variables (override on the command line):  make install-k8s IMAGE_REPOSITORY=registry.example.com/nebula
#   NEBULA_VERSION     release to run (default: the VERSION file of this checkout, or of the unpacked bundle)
#   IMAGE_REPOSITORY   where your release image lives (no default: there is no public image)
SHELL := /bin/bash
VERSION := $(shell cat ../VERSION 2>/dev/null || cat VERSION)
NEBULA_VERSION ?= $(VERSION)
IMAGE_REPOSITORY ?=
NAMESPACE ?= nebula
RELEASE ?= nebula
VALUES ?=
STACK ?= nebula
PARAMS ?= cloudformation/params.txt
TFVARS ?= terraform/examples/basic/terraform.tfvars
HELM ?= helm
TERRAFORM ?= terraform
DIST ?= dist
TF_DIR = terraform/examples/basic

.PHONY: help sync check pack render-k8s install-k8s update-k8s install-cfn update-cfn install-tf update-tf install-cdk update-cdk

help: ## list the targets
	@grep -E '^[a-z0-9-]+:.*## ' $(MAKEFILE_LIST) | sed 's/:.*## /\t/' | column -t -s $$'\t'

sync: ## copy common/boot.sh into the Terraform module, the CDK assets and the CloudFormation template
	node scripts/sync-boot.mjs

check: ## offline checks: boot copies, helm lint, terraform fmt and validate, cfn-lint, cdk tests (each only if its tool is installed)
	node scripts/sync-boot.mjs --check
	@if command -v $(HELM) >/dev/null; then $(HELM) lint k8s/helm/nebula; else echo "helm not installed: skipped"; fi
	@if command -v $(TERRAFORM) >/dev/null; then $(TERRAFORM) fmt -check -recursive terraform && cd $(TF_DIR) && $(TERRAFORM) init -backend=false -input=false >/dev/null && $(TERRAFORM) validate; else echo "terraform not installed: skipped"; fi
	@if command -v cfn-lint >/dev/null; then cfn-lint cloudformation/nebula.yaml; else echo "cfn-lint not installed: skipped"; fi
	@if [ -d cdk/node_modules ]; then cd cdk && npx jest; else echo "cdk dependencies not installed (cd cdk && npm ci): skipped"; fi

render-k8s: ## render the chart to plain manifests (k8s/rendered/nebula.yaml) for people without Helm
	{ echo "# Rendered from k8s/helm/nebula with default values and an ingress. Apply into a namespace: kubectl apply -n nebula -f nebula.yaml"; \
	  echo "# Edit the image, host and storage first. Use the chart for upgrades with snapshots; this bundle has no hooks."; \
	  $(HELM) template nebula k8s/helm/nebula --namespace $(NAMESPACE) --set ingress.enabled=true --set ingress.className=nginx --set ingress.tlsSecretName=nebula-tls --set auth.publicUrl=https://nebula.example.com; } > k8s/rendered/nebula.yaml

pack: ## build dist/nebula-iac-<version>.tgz plus SHA256SUMS (chart package, template, module, cdk app source, docs)
	DIST=$(DIST) VERSION=$(VERSION) HELM=$(HELM) bash scripts/pack.sh

# ---- Kubernetes (Helm) ----
# The snapshot hook is turned on by KUBECTL_IMAGE (an image that ships kubectl); the cluster needs a VolumeSnapshotClass.
HELM_SET = --set image.repository=$(IMAGE_REPOSITORY) --set image.tag=$(NEBULA_VERSION) $(if $(VALUES),-f $(VALUES))

install-k8s: ## helm upgrade --install (first install)
	@test -n "$(IMAGE_REPOSITORY)" || { echo "set IMAGE_REPOSITORY=registry.example.com/nebula"; exit 2; }
	$(HELM) upgrade --install $(RELEASE) k8s/helm/nebula --namespace $(NAMESPACE) --create-namespace $(HELM_SET) --wait --timeout 10m

update-k8s: ## the same command with a new NEBULA_VERSION; snapshots the volume first when KUBECTL_IMAGE is set
	@test -n "$(IMAGE_REPOSITORY)" || { echo "set IMAGE_REPOSITORY=registry.example.com/nebula"; exit 2; }
	@if [ -z "$(KUBECTL_IMAGE)" ]; then echo "KUBECTL_IMAGE not set: NO snapshot will be taken before this upgrade"; fi
	$(HELM) upgrade --install $(RELEASE) k8s/helm/nebula --namespace $(NAMESPACE) $(HELM_SET) \
	  $(if $(KUBECTL_IMAGE),--set backup.volumeSnapshot.enabled=true --set backup.volumeSnapshot.kubectlImage=$(KUBECTL_IMAGE) $(if $(SNAPSHOT_CLASS),--set backup.volumeSnapshot.className=$(SNAPSHOT_CLASS))) --wait --timeout 10m

# ---- CloudFormation ----
install-cfn: ## aws cloudformation deploy (creates the stack from PARAMS)
	NEBULA_VERSION=$(if $(filter command line,$(origin NEBULA_VERSION)),$(NEBULA_VERSION)) cloudformation/launch.sh $(STACK) $(PARAMS)

update-cfn: ## the same with a new NEBULA_VERSION: snapshot, then a change set and deploy (add REVIEW=1 to stop at the change set)
	NEBULA_VERSION=$(NEBULA_VERSION) cloudformation/launch.sh $(STACK) $(PARAMS) $(if $(REVIEW),--review)

# ---- Terraform ----
install-tf: ## terraform init and apply (variables from TFVARS)
	cd $(TF_DIR) && $(TERRAFORM) init -input=false && $(TERRAFORM) apply -var-file=$(abspath $(TFVARS)) $(if $(filter command line,$(origin NEBULA_VERSION)),-var nebula_version=$(NEBULA_VERSION))

update-tf: ## snapshot the data volume, then apply with the new NEBULA_VERSION
	vol=$$(cd $(TF_DIR) && $(TERRAFORM) output -raw data_volume_id) && scripts/snapshot-volume.sh $$vol pre-update-$(STACK)
	cd $(TF_DIR) && $(TERRAFORM) init -input=false && $(TERRAFORM) apply -var-file=$(abspath $(TFVARS)) -var nebula_version=$(NEBULA_VERSION)

# ---- CDK ----
install-cdk: ## npm ci, then cdk deploy (settings from cdk/cdk.context.json, see cdk/context.example.json)
	cd cdk && npm ci && npx cdk deploy $(STACK) --require-approval broadening $(if $(filter command line,$(origin NEBULA_VERSION)),-c nebulaVersion=$(NEBULA_VERSION)) $(if $(IMAGE_REPOSITORY),-c imageRepository=$(IMAGE_REPOSITORY))

update-cdk: ## snapshot the data volume, then cdk deploy with the new NEBULA_VERSION
	vol=$$(aws cloudformation describe-stacks --stack-name $(STACK) --query "Stacks[0].Outputs[?OutputKey=='DataVolumeId'].OutputValue" --output text) && scripts/snapshot-volume.sh $$vol pre-update-$(STACK)
	cd cdk && npm ci && npx cdk deploy $(STACK) --require-approval broadening -c nebulaVersion=$(NEBULA_VERSION) $(if $(IMAGE_REPOSITORY),-c imageRepository=$(IMAGE_REPOSITORY))
