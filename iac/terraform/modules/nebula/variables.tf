variable "name" {
  description = "Name prefix for every resource (letters, digits, hyphens)."
  type        = string
  default     = "nebula"
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,30}$", var.name))
    error_message = "name must be 2 to 31 lowercase letters, digits or hyphens, starting with a letter."
  }
}

variable "nebula_version" {
  description = "Nebula release to run (the image tag). Change it and apply to update."
  type        = string
  validation {
    condition     = can(regex("^[0-9]+\\.[0-9]+\\.[0-9]+([-+][0-9A-Za-z.-]+)?$", var.nebula_version))
    error_message = "nebula_version must look like 1.2.3."
  }
}

variable "image_repository" {
  description = "Image repository without a tag, for example registry.example.com/nebula (a private registry you push the release image to)."
  type        = string
}

variable "image_digest" {
  description = "Optional sha256 digest. When set the image is pinned by digest and nebula_version is only a label."
  type        = string
  default     = ""
  validation {
    condition     = can(regex("^(sha256:[a-f0-9]{64})?$", var.image_digest))
    error_message = "image_digest must be empty or sha256:<64 hex digits>."
  }
}

variable "vpc_id" {
  type = string
}

variable "public_subnet_ids" {
  description = "At least two subnets for the load balancer."
  type        = list(string)
  validation {
    condition     = length(var.public_subnet_ids) >= 2
    error_message = "A load balancer needs at least two subnets."
  }
}

variable "instance_subnet_id" {
  description = "Private subnet for the instance (egress over HTTPS through a NAT gateway or VPC endpoints)."
  type        = string
}

variable "availability_zone" {
  description = "The zone of instance_subnet_id. The data volume lives in one zone, so the instance must too."
  type        = string
}

variable "alb_scheme" {
  type    = string
  default = "internal"
  validation {
    condition     = contains(["internal", "internet-facing"], var.alb_scheme)
    error_message = "alb_scheme is internal or internet-facing."
  }
}

variable "allowed_cidr" {
  description = "Who may reach the load balancer on 443. No default on purpose; use 0.0.0.0/0 only if you mean it."
  type        = string
  validation {
    condition     = can(cidrnetmask(var.allowed_cidr))
    error_message = "allowed_cidr must be a CIDR block such as 203.0.113.0/24."
  }
}

variable "https_egress_cidr" {
  description = "Where the instance may open HTTPS connections (packages, image registry, OIDC, data sources)."
  type        = string
  default     = "0.0.0.0/0"
}

variable "certificate_arn" {
  description = "ACM certificate for the HTTPS listener (TLS ends at the load balancer)."
  type        = string
}

variable "public_url" {
  description = "The address people use, for example https://nebula.example.com (no trailing slash)."
  type        = string
  validation {
    condition     = can(regex("^https://[a-z0-9.-]+(:[0-9]+)?$", var.public_url))
    error_message = "public_url must be https://host with no path."
  }
}

variable "instance_type" {
  type    = string
  default = "t3.small"
}

variable "architecture" {
  description = "x86_64 or arm64; must match the image you pushed and instance_type (t4g is arm64)."
  type        = string
  default     = "x86_64"
  validation {
    condition     = contains(["x86_64", "arm64"], var.architecture)
    error_message = "architecture is x86_64 or arm64."
  }
}

variable "data_volume_size_gib" {
  type    = number
  default = 20
  validation {
    condition     = var.data_volume_size_gib >= 8
    error_message = "At least 8 GiB."
  }
}

variable "volume_kms_key_arn" {
  description = "Optional customer managed key for the data volume. Empty uses the AWS managed EBS key. The volume is always encrypted."
  type        = string
  default     = ""
}

variable "restore_snapshot_id" {
  description = "Optional. Creates the data volume from this snapshot (a roll back after a schema change). Replaces the volume, which prevent_destroy blocks on purpose: see docs/IAC.md, Roll back."
  type        = string
  default     = ""
  validation {
    condition     = can(regex("^(snap-[0-9a-f]{8,17})?$", var.restore_snapshot_id))
    error_message = "restore_snapshot_id must be empty or a snapshot id such as snap-0123456789abcdef0."
  }
}

variable "backup_retention_days" {
  description = "Daily snapshots of the data volume are kept this many days."
  type        = number
  default     = 14
}

variable "log_retention_days" {
  type    = number
  default = 90
}

variable "oidc_issuer" {
  description = "Optional issuer URL of your identity provider. Empty means local accounts only."
  type        = string
  default     = ""
}

variable "oidc_client_id" {
  type    = string
  default = ""
}

variable "oidc_client_secret_arn" {
  description = "Optional ARN of a Secrets Manager secret (plain string) with the OIDC client secret. The secret itself never goes into Terraform."
  type        = string
  default     = ""
}

variable "tags" {
  type    = map(string)
  default = {}
}
