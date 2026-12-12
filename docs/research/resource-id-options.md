# One ResourceId format: options and recommendation

Written December 3, 2026. Status: **decided by the user the same day**, as listed under
"Decisions" below. The sections after it are the research as written before the
decisions, so they still say "my proposal".

## Decisions

The user answered twelve questions on December 3, 2026. Quoted words are the user's.

| # | Question | Decision |
| --- | --- | --- |
| 1 | Form of ResourceId | One string: the provider's ID where one exists, else a derived ID behind a reserved prefix. One new column, `ParentResourceId`. The grammar stays a candidate |
| 2 | Key of a child | The CloudFormation primary identifier fields that are not the parent, with a hint where the API does not return them, checked against the inputs of AWS's delete call |
| 3 | Lambda permission | One record per function, holding the whole policy |
| 4 | Two types that are one resource | One scan and one type per pair, named after the list call's noun: `AWS::EC2::SecurityGroupRule`, `AWS::EC2::TransitGatewayMulticastGroup` |
| 5 | Identifier changes | Add the change type `Moved` now, and a field for the provider's unique ID apart from the creation time. On December 4, 2026 the user split it: `Renamed` when account, Region and parent are the same, `Moved` when any differs |
| 6 | Reused name | "Treat it as a new resource." All four detection rules: prefer the unique ID, flag an unstable creation time, state what cannot be detected, a child follows its parent |
| 7 | Resources the account does not own | Restrict the three catalogue calls to the account's own; keep the other unowned items a list call returns, "and mark them as service-provider-managed" |
| 8 | Account-level settings with no ARN | A child of the account, keyed by Region. The account's own ResourceId is not defined yet |
| 9 | `lambda:GetFunction` | "The time-limited download link isn't sensitive. Just don't save it and continue using GetFunction to retrieve the tags" |
| 10 | Test fixtures | "Create any resources, temporarily, that do not have a fixed monthly charge (like global accelerator, or quick)" |
| 11 | A parent in a service outside the scan | A known gap until that service is in scope |

Question 6 was asked twice: the first answer was the quoted sentence, the second chose
the four rules.

Open after these decisions, each my reading or my proposal:

- Decision 7 names one mark. An unowned item can also belong to another customer's
  account, such as a shared snapshot. That is not managed by the service provider, so
  it needs a second value or its own mark.
- Decision 8 needs a ResourceId for the account itself.
- Decision 5 leaves open how the store keeps the old ResourceId after a move.
- The grammar of the derived ID.

On that day the user decided that a part with a call of its own is recorded as its own
resource, identified by a structured value: parent ResourceId, type, key. That left two
shapes of ResourceId, a string for a resource with an ARN and an object for a child. The
user asked for one format that also fits other cloud providers, with extra table columns
considered as an alternative.

Facts below carry a link and were read on the web that day by two research passes.
"Inferred" and "not tested" are marked.

## Recommendation

Keep `ResourceId` as **one string** for every resource.

- Where the provider issues a fully qualified ID, the string is that ID, unchanged.
- Where it does not, the string is a **derived ID**: a fixed text encoding of the
  structured value (parent, type, key), starting with a reserved prefix so it cannot be
  taken for a provider ID.
- Add **one column**, `ParentResourceId`, so nobody has to parse the string to find the
  parent.

The reason: every consumer of the inventory then handles one kind of value, the
provider's own IDs stay untouched, and the same rule covers the cases other providers
have.

## What the doc requires of a ResourceId

Read from `architecture-snapshot.md`, the copy of revision 253.

- It is a string everywhere it appears: the plugin record, the `Resource` table with a
  unique index on `(ServiceProviderName, ResourceId)`, `Relationship.TargetResourceId`,
  `Change.ResourceId`, `BilledResource.ResourceId`, the four stable views, JSON output,
  and the commands `disco resource show <ResourceId>`, `relationship list` and `diagram`.
- It joins to billing data. The column names follow FOCUS, the billing data standard.
- A relationship is found by matching a property value against a ResourceId.
- An integer `ResourceKey` already exists for joins inside the database.

FOCUS defines `ResourceId` as "an identifier assigned to a resource by the service
provider". It must be unique within the provider and should be fully qualified
([FOCUS 1.4](https://focus.finops.org/docs/specification/v1-4/columns/cost-and-usage/resource-id)).

## Other providers

| Provider | Native identifier | Things with no identifier of their own |
| --- | --- | --- |
| AWS | ARN; some types have none. AWS Config lists `arn` as not required and has types for things without one, such as `AWS::EC2::SubnetRouteTableAssociation` ([AWS Config](https://docs.aws.amazon.com/config/latest/APIReference/API_ConfigurationItem.html)) | Routes, associations, policies (measured in the generator spike) |
| Azure | One path string. A child's ID is the parent's ID plus type and name ([Microsoft](https://learn.microsoft.com/en-us/azure/azure-resource-manager/templates/child-resource-name-type)). An extension resource's ID starts with the ID of what it applies to ([Microsoft](https://learn.microsoft.com/en-us/azure/azure-resource-manager/management/extension-resource-types)) | Microsoft Entra users, groups and applications: an opaque `id` with no tenant or path in it ([Microsoft](https://learn.microsoft.com/en-us/graph/api/resources/directoryobject?view=graph-rest-1.0)) |
| Google Cloud | One path string, the full resource name; a child's name starts with its parent's ([Google](https://google.aip.dev/122), [Cloud Asset Inventory](https://docs.cloud.google.com/asset-inventory/docs/resource-name-format)) | An IAM allow policy: a field of the resource, not an asset ([Google](https://docs.cloud.google.com/asset-inventory/docs/reference/rest/v1/Asset)) |
| Oracle Cloud | One opaque string, the OCID ([Oracle](https://docs.oracle.com/en-us/iaas/Content/General/Concepts/identifiers.htm)) | Not researched |
| Kubernetes | Group, type, namespace and name; the cluster is not part of it ([Kubernetes](https://kubernetes.io/docs/concepts/overview/working-with-objects/names/)) | Every object, once a second cluster is scanned |

Facts that bear on stability, whatever the format:

- Azure: "When you move a resource, you change its resource ID"
  ([Microsoft](https://learn.microsoft.com/en-us/azure/azure-resource-manager/management/move-resource-group-and-subscription)).
  Its APIs can return different casing than was given
  ([Microsoft](https://learn.microsoft.com/en-us/azure/azure-resource-manager/management/frequently-asked-questions)).
- AWS: an IAM user deleted and recreated under the same name has the same ARN and a
  different unique ID ([AWS](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_identifiers.html)).
- Google Cloud: some services put the project ID in the name and others the project
  number ([Google](https://docs.cloud.google.com/asset-inventory/docs/resource-name-format)).

## How existing tools handle a thing with no native ID

| Tool | What it does | Source |
| --- | --- | --- |
| Steampipe | Invents an ARN-like string for a route: route table ARN, `:`, destination | [code](https://raw.githubusercontent.com/turbot/steampipe-plugin-aws/main/aws/table_aws_vpc_route.go) |
| Cartography | Joins route table ID and destination with a pipe character | [code](https://raw.githubusercontent.com/cartography-cncf/cartography/master/cartography/intel/aws/ec2/route_tables.py) |
| Terraform | Per-type import strings with ad hoc separators, such as `_` for a route. Version 1.12 added a structured identity with named fields beside them | [HashiCorp](https://developer.hashicorp.com/terraform/plugin/framework/resources/identity) |
| AWS Cloud Control | Type name plus the primary identifier; several properties are joined with a pipe character, or given as JSON | [AWS](https://docs.aws.amazon.com/cloudcontrolapi/latest/userguide/resource-identifier.html) |
| CloudQuery | Keys a bucket policy by the bucket's ARN. It dropped per-table composite keys for one surrogate ID, because guessed keys caused "duplicated data" and each fix needed a major version | [CloudQuery](https://www.cloudquery.io/blog/announcing-cq-id-by-default) |
| Google Cloud Asset Inventory | Folds the IAM policy into the resource's record | [Google](https://docs.cloud.google.com/asset-inventory/docs/reference/rest/v1/Asset) |

Tools that hand one identifier across tool boundaries use one string: Azure Resource
Graph `id` ([Microsoft](https://learn.microsoft.com/azure/governance/resource-graph/concepts/explore-resources)),
Google `name`, the AWS Security Finding Format `Id`
([AWS](https://docs.aws.amazon.com/securityhub/1.0/APIReference/API_Resource.html)),
Prowler `RESOURCE_UID` ([Prowler](https://docs.prowler.com/user-guide/cli/tutorials/reporting)),
Cartography `id`. Several keep type, account and region in columns beside it.

## The options

| | Option | One shape for every consumer | Provider IDs untouched, billing join works | Cannot pass for a provider ID | Parent and key recoverable | Fits other providers | Change to the doc |
| --- | --- | --- | --- | --- | --- | --- | --- |
| A | One string: provider ID, else a derived string with a reserved prefix. Plus a `ParentResourceId` column | Yes | Yes | Yes | Yes | Yes | Small |
| B | One structured value everywhere (an object, stored as JSON) | Yes | Join needs a field pulled out | Yes | Yes | Yes | Large: every place it appears |
| C | Columns only: `ResourceId` empty for a child; parent, type and key columns identify it | No: two cases | Yes | Yes | Yes | Yes | Medium |
| D | A hash as the universal ID; provider ID in another column | Yes | Join moves to the other column | Yes | No: opaque | Yes | Large |
| E | Re-encode every ID into a grammar of our own | Yes | No: every ID is changed | Yes | Yes | Yes | Large |
| F | An ARN-like string for children (Steampipe's way) | Yes | Yes | No | Only with per-type rules | AWS only | None |
| G | Fold the child into its parent's record | n/a | Yes | n/a | n/a | Yes | None. Ruled out by "do not mutate" |

Why not each alternative:

- **B, structured everywhere.** It is the cleanest model, and option A keeps it as the
  model. As the stored and displayed value it costs the most: a JSON object as a command
  argument, in a CSV cell, in a unique index and as a relationship target, and the
  billing join no longer works on the column itself.
- **C, columns only.** It keeps `ResourceId` pure. But every command, export and change
  record must then name a resource by one field or by three. That is the two-shape
  problem, moved into columns. CloudQuery's move away from composite keys is the
  documented warning.
- **D, a hash.** Nobody can type it or rebuild it from a parent's ARN, and the database
  already has `ResourceKey` for internal joins.
- **E.** It changes every provider's ID, which breaks the billing join and the matching
  of relationship targets against property values.
- **F.** It produces strings that follow ARN grammar and are not ARNs.

## Option A in detail

**The model** is the structured value. An identity is one of:

1. a provider-issued, fully qualified ID; or
2. a parent ResourceId, a ResourceType and a key (zero or more named fields).

**The encoding** of case 2 is one string, built and parsed by a single pair of functions
that the core and every plugin share. Candidate grammar, open to change:

```
sub:<ResourceType>[;<field>=<value>...]@<ParentResourceId>
```

- The parent comes last and is copied unchanged. Decoding splits at the first `@`.
- Type, field names and values are percent-encoded for `%`, `;`, `=` and `@` only.
- Key fields keep the order of the type's primary identifier.
- The parent may itself be a derived ID, so nesting works.
- No provider ID starts with `sub:`: ARNs start with `arn:`, Azure IDs with `/`, Google
  names with `//`, OCIDs with `ocid1.`. The plugin contract would reserve the prefix.

Examples with made-up values:

```
sub:AWS::S3::BucketPolicy@arn:aws:s3:::example-bucket
sub:AWS::EC2::TransitGatewayRoute;DestinationCidrBlock=10.0.0.0/16@arn:aws:ec2:us-east-1:111122223333:transit-gateway-route-table/tgw-rtb-EXAMPLE
```

**Columns.** `Resource` gains `ParentResourceId TEXT`, required for a derived ID. The key
needs no column: its fields are already in the record's properties, and `ResourceType`
is already a column. The plugin record gains the same field.

**Other providers** (inferred from the research; nothing was run):

| Provider | Provider-issued ID | Where a derived ID would be used |
| --- | --- | --- |
| AWS | ARN | The 23 child types found in the spike |
| Azure | Resource Manager ID, after the case rule the doc already has | Entra objects, as children of their tenant |
| Google Cloud | Full resource name | An IAM allow policy, if recorded apart from its resource |
| Oracle Cloud | OCID | None known |
| Kubernetes | none | Each object, as a child of its cluster's ResourceId, keyed by namespace and name |

**Costs:**

- A derived ID is not "assigned by the service provider", so for those rows the column
  departs from the FOCUS definition. Inferred to be harmless: such things are not billed
  on their own, and the prefix stops a false match in a billing join.
- One more column and one more field on the plugin record.
- A key rule can be wrong, as CloudQuery found. A changed key rule changes the
  ResourceId of every resource of that type. The doc's `Rebaselined` change type would
  have to cover that, so it is not reported as deletions and creations.

**Runner-up**, if `ResourceId` must hold only provider-issued values: leave it empty for
a child and add a second, always-present identifier column that every command and view
uses as the key. It is option A with the string moved to a new column. It is purer, and
`ResourceId` stops being the key everywhere in the doc.

## Checked on the spike's saved run (measured)

`poc/generator-spike/resource_id.py` holds the candidate encode and decode functions.
Run as `python3 -I poc/generator-spike/resource_id.py findings/raw/spike/run5`:

- 6 hostile inputs survive encode then decode, among them a value containing `@`, `;`,
  `=` and `%`, a parent containing `#` and `@`, and a derived parent. 8 malformed strings
  are refused.
- The 3 children collected in the sandbox (a bucket policy, a Lambda permission, a
  Lambda URL) encode and decode back to the saved structure.
- None of the 212 provider-issued IDs in the run starts with `sub:`.
- The only types that share a ResourceId are the two security group rule types, which
  the generator already flags.
- 35 records have no ResourceId at all: 30 RDS engine versions, 2 account-level
  settings, and 3 empty answers that the generator wrongly takes for subnet CIDR
  reservations. These are known misses of the generator, not of the format.

## The four items the format does not solve

Researched December 3, 2026. Each proposal is **my proposal, not decided**. "Measured"
means read from the spike's saved plans, the CloudFormation schemas, the AWS API models
or the saved sandbox runs. Nothing new was called in AWS.

### 1. Two CloudFormation types that are one AWS resource

Measured:

- Among the 190 types, the generator finds two pairs that use the same list call and
  the same identifier: `AWS::EC2::SecurityGroupIngress` with `SecurityGroupEgress`, and
  `AWS::EC2::TransitGatewayMulticastGroupMember` with `TransitGatewayMulticastGroupSource`.
- In each pair the listed item has a field that says which type it is: `IsEgress` for a
  rule, `GroupMember` and `GroupSource` for a multicast group entry.
- In the sandbox our one list call returned 12 rules, 4 with `IsEgress` false and 8 with
  it true. Cloud Control returned 4 for the ingress type and 8 for the egress type. So
  AWS's own CloudFormation layer splits the rules the same way (the split by direction
  is inferred from the matching counts).

- Only CloudFormation splits them. The EC2 API has one list call and one ARN for a
  rule, and the IAM Service Reference has one resource, `security-group-rule`. Neither
  rule schema mentions `IsEgress`. Both multicast schemas hold both `GroupMember` and
  `GroupSource` (measured).

Proposal, revised the same day after the user asked why two scanners and a hint were
needed: **one scan and one ResourceType per pair, with no hint.** The property already
says which kind each item is, so the record needs no second type to say it.

- Rule in the generator: types that share a list call and an identifier are one
  resource. It makes one plan for them. The generator already detects this case.
- The merged type needs a name, and that is the open decision. Candidate: the list
  call's noun, giving `AWS::EC2::SecurityGroupRule` and
  `AWS::EC2::TransitGatewayMulticastGroup`. The first matches the Service Reference
  resource name; nothing confirms the second. Neither is a CloudFormation type name.
- Cost: `--resource-type AWS::EC2::SecurityGroupIngress` finds nothing, so a user
  filters on the property. The Cloud Control cross-check has to add the two types'
  counts.

Withdrawn: my first proposal, a hint kind `where` with one hint per type. It kept both
type names, ran the same list call once per type (the spike's runner shares no calls),
and would have recorded a multicast entry that is both member and source twice.

Azure and Google Cloud put the type inside the identifier (sourced above), so this case
is not expected there (inferred).

### 2. The 8 children with no key, and the Lambda permission

Measured, for each of the 8, from the CloudFormation schema and the API model:

| Child type | Why the generator fails | What fixes it | Hint |
| --- | --- | --- | --- |
| `EC2::FcaPolicyAssociation` | Its list call takes no parent | The item names its parent in `FcaPolicyId` and has its own `FcaPolicyAssociationId` | none: rule change |
| `EC2::SecurityGroupVpcAssociation` | Its list call takes no parent | The item names its parent in `GroupId`; the key is `VpcId` | none: rule change |
| `EC2::SqlHaStandbyDetectedInstance` | Its list call takes no parent | The item names its parent in `InstanceId`; one per instance | none: rule change |
| `EC2::TransitGatewayMulticastDomainAssociation` | Key part `SubnetId` is one level down, at `Subnet.SubnetId` | Look one level down for a key part | none: rule change |
| `Lambda::EventInvokeConfig` | Key part `Qualifier` is not returned; it is inside `FunctionArn` | Key is `FunctionArn` | 1 |
| `EC2::ClientVpnAuthorizationRule` | CloudFormation's identifier `Id` is not returned by the API | Key is `DestinationCidr` and `GroupId` | 1 |
| `EC2::ClientVpnRoute` | CloudFormation's identifier `Id` is not returned by the API | Key is `DestinationCidr` and `TargetSubnet` | 1 |
| `Lambda::LayerVersionPermission` | Its parent, the layer version, has a miss of its own: nothing supplies `LayerName` | Fix the parent first; then one policy per layer version | none of its own |

The keys for the two Client VPN types are taken from what AWS's own delete call asks
for: `RevokeClientVpnIngress` takes the endpoint, `TargetNetworkCidr` and
`AccessGroupId` or `RevokeAllGroups`; `DeleteClientVpnRoute` takes the endpoint,
`DestinationCidrBlock` and `TargetVpcSubnetId`.

Proposals:

- Two rule changes in the generator: when a child's list call takes no parent, take the
  parent from the item field that holds the parent's identifier; and look one level down
  for a key part.
- Three key hints, as in the table.
- A second opinion on every child key: compare it with the inputs of the delete call
  named in the type's CloudFormation delete handler. Measured on the 13 keyed children:
  11 agree. Two delete calls accept an alternative our key lacks:
  `DeleteLocalGatewayRoute` accepts `DestinationPrefixListId` in place of
  `DestinationCidrBlock`, and `DisableTransitGatewayRouteTablePropagation` accepts
  `TransitGatewayRouteTableAnnouncementId` in place of `TransitGatewayAttachmentId`.
  So those two keys are probably incomplete (inferred, not tested).

None of the 8 was collected in the sandbox. Testing them needs fixtures that cost money
(a Client VPN endpoint, a transit gateway).

**Lambda permission: whole policy or one statement.** Facts:

- `GetPolicy` returns one policy document per function, as a JSON string, with a
  `RevisionId` (measured in the sandbox).
- CloudFormation's `AWS::Lambda::Permission` is one statement. AWS's delete call,
  `RemovePermission`, requires `FunctionName` and `StatementId` (measured from the API
  model). The statement ID must be unique within the policy
  ([AWS](https://docs.aws.amazon.com/lambda/latest/api/API_AddPermission.html)).
- Cloud Control refused to list the type without more input, so it gave no count.

| | One record per function, holding the whole policy | One record per statement |
| --- | --- | --- |
| Identity | Parent and type, no key | Parent, type and `Sid` |
| Matches what the read call returns | Yes | No: the tool parses the string and splits it |
| Matches what CloudFormation calls a Permission | No: the record holds every permission of the function | Yes |
| `Version`, `Id` and `RevisionId` of the policy | Kept once | Dropped, or repeated on every statement |
| Same rule as the bucket policy and the key policy | Yes | No |
| Extra mechanism | None | A hint kind for items inside a JSON string, for 2 types |

Proposal: the whole policy, one record per function. It is the only form that neither
drops nor repeats anything the call returned. The cost is that the count of
`AWS::Lambda::Permission` records is the number of functions with a policy, not the
number of permissions. If the type name must mean what CloudFormation means, choose one
record per statement.

### 3. A resource whose identifier changes (moved or renamed)

Sourced:

- Azure: moving a resource changes its ID (linked above). Azure Resource Graph's change
  records have three types, Create, Update and Delete; no move type is documented
  ([Microsoft](https://learn.microsoft.com/en-us/rest/api/azureresourcegraph/resourcegraph/resource-changes/resource-changes?view=rest-azureresourcegraph-resourcegraph-2022-10-01)).
  I searched for an Azure identifier that survives a move and found none documented.
  That is not proof that none exists. Whether a virtual machine's `vmId` survives a
  move is not settled by the pages found.
- AWS has the same case. Renaming an IAM user changes its ARN and keeps its unique ID
  ([AWS](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_users_rename.html)). An RDS
  instance can be renamed
  ([AWS](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/USER_RenameInstance.html)),
  and its `DbiResourceId` is described as "Region-unique, immutable"
  ([AWS](https://docs.aws.amazon.com/AmazonRDS/latest/APIReference/API_DBInstance.html)).
  That the instance's ARN changes on rename is inferred from the name being in the ARN.
- Google Cloud returns a numeric `id` apart from the name; Kubernetes has
  `metadata.uid` (linked above).

Measured: at least 10 of the 167 planned types return a unique ID apart from a
name-based ARN: the IAM role, user, group, managed policy, instance profile and server
certificate, and the RDS instance, cluster, global cluster and shard group. Found by
reading field names, so the list may be short.

Proposal:

- The plugin record carries the provider's unique ID in a field of its own, apart from
  the creation time. Today `Incarnation` is "creation time or provider unique ID" in one
  string, and the core cannot tell which it holds.
- A new change type, `Moved`. In one scan, a resource that is gone and a resource that
  is new, with the same service provider, the same ResourceType and the same unique ID,
  are one resource whose ResourceId changed. The core writes one `Moved` change with the
  old and the new ResourceId in place of a `Deleted` and a `Created`. A lookup by the
  old ResourceId answers with the new one. How the store keeps the old ID is open.
- Without a unique ID, the tool reports `Deleted` and `Created`. It does not guess from
  the name or the content: a wrong guess would hide a real deletion.
- For Azure, which types have a property that survives a move has to be tested in an
  Azure subscription when that plugin is written. Until then an Azure move shows as
  `Deleted` and `Created`, which is true and noisy.

Finding the unique ID by generation is not tested. Two name rules might cover the 10
(`<noun>Id` beside a member named `Arn`, and `...ResourceId`). If each needs a hint
instead, that is up to 10 more hints.

### 4. A reused name gives the same identifier

The doc's change rule 4 (`Replaced`) covers this only when the record has a creation
time or a unique ID.

Measured:

- 54 of the 167 planned types have a creation time the generator found. None of the 23
  child types has one.
- By a rough test (is the CloudFormation primary identifier chosen by the user), 31 of
  the 144 planned types that are not children have a name that can be reused. 14 of
  those have a creation time and 17 do not. 3 of the 17 return a unique ID (the IAM
  server certificate, the RDS global cluster and shard group). That leaves about 14
  types where a resource deleted and created again under the same name between two
  scans looks `Modified`, or unchanged. Among them: the Lambda function and the RDS
  parameter, option and subnet groups.
- The other 113 have an identifier AWS generates, such as a VPC ID. That AWS never
  issues the same one twice is assumed, not checked.

Sourced: the S3 bucket's `CreationDate`, which the generator picked, can change when
the bucket is changed, for example when its policy is edited
([AWS](https://docs.aws.amazon.com/AmazonS3/latest/API/API_Bucket.html)). Rule 4 would
then report a bucket as `Replaced` when only its policy changed. Reproduced on December 4, 2026: asked from us-west-2, a
us-east-1 bucket's `CreationDate` moved to the second its first policy was added; asked
from us-east-1 it did not move. See the fifth pass in `findings/generator-spike.md`.

Proposal:

- Prefer the unique ID over the creation time where a type has both.
- A hint that says a type's creation time is not stable: 1 hint, for the S3 bucket. The
  bucket then has no incarnation.
- Where a type has neither, the tool cannot detect a replacement, and says so: the
  generated plugin lists, per type, whether replacement can be detected.
- A child follows its parent: when a parent is `Replaced`, every child whose derived ID
  names that parent is `Replaced` too. A derived ID holds only the parent's ResourceId,
  which is the same before and after the replacement.

### Effect on the hint limit

The user removed this limit on December 4, 2026: a hint is used only when required, and
the kinds expected are listed in the architecture doc. The figures below were worked
out against the old limit and are kept as a record.

The limit was 25 hints per 100 types. At the time: 33 hints for 190 types, 17.4 per 100.

| Added by | Hints |
| --- | --- |
| Item 1 | 0 |
| Item 2, child keys | 3 |
| Item 4, unstable creation time | 1 |
| Total | 37, or 19.5 per 100 |
| Item 3, if every unique ID needs a hint | up to 10 more: 47, or 24.7 per 100, just under the limit |

## Not tested

- Any provider other than AWS.
- A billing export, to confirm that no child type appears in one.
- Of the proposals in "The four items the format does not solve", which the spike's
  fourth to sixth passes implemented and ran (`findings/generator-spike.md`): `Moved`
  against a real provider, and how the store keeps the old ResourceId after a rename or
  a move. On December 4, 2026 the user split the change type `Moved` into `Renamed`
  (same account, Region and parent) and `Moved` (any of the three differs).
