# AWS source checks

Run on December 3, 2026, from `HANDOFF.md` section 4. All figures below are measured
unless a line says "inferred" or "not checked". Raw output is in `findings/raw/`, which
is not committed.

- AWS CLI 2.34.15. Every `aws` command carried `--profile P --region us-east-1 --output json`.
- The profile is a sandbox role with write access, not a read-only one (stated by the
  user). Only read calls were made. `aws/iam-policy-source-checks.json` was not in use,
  so it remains untested, including its guessed SSM resource ARN.
- Counting scripts are in `scripts/`; `scripts/README.md` gives their arguments.

## 1. Who am I

`aws sts get-caller-identity`

Succeeded. The identity is an assumed role in the `aws` partition. This shows the profile
has working credentials. It says nothing about what they may do.

## 2. IAM Service Reference

`curl --fail https://servicereference.us-east-1.amazonaws.com/`, then each of the 472
files the index links. No credentials. Counted by `service_reference_stats.py`.

| Measure | Live, December 3 | Community copies in the doc |
| --- | --- | --- |
| Services | 472 | 465 |
| Actions | 23,704 | 23,222 |
| Resource types | 2,492 (2,505 ARN formats) | 2,441 |
| Services with no resource type | 76 | 74 |
| Services with an operation-to-action mapping | 364 | not counted |
| Operations in those mappings | 20,196; 19,387 name at least one action | not counted |

Classification of actions:

- Every action has `Annotations.Properties` with four access-level flags: `IsList`,
  `IsPermissionManagement`, `IsTaggingOnly`, `IsWrite`. None lacks them.
- 6,323 actions have all four false. Inferred: these are the Read actions, since the
  files have no `IsRead` flag.
- 4,611 actions have no `IsDataPlane` flag; 19,093 do.

Surprising:

- The live reference is ahead of the community copies by 7 services and 51 resource
  types, although the iam-data copy is dated December 2. Which services differ was not
  checked: the copies are not on this machine.
- 108 services have no `Operations` list, so the operation-to-action mapping covers 364
  of 472.
- 809 operations list no authorized action.

## 3. SSM global-infrastructure parameters

`aws ssm get-parameters-by-path --path /aws/service/global-infrastructure/services`
`aws ssm get-parameters-by-path --path /aws/service/global-infrastructure/regions`
`aws ssm get-parameters-by-path --path /aws/service/global-infrastructure/services --recursive`

The second and third are extensions of the handoff's sketch, approved in the plan.

- 408 services, 404 of them with at least one Region.
- 39 Regions: 34 in `aws`, 2 in `aws-cn`, 2 in `aws-us-gov`, 1 in `aws-eusc`.
- 9,418 (service, Region) cells. The recursive listing returned 27,666 parameters; it
  also carries an endpoint for 8,657 cells and protocols for 8,534.

Surprising:

- The service names are not SDK names. 53 of the 408 match no botocore 1.44.18 service
  directory and no endpoint prefix: `aurora`, `fargate`, `vpc`, `eventbridge`,
  `fsx-lustre` and others. They read as product names.

## 4. Capabilities by Region

`aws s3 cp s3://<access point alias>/public/index.json`, then `public/v1/manifest.json`
and `public/v1/json/{regions,products,apis,cfn_resources}.json`. The alias is the one in
`HANDOFF.md` section 4. The datasets were last updated at 00:02 UTC on December 3, 2026.
Compared by `region_sources_compare.py` against check 3 and the endpoint table in the
botocore 1.44.18 wheel (sha256 `300bc450…e95076`).

What it holds:

- 37 Regions: 34 in `aws`, 2 in `aws-us-gov`, 1 in `aws-eusc`.
- 1,145 products counting child products: 157 services and 988 features. Statuses are
  Available, Planning, Planned and Not Expanding, with launch quarters on some.
- 435 SDK services and 19,881 operations, each operation with a status per Region.
  11,581 operation cells are Unavailable.
- 335 CloudFormation namespaces and 2,204 types, each type with a status per Region.
  28,408 type cells are Unavailable.

Against the other two sources:

| Measure | Capabilities | SSM | Endpoint table |
| --- | --- | --- | --- |
| Regions | 37 | 39 | 46 across 8 partitions |
| China Regions | no | yes | yes |
| ISO partitions | no | no | yes |
| Services | 435 SDK services | 408 | 305 in `aws` |
| Finest grain | operation, CloudFormation type | service | service |
| Names equal a botocore `serviceId` | 435 of 435 | no such field; 53 names match nothing | keyed by endpoint prefix |

- 360 of the 435 SDK services are also named in SSM, 294 have Regions in the endpoint
  table, and 60 are in neither.
- For the shared services, in the 37 Regions all three cover:
  - against SSM: 7,809 cells agree, 274 are in Capabilities only, 411 in SSM only;
  - against the endpoint table: 6,720 agree, 175 are in Capabilities only, 403 in the
    table only.
  Which source is right where they disagree was not checked.
- In 295 of its 9,456 service cells, the service is present but some operations are not.
  Neither other source can say that.

Verdict (inferred from the counts above): Capabilities adds to the SSM parameters and
the endpoint table. It adds 60 SDK services, names that join to the API models without
a mapping, and availability per operation and per CloudFormation type. It does not
replace them: it has no China Region and no ISO partition. The candidate stays in the
source map.

Surprising:

- The manifest's `record_count` values (products 54,095; apis 470,415; cfn_resources
  143,986) match no count taken from the JSON files (42,365 product cells, 466,427
  operation cells, 81,548 type cells). Not explained; the CSV and Parquet files were not
  read.

## 5. Resource Explorer supported types

`aws resource-explorer-2 list-supported-resource-types`

- 701 types in 185 services. Counted by `resource_explorer_match.py` against the check 2
  files.
- 541 equal an IAM resource name under the same service prefix, ignoring case.
- 662 equal the literal segments of an IAM ARN format. Either way: 672.
- 29 match neither: nine Kubernetes kinds under `eks`, six `dms` types, most of them
  abbreviated (`rep`, `task`, `cert`), six database objects under `rds`, four `cognito-idp` types,
  `lambda:function/version`, `lambda:layer/version`, `greengrass:components:versions`
  and `route53:domain`.

The call succeeded. Whether Resource Explorer is turned on in the account was not
checked, because the call that would show it is not in section 4. So the handoff's
question, whether the call needs it turned on, is still open.

Surprising:

- The type names follow the ARN path, not the IAM resource name. Matching by ARN shape
  finds 121 more types than matching by name.

## 6. CloudFormation registry

`aws cloudformation list-types --visibility PUBLIC --type RESOURCE --filters Category=AWS_TYPES`,
then the same call with `--provisioning-type` set to each of its three values.
`DescribeType` was not called. Counted by `cfn_registry_stats.py`. us-east-1 only.

| Measure | Count |
| --- | --- |
| Distinct types | 2,176 in 330 namespaces |
| `FULLY_MUTABLE` | 1,651 |
| `IMMUTABLE` | 183 |
| `NON_PROVISIONABLE` | 342 |
| Schema mirror, pinned November 24 | 1,830 |
| CDK database, version 0.1.239 | 1,975 |

- `FULLY_MUTABLE` plus `IMMUTABLE` is 1,834, four more than the mirror. Inferred, from
  memory of the Cloud Control documentation and not re-read: those two provisioning
  types are the ones Cloud Control serves, which would explain why the mirror sits at
  that number.
- The registry lists 201 more types than the CDK database. Which ones was not checked:
  the database is not on this machine.
- Against Capabilities' types marked Available in us-east-1 (2,173): 2,172 are in both,
  4 are in the registry only and 1 is in Capabilities only.

Surprising:

- `list-types` returned 2,177 rows. `AWS::Logs::LogStream` appears twice, both
  `IMMUTABLE`, last updated in January 2023 and November 2026.
- One type in the `AWS_TYPES` category is not under `AWS::`: `Alexa::ASK::Skill`.
