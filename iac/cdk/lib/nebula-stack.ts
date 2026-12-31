// Nebula on one EC2 instance behind an HTTPS load balancer; the data sits on a separate encrypted EBS volume that survives updates.
// One instance, never two: Nebula keeps its state in SQLite files in one data directory.
// Update: `cdk deploy -c nebulaVersion=<new>` (iac/Makefile update-cdk snapshots the volume first). A few minutes of downtime: the old
// instance stops, the new one boots, attaches the volume and passes the health check.
// Roll back: deploy the previous version; that works only when the new version applied no schema change (migrations are append-only and
// forward only). Otherwise restore the pre-update snapshot into a new volume (docs/IAC.md). Never deployed by the authors: `cdk synth` and
// the assertions in test/ are the validation.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { Aws, CfnOutput, Duration, RemovalPolicy, Size, Stack, StackProps, Tags } from "aws-cdk-lib";
import * as autoscaling from "aws-cdk-lib/aws-autoscaling";
import * as dlm from "aws-cdk-lib/aws-dlm";
import * as ec2 from "aws-cdk-lib/aws-ec2";
import * as elbv2 from "aws-cdk-lib/aws-elasticloadbalancingv2";
import * as iam from "aws-cdk-lib/aws-iam";
import * as kms from "aws-cdk-lib/aws-kms";
import * as logs from "aws-cdk-lib/aws-logs";
import { Construct } from "constructs";

export interface NebulaProps extends StackProps {
  /** Nebula release to run (the image tag). Change it to update. */
  nebulaVersion: string;
  /** Image repository without a tag, for example registry.example.com/nebula. */
  imageRepository: string;
  /** Optional sha256 digest; when set the image is pinned by digest and nebulaVersion is only a label. */
  imageDigest?: string;
  vpcId: string;
  /** At least two subnets for the load balancer. */
  publicSubnetIds: string[];
  /** Private subnet for the instance (egress over HTTPS through a NAT gateway or VPC endpoints). */
  instanceSubnetId: string;
  /** The zone of instanceSubnetId; the data volume lives in one zone. */
  availabilityZone: string;
  albScheme?: "internal" | "internet-facing";
  /** Who may reach the load balancer on 443. No default on purpose. */
  allowedCidr: string;
  httpsEgressCidr?: string;
  certificateArn: string;
  /** For example https://nebula.example.com (no trailing slash). */
  publicUrl: string;
  instanceType?: string;
  architecture?: "x86_64" | "arm64";
  dataVolumeSizeGiB?: number;
  /** Optional customer managed key for the data volume; empty uses the AWS managed EBS key. */
  volumeKmsKeyArn?: string;
  /** Optional snapshot to create the data volume from (a roll back after a schema change). Replaces the volume; the old one is snapshotted first. */
  restoreFromSnapshotId?: string;
  backupRetentionDays?: number;
  logRetentionDays?: logs.RetentionDays;
  oidcIssuer?: string;
  oidcClientId?: string;
  /** ARN of a Secrets Manager secret (plain string) with the OIDC client secret. The secret itself never goes into CDK. */
  oidcClientSecretArn?: string;
}

const SEMVER = /^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$/;

export class NebulaStack extends Stack {
  constructor(scope: Construct, id: string, p: NebulaProps) {
    super(scope, id, p);
    if (!SEMVER.test(p.nebulaVersion)) throw new Error(`nebulaVersion must look like 1.2.3, got "${p.nebulaVersion}"`);
    if (p.imageDigest && !/^sha256:[a-f0-9]{64}$/.test(p.imageDigest)) throw new Error("imageDigest must be sha256:<64 hex digits>");
    if (!/^https:\/\/[a-z0-9.-]+(:[0-9]+)?$/.test(p.publicUrl)) throw new Error("publicUrl must be https://host with no path");
    if (p.restoreFromSnapshotId && !/^snap-[0-9a-f]{8,17}$/.test(p.restoreFromSnapshotId)) throw new Error("restoreFromSnapshotId must be a snapshot id such as snap-0123456789abcdef0");
    if (p.publicSubnetIds.length < 2) throw new Error("a load balancer needs at least two subnets");
    if (!/^([0-9]{1,3}\.){3}[0-9]{1,3}\/[0-9]{1,2}$/.test(p.allowedCidr)) throw new Error("allowedCidr must be a CIDR block such as 203.0.113.0/24");

    const image = p.imageDigest ? `${p.imageRepository}@${p.imageDigest}` : `${p.imageRepository}:${p.nebulaVersion}`;
    const arch = p.architecture ?? "x86_64";
    const vpc = ec2.Vpc.fromVpcAttributes(this, "Vpc", { vpcId: p.vpcId, availabilityZones: [p.availabilityZone], privateSubnetIds: [p.instanceSubnetId] });

    // The data. Kept when the stack or the volume resource is deleted or replaced: a snapshot is taken first.
    const volumeKey = p.volumeKmsKeyArn ? kms.Key.fromKeyArn(this, "VolumeKey", p.volumeKmsKeyArn) : undefined;
    const data = new ec2.Volume(this, "DataVolume", {
      availabilityZone: p.availabilityZone,
      size: Size.gibibytes(p.dataVolumeSizeGiB ?? 20),
      snapshotId: p.restoreFromSnapshotId || undefined,
      volumeType: ec2.EbsDeviceVolumeType.GP3,
      encrypted: true,
      encryptionKey: volumeKey,
      removalPolicy: RemovalPolicy.SNAPSHOT,
    });
    Tags.of(data).add("nebula-backup", this.stackName);

    const logGroup = new logs.LogGroup(this, "Logs", { retention: p.logRetentionDays ?? logs.RetentionDays.THREE_MONTHS });

    const albSg = new ec2.SecurityGroup(this, "AlbSg", { vpc, description: "Nebula load balancer, HTTPS from allowedCidr only", allowAllOutbound: false });
    albSg.addIngressRule(ec2.Peer.ipv4(p.allowedCidr), ec2.Port.tcp(443), "HTTPS");
    const instanceSg = new ec2.SecurityGroup(this, "InstanceSg", {
      vpc,
      description: "Nebula instance, port 8210 from the load balancer only, no SSH (use Session Manager), HTTPS egress",
      allowAllOutbound: false,
    });
    instanceSg.addIngressRule(albSg, ec2.Port.tcp(8210), "From the load balancer");
    instanceSg.addEgressRule(ec2.Peer.ipv4(p.httpsEgressCidr ?? "0.0.0.0/0"), ec2.Port.tcp(443), "HTTPS out");
    albSg.addEgressRule(instanceSg, ec2.Port.tcp(8210), "To the instance");

    const alb = new elbv2.CfnLoadBalancer(this, "Alb", {
      scheme: p.albScheme ?? "internal",
      type: "application",
      subnets: p.publicSubnetIds,
      securityGroups: [albSg.securityGroupId],
      loadBalancerAttributes: [
        { key: "routing.http.drop_invalid_header_fields.enabled", value: "true" },
        { key: "routing.http.desync_mitigation_mode", value: "strictest" },
      ],
    });
    const targetGroup = new elbv2.CfnTargetGroup(this, "TargetGroup", {
      vpcId: p.vpcId,
      protocol: "HTTP",
      port: 8210,
      targetType: "instance",
      healthCheckPath: "/healthz",
      healthCheckIntervalSeconds: 15,
      healthyThresholdCount: 2,
      targetGroupAttributes: [{ key: "deregistration_delay.timeout_seconds", value: "20" }],
    });
    const listener = new elbv2.CfnListener(this, "Listener", {
      loadBalancerArn: alb.ref,
      port: 443,
      protocol: "HTTPS",
      sslPolicy: "ELBSecurityPolicy-TLS13-1-2-2021-06",
      certificates: [{ certificateArn: p.certificateArn }],
      defaultActions: [{ type: "forward", targetGroupArn: targetGroup.ref }],
    });

    // Instance role: attach its own volume, write its logs, pull the image, Session Manager. No wildcard actions.
    const role = new iam.Role(this, "InstanceRole", {
      assumedBy: new iam.ServicePrincipal(`ec2.${Aws.URL_SUFFIX}`),
      managedPolicies: [iam.ManagedPolicy.fromAwsManagedPolicyName("AmazonSSMManagedInstanceCore")],
    });
    role.addToPrincipalPolicy(new iam.PolicyStatement({ sid: "FindVolume", actions: ["ec2:DescribeVolumes"], resources: ["*"] })); // describe calls cannot be limited to a resource
    role.addToPrincipalPolicy(new iam.PolicyStatement({
      sid: "AttachOwnVolume",
      actions: ["ec2:AttachVolume"],
      resources: [
        this.formatArn({ service: "ec2", resource: "volume", resourceName: data.volumeId }),
        this.formatArn({ service: "ec2", resource: "instance", resourceName: "*" }),
      ],
    }));
    role.addToPrincipalPolicy(new iam.PolicyStatement({ sid: "Logs", actions: ["logs:CreateLogStream", "logs:PutLogEvents"], resources: [`${logGroup.logGroupArn}:*`] }));
    role.addToPrincipalPolicy(new iam.PolicyStatement({ sid: "EcrLogin", actions: ["ecr:GetAuthorizationToken"], resources: ["*"] }));
    role.addToPrincipalPolicy(new iam.PolicyStatement({
      sid: "EcrPull",
      actions: ["ecr:BatchGetImage", "ecr:GetDownloadUrlForLayer", "ecr:BatchCheckLayerAvailability"],
      resources: [this.formatArn({ service: "ecr", resource: "repository", resourceName: "*" })],
    }));
    if (p.volumeKmsKeyArn) {
      role.addToPrincipalPolicy(new iam.PolicyStatement({ sid: "VolumeKey", actions: ["kms:CreateGrant", "kms:Decrypt", "kms:DescribeKey", "kms:GenerateDataKeyWithoutPlaintext"], resources: [p.volumeKmsKeyArn] }));
    }
    if (p.oidcClientSecretArn) {
      role.addToPrincipalPolicy(new iam.PolicyStatement({ sid: "OidcSecret", actions: ["secretsmanager:GetSecretValue"], resources: [p.oidcClientSecretArn] }));
    }

    const bootEnv = [
      `AWS_REGION=${this.region}`,
      `VOLUME_ID=${data.volumeId}`,
      `LOG_GROUP=${logGroup.logGroupName}`,
      `PUBLIC_URL=${p.publicUrl}`,
      `NEBULA_IMAGE=${image}`,
      `OIDC_ISSUER=${p.oidcIssuer ?? ""}`,
      `OIDC_CLIENT_ID=${p.oidcClientId ?? ""}`,
      `OIDC_SECRET_ARN=${p.oidcClientSecretArn ?? ""}`,
    ].join("\n");
    const userData = ec2.UserData.custom(
      ["#!/bin/bash", "mkdir -p /etc/nebula && (umask 077; cat > /etc/nebula/boot.env) <<'ENVFILE'", bootEnv, "ENVFILE", readFileSync(join(__dirname, "..", "assets", "boot.sh"), "utf8")].join("\n"),
    );

    const template = new ec2.LaunchTemplate(this, "Template", {
      machineImage: ec2.MachineImage.latestAmazonLinux2023({ cpuType: arch === "arm64" ? ec2.AmazonLinuxCpuType.ARM_64 : ec2.AmazonLinuxCpuType.X86_64 }),
      instanceType: new ec2.InstanceType(p.instanceType ?? "t3.small"),
      role,
      securityGroup: instanceSg,
      userData,
      requireImdsv2: true,
      blockDevices: [{ deviceName: "/dev/xvda", volume: ec2.BlockDeviceVolume.ebs(12, { volumeType: ec2.EbsDeviceVolumeType.GP3, encrypted: true, deleteOnTermination: true }) }],
    });
    // IMDSv2 only, one hop: containers on the instance cannot reach the metadata service.
    (template.node.defaultChild as ec2.CfnLaunchTemplate).addPropertyOverride("LaunchTemplateData.MetadataOptions.HttpPutResponseHopLimit", 1);

    // One instance, replaced old-first (the volume attaches to one instance).
    const asg = new autoscaling.AutoScalingGroup(this, "Asg", {
      vpc,
      vpcSubnets: { subnets: [ec2.Subnet.fromSubnetAttributes(this, "InstanceSubnet", { subnetId: p.instanceSubnetId, availabilityZone: p.availabilityZone })] },
      launchTemplate: template,
      minCapacity: 1,
      maxCapacity: 1,
      healthChecks: autoscaling.HealthChecks.withAdditionalChecks({ additionalTypes: [autoscaling.AdditionalHealthCheckType.ELB], gracePeriod: Duration.seconds(900) }),
      updatePolicy: autoscaling.UpdatePolicy.rollingUpdate({ minInstancesInService: 0, maxBatchSize: 1, pauseTime: Duration.minutes(10) }),
    });
    (asg.node.defaultChild as autoscaling.CfnAutoScalingGroup).targetGroupArns = [targetGroup.ref];
    asg.node.addDependency(listener);

    const dlmRole = new iam.Role(this, "SnapshotRole", { assumedBy: new iam.ServicePrincipal(`dlm.${Aws.URL_SUFFIX}`) });
    dlmRole.addToPrincipalPolicy(new iam.PolicyStatement({ actions: ["ec2:CreateSnapshot", "ec2:CreateSnapshots", "ec2:DeleteSnapshot", "ec2:DescribeVolumes", "ec2:DescribeSnapshots"], resources: ["*"] }));
    dlmRole.addToPrincipalPolicy(new iam.PolicyStatement({ actions: ["ec2:CreateTags"], resources: [`arn:${Aws.PARTITION}:ec2:*::snapshot/*`] }));
    new dlm.CfnLifecyclePolicy(this, "DailySnapshots", {
      description: `Daily snapshots of the Nebula data volume of ${this.stackName}`,
      state: "ENABLED",
      executionRoleArn: dlmRole.roleArn,
      policyDetails: {
        resourceTypes: ["VOLUME"],
        targetTags: [{ key: "nebula-backup", value: this.stackName }],
        schedules: [{ name: "daily", copyTags: true, createRule: { interval: 24, intervalUnit: "HOURS", times: ["03:00"] }, retainRule: { count: p.backupRetentionDays ?? 14 } }],
      },
    });

    new CfnOutput(this, "LoadBalancerDnsName", { value: alb.attrDnsName, description: "Point the DNS name of publicUrl at this" });
    new CfnOutput(this, "DataVolumeId", { value: data.volumeId, description: "Snapshot this before an update (iac/Makefile does)" });
    new CfnOutput(this, "LogGroupName", { value: logGroup.logGroupName, description: "The one-time setup token of a first start is printed here" });
    new CfnOutput(this, "RunningVersion", { value: p.nebulaVersion });
  }
}
