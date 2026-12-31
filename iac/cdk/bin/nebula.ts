#!/usr/bin/env node
// Entry point. Every setting is a CDK context value, so the update command is one line:
//   cdk deploy -c nebulaVersion=0.2.0 (the other values stay in cdk.context.json or on the command line).
// See iac/cdk/context.example.json for the full list. Nothing secret is read here: the OIDC client secret is a Secrets Manager ARN.
import { App } from "aws-cdk-lib";
import { RetentionDays } from "aws-cdk-lib/aws-logs";
import { NebulaStack } from "../lib/nebula-stack";

const app = new App();
const get = (k: string): string | undefined => {
  const v = app.node.tryGetContext(k);
  return v === undefined || v === null || v === "" ? undefined : String(v);
};
const need = (k: string): string => {
  const v = get(k);
  if (v === undefined) throw new Error(`missing context value ${k} (cdk deploy -c ${k}=...; see iac/cdk/context.example.json)`);
  return v;
};
const list = (k: string): string[] => need(k).split(",").map((x) => x.trim()).filter(Boolean);

new NebulaStack(app, get("stackName") ?? "nebula", {
  env: { account: process.env.CDK_DEFAULT_ACCOUNT, region: process.env.CDK_DEFAULT_REGION },
  nebulaVersion: need("nebulaVersion"),
  imageRepository: need("imageRepository"),
  imageDigest: get("imageDigest"),
  vpcId: need("vpcId"),
  publicSubnetIds: list("publicSubnetIds"),
  instanceSubnetId: need("instanceSubnetId"),
  availabilityZone: need("availabilityZone"),
  albScheme: (get("albScheme") as "internal" | "internet-facing" | undefined) ?? "internal",
  allowedCidr: need("allowedCidr"),
  httpsEgressCidr: get("httpsEgressCidr"),
  certificateArn: need("certificateArn"),
  publicUrl: need("publicUrl"),
  instanceType: get("instanceType"),
  architecture: get("architecture") as "x86_64" | "arm64" | undefined,
  dataVolumeSizeGiB: get("dataVolumeSizeGiB") ? Number(get("dataVolumeSizeGiB")) : undefined,
  volumeKmsKeyArn: get("volumeKmsKeyArn"),
  restoreFromSnapshotId: get("restoreFromSnapshotId"),
  backupRetentionDays: get("backupRetentionDays") ? Number(get("backupRetentionDays")) : undefined,
  logRetentionDays: get("logRetentionDays") ? (Number(get("logRetentionDays")) as RetentionDays) : undefined,
  oidcIssuer: get("oidcIssuer"),
  oidcClientId: get("oidcClientId"),
  oidcClientSecretArn: get("oidcClientSecretArn"),
});
