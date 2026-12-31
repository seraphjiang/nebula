# Example root for the Nebula module. Copy terraform.tfvars.example to terraform.tfvars, fill in, then:
#   terraform init && terraform apply
# Update: change nebula_version in terraform.tfvars and run terraform apply again (iac/Makefile update-tf snapshots the volume first).
# State: use a remote backend with locking and encryption for anything real (this example keeps local state so it validates offline).

terraform {
  required_version = ">= 1.5"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = ">= 6.0, < 7.0"
    }
  }
}

provider "aws" {
  region = var.region
}

variable "region" {
  type = string
}

variable "nebula_version" {
  type = string
}

variable "image_repository" {
  type = string
}

variable "image_digest" {
  type    = string
  default = ""
}

variable "vpc_id" {
  type = string
}

variable "public_subnet_ids" {
  type = list(string)
}

variable "instance_subnet_id" {
  type = string
}

variable "availability_zone" {
  type = string
}

variable "allowed_cidr" {
  type = string
}

variable "certificate_arn" {
  type = string
}

variable "public_url" {
  type = string
}

variable "restore_snapshot_id" {
  type    = string
  default = ""
}

variable "oidc_issuer" {
  type    = string
  default = ""
}

variable "oidc_client_id" {
  type    = string
  default = ""
}

variable "oidc_client_secret_arn" {
  type    = string
  default = ""
}

module "nebula" {
  source = "../../modules/nebula"

  nebula_version         = var.nebula_version
  image_repository       = var.image_repository
  image_digest           = var.image_digest
  vpc_id                 = var.vpc_id
  public_subnet_ids      = var.public_subnet_ids
  instance_subnet_id     = var.instance_subnet_id
  availability_zone      = var.availability_zone
  allowed_cidr           = var.allowed_cidr
  certificate_arn        = var.certificate_arn
  public_url             = var.public_url
  restore_snapshot_id    = var.restore_snapshot_id
  oidc_issuer            = var.oidc_issuer
  oidc_client_id         = var.oidc_client_id
  oidc_client_secret_arn = var.oidc_client_secret_arn
}

output "load_balancer_dns_name" {
  value = module.nebula.load_balancer_dns_name
}

output "data_volume_id" {
  value = module.nebula.data_volume_id
}

output "log_group_name" {
  value = module.nebula.log_group_name
}
