output "load_balancer_dns_name" {
  description = "Point the DNS name of public_url at this."
  value       = aws_lb.this.dns_name
}

output "data_volume_id" {
  description = "Snapshot this before an update (iac/Makefile does)."
  value       = aws_ebs_volume.data.id
}

output "log_group_name" {
  description = "The one-time setup token of a first start is printed here."
  value       = aws_cloudwatch_log_group.this.name
}

output "running_version" {
  value = var.nebula_version
}
