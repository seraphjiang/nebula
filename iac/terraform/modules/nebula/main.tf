# Nebula on one EC2 instance behind an HTTPS load balancer, data on a separate encrypted EBS volume that survives updates.
# One instance, never two: Nebula keeps its state in SQLite files in one data directory.
# Update: change nebula_version and run terraform apply (a few minutes of downtime: the old instance stops, the new one attaches the volume).
# Roll back: set the previous nebula_version and apply; that works only when the new version applied no schema change (migrations are
# append-only and forward only). Otherwise restore the pre-update snapshot into a new volume (docs/IAC.md). Never deployed by the authors:
# validated offline with terraform validate and fmt.

data "aws_partition" "current" {}
data "aws_region" "current" {}
data "aws_caller_identity" "current" {}

locals {
  image           = var.image_digest != "" ? "${var.image_repository}@${var.image_digest}" : "${var.image_repository}:${var.nebula_version}"
  has_volume_key  = var.volume_kms_key_arn != ""
  has_oidc_secret = var.oidc_client_secret_arn != ""
  tags            = merge({ "nebula-stack" = var.name }, var.tags)
  boot_env        = <<-ENV
    AWS_REGION=${data.aws_region.current.region}
    VOLUME_ID=${aws_ebs_volume.data.id}
    LOG_GROUP=${aws_cloudwatch_log_group.this.name}
    PUBLIC_URL=${var.public_url}
    NEBULA_IMAGE=${local.image}
    OIDC_ISSUER=${var.oidc_issuer}
    OIDC_CLIENT_ID=${var.oidc_client_id}
    OIDC_SECRET_ARN=${var.oidc_client_secret_arn}
  ENV
  user_data = join("", [
    "#!/bin/bash\nmkdir -p /etc/nebula && (umask 077; cat > /etc/nebula/boot.env) <<'ENVFILE'\n",
    local.boot_env,
    "ENVFILE\n",
    file("${path.module}/boot.sh"),
  ])
}

# The data. prevent_destroy keeps `terraform destroy` from deleting it; to remove it on purpose, snapshot it, then remove this block (docs/IAC.md).
resource "aws_ebs_volume" "data" {
  availability_zone = var.availability_zone
  size              = var.data_volume_size_gib
  snapshot_id       = var.restore_snapshot_id != "" ? var.restore_snapshot_id : null
  type              = "gp3"
  encrypted         = true
  kms_key_id        = local.has_volume_key ? var.volume_kms_key_arn : null
  tags              = merge(local.tags, { Name = "${var.name}-data", "nebula-backup" = var.name })

  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_cloudwatch_log_group" "this" {
  name              = "/nebula/${var.name}"
  retention_in_days = var.log_retention_days
  tags              = local.tags
}

resource "aws_security_group" "alb" {
  name_prefix = "${var.name}-alb-"
  description = "Nebula load balancer, HTTPS from allowed_cidr only"
  vpc_id      = var.vpc_id
  tags        = local.tags

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_vpc_security_group_ingress_rule" "alb_https" {
  security_group_id = aws_security_group.alb.id
  cidr_ipv4         = var.allowed_cidr
  from_port         = 443
  to_port           = 443
  ip_protocol       = "tcp"
  description       = "HTTPS"
}

resource "aws_vpc_security_group_egress_rule" "alb_to_instance" {
  security_group_id            = aws_security_group.alb.id
  referenced_security_group_id = aws_security_group.instance.id
  from_port                    = 8210
  to_port                      = 8210
  ip_protocol                  = "tcp"
}

resource "aws_security_group" "instance" {
  name_prefix = "${var.name}-instance-"
  description = "Nebula instance, port 8210 from the load balancer only, no SSH (use Session Manager), HTTPS egress"
  vpc_id      = var.vpc_id
  tags        = local.tags

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_vpc_security_group_ingress_rule" "instance_from_alb" {
  security_group_id            = aws_security_group.instance.id
  referenced_security_group_id = aws_security_group.alb.id
  from_port                    = 8210
  to_port                      = 8210
  ip_protocol                  = "tcp"
  description                  = "From the load balancer"
}

resource "aws_vpc_security_group_egress_rule" "instance_https" {
  security_group_id = aws_security_group.instance.id
  cidr_ipv4         = var.https_egress_cidr
  from_port         = 443
  to_port           = 443
  ip_protocol       = "tcp"
  description       = "HTTPS out"
}

resource "aws_lb" "this" {
  name_prefix                = "nbl-"
  internal                   = var.alb_scheme == "internal"
  load_balancer_type         = "application"
  subnets                    = var.public_subnet_ids
  security_groups            = [aws_security_group.alb.id]
  drop_invalid_header_fields = true
  desync_mitigation_mode     = "strictest"
  tags                       = local.tags
}

resource "aws_lb_target_group" "this" {
  name_prefix          = "nbl-"
  vpc_id               = var.vpc_id
  protocol             = "HTTP"
  port                 = 8210
  target_type          = "instance"
  deregistration_delay = 20
  tags                 = local.tags

  health_check {
    path                = "/healthz"
    interval            = 15
    healthy_threshold   = 2
    unhealthy_threshold = 3
  }

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_lb_listener" "https" {
  load_balancer_arn = aws_lb.this.arn
  port              = 443
  protocol          = "HTTPS"
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-2021-06"
  certificate_arn   = var.certificate_arn

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.this.arn
  }
}

data "aws_iam_policy_document" "ec2_trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ec2.${data.aws_partition.current.dns_suffix}"]
    }
  }
}

data "aws_iam_policy_document" "host" {
  statement {
    sid       = "FindVolume"
    actions   = ["ec2:DescribeVolumes"]
    resources = ["*"] # describe calls cannot be limited to a resource
  }
  statement {
    sid     = "AttachOwnVolume"
    actions = ["ec2:AttachVolume"]
    resources = [
      "arn:${data.aws_partition.current.partition}:ec2:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:volume/${aws_ebs_volume.data.id}",
      "arn:${data.aws_partition.current.partition}:ec2:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:instance/*",
    ]
  }
  statement {
    sid       = "Logs"
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.this.arn}:*"]
  }
  statement {
    sid       = "EcrLogin"
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"]
  }
  statement {
    sid       = "EcrPull"
    actions   = ["ecr:BatchGetImage", "ecr:GetDownloadUrlForLayer", "ecr:BatchCheckLayerAvailability"]
    resources = ["arn:${data.aws_partition.current.partition}:ecr:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:repository/*"]
  }
  dynamic "statement" {
    for_each = local.has_volume_key ? [1] : []
    content {
      sid       = "VolumeKey"
      actions   = ["kms:CreateGrant", "kms:Decrypt", "kms:DescribeKey", "kms:GenerateDataKeyWithoutPlaintext"]
      resources = [var.volume_kms_key_arn]
    }
  }
  dynamic "statement" {
    for_each = local.has_oidc_secret ? [1] : []
    content {
      sid       = "OidcSecret"
      actions   = ["secretsmanager:GetSecretValue"]
      resources = [var.oidc_client_secret_arn]
    }
  }
}

resource "aws_iam_role" "instance" {
  name_prefix        = "${var.name}-host-"
  assume_role_policy = data.aws_iam_policy_document.ec2_trust.json
  tags               = local.tags
}

resource "aws_iam_role_policy" "host" {
  name   = "nebula-host"
  role   = aws_iam_role.instance.id
  policy = data.aws_iam_policy_document.host.json
}

resource "aws_iam_role_policy_attachment" "ssm" {
  role       = aws_iam_role.instance.name
  policy_arn = "arn:${data.aws_partition.current.partition}:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

resource "aws_iam_instance_profile" "instance" {
  name_prefix = "${var.name}-host-"
  role        = aws_iam_role.instance.name
}

data "aws_ssm_parameter" "ami" {
  name = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-${var.architecture}"
}

resource "aws_launch_template" "this" {
  name_prefix   = "${var.name}-"
  image_id      = data.aws_ssm_parameter.ami.value
  instance_type = var.instance_type
  user_data     = base64encode(local.user_data)

  iam_instance_profile {
    arn = aws_iam_instance_profile.instance.arn
  }

  vpc_security_group_ids = [aws_security_group.instance.id]

  # IMDSv2 only, one hop: containers on the instance cannot reach the metadata service.
  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
    http_endpoint               = "enabled"
  }

  block_device_mappings {
    device_name = "/dev/xvda"
    ebs {
      volume_size           = 12
      volume_type           = "gp3"
      encrypted             = true
      delete_on_termination = true
    }
  }

  tag_specifications {
    resource_type = "instance"
    tags          = merge(local.tags, { Name = var.name })
  }

  update_default_version = true
  tags                   = local.tags
}

# One instance, replaced old-first (the volume attaches to one instance): min_healthy_percentage 0 stops the old one before the new one starts.
resource "aws_autoscaling_group" "this" {
  name_prefix         = "${var.name}-"
  min_size            = 1
  max_size            = 1
  desired_capacity    = 1
  vpc_zone_identifier = [var.instance_subnet_id]
  target_group_arns   = [aws_lb_target_group.this.arn]

  health_check_type         = "ELB"
  health_check_grace_period = 900

  launch_template {
    id      = aws_launch_template.this.id
    version = aws_launch_template.this.latest_version
  }

  instance_refresh {
    strategy = "Rolling"
    preferences {
      min_healthy_percentage = 0
      max_healthy_percentage = 100
      instance_warmup        = 300
    }
  }

  tag {
    key                 = "Name"
    value               = var.name
    propagate_at_launch = true
  }

  depends_on = [aws_lb_listener.https]
}

data "aws_iam_policy_document" "dlm_trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["dlm.${data.aws_partition.current.dns_suffix}"]
    }
  }
}

data "aws_iam_policy_document" "dlm" {
  statement {
    actions   = ["ec2:CreateSnapshot", "ec2:CreateSnapshots", "ec2:DeleteSnapshot", "ec2:DescribeVolumes", "ec2:DescribeSnapshots"]
    resources = ["*"]
  }
  statement {
    actions   = ["ec2:CreateTags"]
    resources = ["arn:${data.aws_partition.current.partition}:ec2:*::snapshot/*"]
  }
}

resource "aws_iam_role" "dlm" {
  name_prefix        = "${var.name}-dlm-"
  assume_role_policy = data.aws_iam_policy_document.dlm_trust.json
  tags               = local.tags
}

resource "aws_iam_role_policy" "dlm" {
  name   = "snapshots"
  role   = aws_iam_role.dlm.id
  policy = data.aws_iam_policy_document.dlm.json
}

resource "aws_dlm_lifecycle_policy" "daily" {
  description        = "Daily snapshots of the Nebula data volume of ${var.name}"
  execution_role_arn = aws_iam_role.dlm.arn
  state              = "ENABLED"
  tags               = local.tags

  policy_details {
    resource_types = ["VOLUME"]
    target_tags    = { "nebula-backup" = var.name }

    schedule {
      name      = "daily"
      copy_tags = true
      create_rule {
        interval      = 24
        interval_unit = "HOURS"
        times         = ["03:00"]
      }
      retain_rule {
        count = var.backup_retention_days
      }
    }
  }
}
