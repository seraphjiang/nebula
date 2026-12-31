import { App } from "aws-cdk-lib";
import { Match, Template } from "aws-cdk-lib/assertions";
import { NebulaStack, NebulaProps } from "../lib/nebula-stack";

const base: NebulaProps = {
  env: { account: "123456789012", region: "us-east-1" },
  nebulaVersion: "0.1.0",
  imageRepository: "registry.example.com/nebula",
  vpcId: "vpc-0123456789abcdef0",
  publicSubnetIds: ["subnet-0123456789abcdef0", "subnet-0fedcba9876543210"],
  instanceSubnetId: "subnet-0aaaaaaaaaaaaaaa1",
  availabilityZone: "us-east-1a",
  allowedCidr: "203.0.113.0/24",
  certificateArn: "arn:aws:acm:us-east-1:123456789012:certificate/00000000-0000-0000-0000-000000000000",
  publicUrl: "https://nebula.example.com",
};
const synth = (over: Partial<NebulaProps> = {}) => Template.fromStack(new NebulaStack(new App(), "nebula", { ...base, ...over }));

test("the data volume is encrypted and a snapshot is taken when it is deleted or replaced", () => {
  const t = synth();
  t.hasResource("AWS::EC2::Volume", { Properties: { Encrypted: true, VolumeType: "gp3" }, DeletionPolicy: "Snapshot", UpdateReplacePolicy: "Snapshot" });
});

test("one instance, replaced old first, IMDSv2 required with one hop", () => {
  const t = synth();
  t.hasResource("AWS::AutoScaling::AutoScalingGroup", {
    Properties: { MinSize: "1", MaxSize: "1" },
    UpdatePolicy: { AutoScalingRollingUpdate: Match.objectLike({ MinInstancesInService: 0, MaxBatchSize: 1 }) },
  });
  t.hasResourceProperties("AWS::EC2::LaunchTemplate", {
    LaunchTemplateData: Match.objectLike({ MetadataOptions: Match.objectLike({ HttpTokens: "required", HttpPutResponseHopLimit: 1 }) }),
  });
});

test("the version is the image tag, and a digest pins the image", () => {
  const plain = JSON.stringify(synth().toJSON());
  expect(plain).toContain("registry.example.com/nebula:0.1.0");
  const digest = "sha256:" + "a".repeat(64);
  expect(JSON.stringify(synth({ imageDigest: digest }).toJSON())).toContain("registry.example.com/nebula@" + digest);
  expect(JSON.stringify(synth({ nebulaVersion: "0.2.0" }).toJSON())).toContain("registry.example.com/nebula:0.2.0");
});

test("a new version changes the user data, so the instance is rolled", () => {
  const a = synth().findResources("AWS::EC2::LaunchTemplate");
  const b = synth({ nebulaVersion: "0.2.0" }).findResources("AWS::EC2::LaunchTemplate");
  expect(JSON.stringify(a)).not.toEqual(JSON.stringify(b));
});

test("only the allowed CIDR reaches the load balancer, no SSH, nothing open on 0.0.0.0/0 for ingress", () => {
  const t = synth();
  for (const sg of Object.values(t.findResources("AWS::EC2::SecurityGroup"))) {
    for (const r of (sg.Properties.SecurityGroupIngress ?? []) as Array<{ CidrIp?: string; FromPort?: number }>) {
      expect(r.CidrIp).not.toEqual("0.0.0.0/0");
      expect(r.FromPort).not.toEqual(22);
    }
  }
  t.hasResourceProperties("AWS::EC2::SecurityGroup", { SecurityGroupIngress: [Match.objectLike({ CidrIp: "203.0.113.0/24", FromPort: 443, ToPort: 443 })] });
});

test("TLS terminates at the load balancer with a modern policy, and the health check is /healthz", () => {
  const t = synth();
  t.hasResourceProperties("AWS::ElasticLoadBalancingV2::Listener", { Port: 443, Protocol: "HTTPS", SslPolicy: "ELBSecurityPolicy-TLS13-1-2-2021-06" });
  t.hasResourceProperties("AWS::ElasticLoadBalancingV2::TargetGroup", { HealthCheckPath: "/healthz", Port: 8210 });
});

test("no IAM statement allows a wildcard action", () => {
  const t = synth();
  for (const pol of Object.values(t.findResources("AWS::IAM::Policy"))) {
    for (const st of pol.Properties.PolicyDocument.Statement as Array<{ Action: string | string[] }>) {
      for (const a of ([] as string[]).concat(st.Action)) expect(a).not.toMatch(/\*/);
    }
  }
});

test("daily snapshots of the tagged volume", () => {
  synth().hasResourceProperties("AWS::DLM::LifecyclePolicy", { State: "ENABLED", PolicyDetails: Match.objectLike({ ResourceTypes: ["VOLUME"] }) });
});

test("bad input is refused", () => {
  expect(() => synth({ nebulaVersion: "latest" })).toThrow(/nebulaVersion/);
  expect(() => synth({ publicSubnetIds: ["subnet-0123456789abcdef0"] })).toThrow(/two subnets/);
  expect(() => synth({ allowedCidr: "everyone" })).toThrow(/allowedCidr/);
  expect(() => synth({ publicUrl: "http://nebula.example.com" })).toThrow(/publicUrl/);
});
