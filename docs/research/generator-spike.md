# Generator spike

Run on December 3, 2026 for the six first-milestone services: IAM, EC2 and VPC, S3, RDS,
Lambda and KMS. The spike asks whether collectors for these services can be generated
with no hand-written collector, and what each "Unproven" row of the doc's generation
table needs.

There were two passes in the sandbox. The second applied two decisions the user made
after the first: a type with no ARN is a part of its parent, and operations whose output
the API model marks sensitive are called during the PoC. After the second pass the user
decided what a part is, and a third pass ran the resulting child plans. Live figures
below are from the second pass unless a line names the third; static figures are the
latest.

Every figure is measured unless a line says "inferred" or "not tested". Raw output is in
`findings/raw/spike/`, which is not committed.

**Verdict.** The method works, and the hint limit holds so far without being proven.
Of 190 types, 138 are planned with no miss, 32 are planned with a miss and 20 are parts
that are not recorded. That uses 33 hints (17.4 per 100 types; the limit is 25). 42
misses are open. If each took one hint the total would be 39 per 100, over the limit.
That is an upper bound: several misses wait on a decision, and one fix often cures
several.

**The limit is gone.** The user decided on December 4, 2026, after the seventh pass:
there is no limit on the number of hints. A hint is used only when required, meaning
that no general rule and no published provider metadata gives the fact, and the kinds
expected are listed in the architecture doc under "Expected hints". Every rate "per 100"
in this file was measured against the old limit of 25 and is kept as a record.

## How it was run

Code is in `poc/generator-spike/`. It is throwaway Python, by the user's decision; the
rules, hints and scores are what carry over.

| File | What it does |
| --- | --- |
| `generate.py` | Reads the CloudFormation schemas, the API model and the IAM Service Reference, and writes one collector plan per type. Calls nothing |
| `hints.json` | The reviewed exceptions, as data: 33 hints in the third pass, 45 in the fourth, 47 in the seventh, 45 in the eighth, 46 in the tenth, 47 in the eleventh, 48 in the twelfth, 47 in the fourteenth, 48 in the fifteenth and sixteenth, 50 in the seventeenth, 54 in the eighteenth, the same 54 in 24 kinds in the nineteenth, and in 23 kinds since the twentieth |
| `check_hints.py` | Removes each hint in turn and generates again; names any hint that changes no plan |
| `make_known_accounts.py` | Since the twentieth pass: reads `accounts.yaml` of the community list of known AWS accounts and writes who owns each account, the generator's seventh argument. Calls nothing |
| `check_runner_rules.py` | Since the nineteenth pass: feeds `run.py` made-up plans and records, and checks the owner marks, the in-use rule, the scan-unit input, the item filter, the read by ID and the reading of the account's name. Calls nothing |
| `show_owners.py` | Since December 9, 2026: the reader that shows the owner's name for each record another account owns; a scanned account's own name wins over the list's. Calls nothing |
| `check_show_owners.py` | Tests `show_owners.py` on made-up records. Calls nothing |
| `measure_name_zone.py` | Since December 10, 2026: counts which plans could fill `ResourceName` and `AvailabilityZone` from the API models alone. Calls nothing. It has no test |
| `measure_parents.py` | Since December 11, 2026: counts the parent and child plans in a plans file, the scopes of each pair, the longest chain, and stops on a cycle. Calls nothing. It has no test |
| `check_named_by.py` | Since December 12, 2026: tests the rule that says which types can name an item that is read by ID, on a made-up API model and on the plans file. Calls nothing |
| `measure_can_name.py` | Since December 12, 2026: for each plan with a read by ID, lists the plans whose item or reads can hold that ID, by the API model. Calls nothing. It has no test |
| `measure_saved_runs.py` | Since December 12, 2026: on the saved scans, prints record sizes, the count of null members, and the list paths whose order changed between scans of the same resource. Calls nothing. It has no test |
| `measure_deny_candidates.py` | Since December 12, 2026: lists the operations of the six services whose answer may hold a secret, and what keeps each out. Calls nothing. It has no test |
| `measure_secret_names.py` | Since December 12, 2026: counts the paths a name-based secret rule would add to the plans' calls. Calls nothing. It has no test |
| `check_value_rule.py` | Since December 12, 2026: tests the rule for a read made once per value of an input, on made-up names and on the plans file. Calls nothing |
| `measure_name_zone_records.py` | Since December 12, 2026: applies the plans' `ResourceName` and `AvailabilityZone` rules to the saved records and counts the results. Calls nothing. It has no test of its own; the two rule functions it uses are tested in `check_runner_rules.py` |
| `measure_edge_types.py` | Since December 10, 2026: scores rules that would tell relationship types apart, against hand labels. Calls nothing. It has no test. Write-up: `findings/relationship-types.md` |
| `deny.json` | Operations the plans never call: a secret-read list of 5, 4 since the fourth pass, and none since December 12, 2026, when the user narrowed the rule |
| `make_stack.py` | Writes the sandbox stack: the fixtures and a scan role whose policy is computed from the plans |
| `mrap_stack.json` | A second stack, for us-west-2: a Multi-Region Access Point over one fixture bucket, and its policy |
| `network_connector_stack.json` | A third stack, since the eighteenth pass: one Lambda network connector and the role Lambda uses for it |
| `run.py` | Executes the plans through the AWS CLI and saves what they collect |
| `score.py` | Counts the results per row of the generation table |
| `resource_id.py` | The text form of a child's ResourceId, with the prefix `disco:` since the seventeenth pass, and its checks. See `findings/resource-id-options.md` |
| `compare_runs.py` | Names the change between two runs: created, deleted, moved, replaced, modified |
| `identity_fixtures.sh` | Creates, renames, moves and re-creates the free resources that test `compare_runs.py` against AWS |
| `check_read_inputs.py` | Tests on saved records that each planned read names the resource it is run for. Calls nothing |
| `check_parent_types.py` | Compares the parent type each plan lists under with the resource the IAM Service Reference names for the list call. Calls nothing |
| `check_tags.py` | Tests that each plan's tags path names the resource's own tags: none is marked sensitive, and six types have the path read by hand from the API models. Calls nothing |
| `check_not_made.py` | Tests the rule that a read is not made when a value does not fit its pattern: three fixed cases against `run.py`, then a replay of every saved record beside what AWS answered. Calls nothing |
| `check_refusals.py` | Tests that `run.py` refuses an output folder that holds a run, and `check_hints.py` a scratch folder that does not exist, each by its own message and before any work. Calls nothing |

- The API model was botocore 1.44.18, not the Smithy files the doc names. An earlier
  measurement found the two hold the same operations for these services, apart from
  four legacy S3 operations.
- The scan ran under a role that allows only the 235 IAM actions the plans name.
- Runs per pass: us-east-1 twice, us-west-2 once, and a Cloud Control listing of the
  same types as a cross-check. At most 30 resources per type were read in full (8 in
  the first pass).
- The first pass skipped every operation whose output the API model marks sensitive.
  The second pass called them. The five operations on `deny.json` stayed denied.

## The method

1. Start from a CloudFormation type. Its name is already disco's ResourceType.
2. Take the IAM actions its list and read handlers declare.
3. Turn each action into an operation: the operation of the same name, else the one the
   Service Reference says that action authorizes. S3 needs the second step, because its
   action names differ from its operation names.
4. Drop writes, data-plane actions, other services' actions and denied operations.
5. Choose the list call, bind every required input, and find the ARN, tags and creation
   time in the output shapes.

## Static results, 190 types

| Result | Types |
| --- | --- |
| Planned with no miss | 138 |
| Planned with a miss | 32 |
| A part contained in another type: not recorded | 20 |

### Parts and children

Decided by the user on December 3, 2026:

1. A type takes its ARN from the IAM Service Reference format that matches it. With no
   matching format it is a part of its parent.
2. A part that is contained in its parent is not recorded. Nothing is duplicated, and
   no record is changed to hold a part.
3. A part that is not contained is recorded as its own resource.

"Contained" is tested per part: every call its list and read handlers name is a call
that the plan of a recorded type already makes. General tag lookups are left out.

| Result | Types | Example |
| --- | --- | --- |
| Contained: not recorded | 20 | `AWS::EC2::Route`: routes arrive in `DescribeRouteTables` |
| A call of its own: recorded as a child resource | 23 | `AWS::S3::BucketPolicy`: `GetBucketPolicy` takes the bucket's name |

A child has no ARN. Decided by the user on December 3, 2026: its ResourceId is a
structured value, not a string. It holds the parent's ResourceId, the type, and the key.
The key is my proposal: the fields of the type's CloudFormation primary identifier that
the list call does not already take as input.

| Child identifier | Types |
| --- | --- |
| Keyed by primary identifier fields found in the item | 13 |
| One per parent, no key needed (`AWS::S3::BucketPolicy`, `AWS::Lambda::Permission`) | 2 |
| Not planned: a key field matches no field of the item | 4 |
| Not planned: the list call takes no parent, so the parent is not known per item | 3 |
| Not planned: a list input is unbound | 1 |

Two of the 13 keyed children share one call and one key:
`AWS::EC2::TransitGatewayMulticastGroupMember` and `...GroupSource`.

Double check of the Service Reference for the 27 types first counted as parts with a
call of their own: 3 have an ARN format named like the type.

- `AWS::EC2::VPCEndpointServicePermissions`: format `vpc-endpoint-service-permission`.
  Now planned with that ARN, through two hints. I had wrongly hinted it as a part.
- `AWS::EC2::SubnetCidrReservation`: format `subnet-cidr-reservation`. A miss: its call
  returns two lists (IPv4 and IPv6) and the generator reads one.
- `AWS::EC2::TransitGatewayAttachment`: format `transit-gateway-attachment`. It is the
  same resource as `AWS::EC2::TransitGatewayVpcAttachment`, with the same call, so it
  is contained.

For the other 24 the reference has no format. For 15 of them it names the parent's
resource as what the call is authorized on, for example `function` for
`lambda:GetPolicy`.

A rule corrected at the same time: a type whose matching ARN format exists but cannot be
filled from the item is now a miss, not a part.

Third pass, in the sandbox, with three children added to the fixtures (a bucket
policy, a Lambda permission, a Lambda URL):

- All three were collected, each with its structured identifier. The identifier and
  the record were the same in a second run.
- `AWS::Lambda::Url`: its key, `FunctionArn`, equalled the parent's ARN. The key adds
  nothing unless the URL sits on an alias, which was not tested.
- `AWS::Lambda::Permission`: the record is the function's whole resource policy, one
  per function. The CloudFormation type is one statement of it. Two permissions on one
  function would be one record.
- `AWS::S3::BucketPolicy`: for the two buckets with no policy the call answered
  `NoSuchBucketPolicy`. For a child, "not configured" means the child does not exist.
- A child follows its parent's scope: the bucket policy was found from both Regions,
  like its bucket.
- Cloud Control listed the bucket policy too, with the same count. It refused to list
  the two Lambda types without a parent (`InvalidRequestException`).
- The other 20 children returned nothing: 14 made no call because their parent type
  had no resource, 4 listed nothing, 2 have no usable list call.
- 452 list and read calls ran under the generated policy of 246 actions. The only
  refusal was the one built in on purpose.

Misses, by kind (a type can have more than one):

| Miss | Types |
| --- | --- |
| ResourceId | 18 |
| A read's input | 8 |
| A list's input | 7 |
| The list call | 3 |
| Tags | 2 |

The ResourceId misses are: 8 children (table above); 2 children and 2 security group
rule types that share a call and an identifier; 3 account-level settings with no ARN
and no parent; 2 types whose parent could not be found; and
`AWS::EC2::SubnetCidrReservation`.

The plans make 274 calls. 113 of the 167 planned types need only their list call.

The 33 hints, by kind: 13 name a field under another name, 10 name the ARN format to
use, 5 name a part's parent, 2 name the ARN field, 1 names the list call, 1 names where
the items are in the output, 1 names the type that supplies a list input.

## Each row of the generation table

| Row | Result |
| --- | --- |
| ResourceType | Replaced. The type is the starting point, so there is nothing to match |
| Describe calls fed by a list call | Mostly proven. 27 list inputs come from a parent type, 3 read inputs from an earlier read, 2 from an enum's values. 13 types still have an unbound input |
| Permissions | Proven for these plans. 439 list and read calls ran under the generated policy. The only refusal was the one built in on purpose |
| ResourceId | Mostly proven; see below |
| Tags | Proven on the fixtures, after one correction; see below |
| Incarnation | Partly proven. 54 of 142 planned types have a creation-time member. In the run, 12 of the 13 such types with a resource returned a value |
| Global or regional scope | Disproven for S3; see below |
| Errors of calls about one resource | Rule replaced; see below |
| Volatile paths | Three real findings; see below |
| Relationships | Proven on the fixtures. Of 16 references between collected fixtures, 14 appear as a whole value equal to the target's identifier, and 2 inside a longer value such as an ARN |
| Calls left out | First list written: 5 operations. They cost Lambda functions their tags |

### ResourceId

The rule, after the user's decision of December 3:

1. Use the item's ARN field, when it is named `Arn`, or after the type, or after what
   the list call lists.
2. Else build the ARN from the Service Reference format with one of those names.
3. Else the type is a part of its parent: not recorded when contained, a child
   resource when it has a call of its own.

- Static: 81 types use an ARN field, 57 build the ARN, 15 are children with an
  identifier under their parent, and 14 have no identifier yet.
- Run: for 7 types the built ARN could be compared with the ARN in the record. It was
  equal for 6.
- The seventh is prefix lists. The built ARN assumes the scanning account; for the
  AWS-owned prefix lists the real ARN names `aws` as the owner.
- A rule the first pass disproved: "the item's only ARN field is its own". It chose
  another resource's ARN for 19 types, for example an Outpost's ARN for an instance.
- A rule the second pass disproved: matching a format whose name merely contains the
  type's name. It chose a parent's or an unrelated format for 6 types.
- `AWS::EC2::SecurityGroupIngress` and `AWS::EC2::SecurityGroupEgress` are one AWS
  resource, a security group rule, with one list call and one ARN. Not settled.
- Three types are account-level settings with no ARN and no parent:
  `AWS::EC2::SnapshotBlockPublicAccess`, `AWS::EC2::VPCBlockPublicAccessOptions` and
  `AWS::EC2::NetworkPerformanceMetricSubscription`. Not settled.
- `ListVersionsByFunction` returns the unpublished `$LATEST` version too, which is the
  function itself.

### Tags

- Static: 127 of 142 planned types have a tag list in their outputs.
- Run: for all 11 types with a tagged fixture, the path held the fixture's tags.
- The first pass failed for 2 IAM types. IAM list calls declare `Tags` and return it
  empty; the read call returns the tags. Rule corrected: a tag path through a read wins.
- Correction to the first pass: its tag check matched the fixture's name as well as its
  tag, and so reported `AWS::IAM::Group`, which cannot be tagged, as a miss. Fixed.

### Global or regional scope

- The endpoint data says IAM is global, and it is: 6 IAM types returned the same
  resources in both Regions.
- It says S3 is regional. `ListBuckets` returned the same buckets in both Regions, so
  the rule is wrong for `AWS::S3::Bucket`. A hint, or a rule on the item's
  `BucketRegion` field, has to replace it.
- A read about a bucket fails outside the bucket's Region: `ListTagsForResource`
  answered `InvalidRequest` and named the right Region.
- `ListMultiRegionAccessPoints` answers only in us-west-2 (`PermanentRedirect`).

### Errors

Reads of resources that exist returned 12 distinct operation and error-code pairs.
Reads of an identifier that does not exist returned 49.

- The API model declares the code for 23 of those 61 pairs, and for none of the S3
  ones. So the model cannot be the source.
- A name rule (the code contains NoSuch, NotFound or similar) recognises 46 of the 49
  "does not exist" pairs.
- A name cannot tell "not configured" from "gone": `NoSuchCORSConfiguration` and
  `NoSuchBucket` look alike. The scan has to use context: a resource it listed a moment
  ago is not gone.
- A denied read is visible. The scan role was denied `s3:GetEncryptionConfiguration` on
  one bucket, and the call answered `AccessDenied`. Through Cloud Control the same
  denial was silent.
- An access-denied code is not always about permission.
  `lambda:GetFunctionScalingConfig` answered `AccessDeniedException` for a function
  version with no capacity provider. The policy allowed the action, and the message
  says the configuration is absent.

### Volatile paths

244 resources were read in both us-east-1 runs and 211 were identical.

- KMS key policies differed as text and were equal once parsed and sorted (4 in the
  first pass). A policy returned as a JSON string has to be parsed before it is hashed.
- One role's `RoleLastUsed` changed between the runs. Inferred: it is the scan role
  itself. The path is volatile for any role in use.
- One role's trust policy came back with its statements in a different order.
- Not real: 29 of the differing resources are RDS engine versions from a list of things
  the account does not own, where the two runs read different items.

## Sensitive output

14 planned calls return a member the API model marks sensitive. The second pass made
12 of them; all succeeded except the one denied on purpose. 2 were not reached: one
parent type returned nothing, and the other had no usable list call. Values are in `findings/raw/spike/` and
were not printed or read.

The run could now read the Lambda fixtures. `AWS::Lambda::Function` has no tags in its
record, because `lambda:GetFunction` is denied for returning a link to the code.

## Resources the account does not own

Five list calls returned them:

| List call | Items | Seconds | Input that restricts it | Owner field in the item |
| --- | --- | --- | --- | --- |
| `ec2:DescribeSnapshots` | 96,324 | 59 | `OwnerIds` = `self` | `OwnerId` |
| `ec2:DescribeFpgaImages` | 1,378 | 7 | `Owners` = `self` | `OwnerId` |
| `iam:ListPolicies` | 1,653 | 2 | `Scope` = `Local` | none |
| `rds:DescribeDBEngineVersions` | 960 | 9 | none | none |
| `ec2:DescribeManagedPrefixLists` | 16 | 1 | none | `OwnerId` |

From the API models, for the 142 planned list calls: 38 return an owner field in each
item, 35 of them named exactly `OwnerId`. Three have an input that restricts to the
caller's own resources, each spelled differently, with the default stated only in
prose.

My proposal, not decided:

- A general rule compares the item's `OwnerId` with the scanned account, and uses it
  in a built ARN.
- A hint fixes the input of the three calls that would otherwise download a catalogue.
- A test against a nearly empty account finds the calls that need such a hint.

## Cross-check against Cloud Control

Of 125 types both listed, 121 returned the same number of resources. The 4 that differ
are three of the unowned lists above and one account setting.

## Open after the second pass, and how each was settled

The user decided all six on December 3, 2026; the decisions are listed in
`findings/resource-id-options.md`. The fourth pass, below, applies them.

## Fourth pass: the decisions applied

Run from 00:21 to 00:36 UTC on December 4, 2026, which was the evening of December 3
local time. Results are in `findings/raw/spike/score4.txt`; the runs are `run7`, `run8`,
`run-west4` and `cloudcontrol4`.

### What changed in the generator

- Types that share a list call and an identifier become one plan, named after what the
  list call lists: `AWS::EC2::SecurityGroupRule` and
  `AWS::EC2::TransitGatewayMulticastGroup`. 190 CloudFormation types give 188 plans.
- A child's parent may be named by a field of the item when the list call takes no
  parent. A key field may sit one level down. A key may be hinted.
- A key that was not hinted is compared with the inputs of the call in the type's
  CloudFormation delete handler. An input the key lacks is a miss.
- A type with no ARN, no parent and a list call that takes no input is a child of the
  account.
- A plan names the field that holds the provider's unique ID, by this rule: beside an
  ARN the API returns, a field named after the type or after what the list call lists,
  plus `Id` or `ResourceId`.
- A hint can fix a list input, mark a creation time as not stable, and name a path of a
  call's output that is never saved.
- `lambda:GetFunction` is off the deny-list, and its `Code.Location` is not saved.

### Static results

| | Third pass | Fourth pass |
| --- | --- | --- |
| Planned with no miss | 138 | 150 |
| Planned with a miss | 32 | 18 |
| Contained part, not recorded | 20 | 20 |
| Misses | 42 | 28 |
| Children | 23, 13 identified | 25, 22 with no miss |
| Hints | 33, or 17.4 per 100 | 45, or 23.7 per 100 |

The 12 new hints: 4 child keys, 1 parent field, 4 list inputs, 1 unique ID, 1 unstable
creation time, 1 path not saved. The limit is 25 per 100.

Two things I told the user beforehand were wrong, and one estimate was low:

- I said three children whose list call takes no parent needed only a rule change. The
  rule (a field both items have, named after the parent type plus `Id`) covers two. The
  security group VPC association needs a hint, because the field is `GroupId`.
- I estimated 37 hints. I had not counted the three inputs that restrict the catalogue
  calls, the path not saved, the filter that `SearchTransitGatewayRoutes` requires, or
  the hint that confirms the Lambda URL's key after the delete-call check questioned it.

The delete-call check left two misses, as predicted from the API models:
`AWS::EC2::LocalGatewayRoute` (the delete call also takes `DestinationPrefixListId`) and
`AWS::EC2::TransitGatewayRouteTablePropagation` (it also takes
`TransitGatewayRouteTableAnnouncementId`). `AWS::Lambda::LayerVersionPermission` still
waits on its parent, whose list call needs a layer name that no type supplies.

The unique-ID rule names a field in 42 of the 165 planned types with a list call. 53
have a creation time. For 85 a replacement under the same ResourceId would show, counting
a child whose parent has one.

### Live results

151 list calls and 250 read calls. Two were refused: the one denied on purpose, and
`lambda:GetFunctionScalingConfig` for a version with no such configuration, the false
`AccessDeniedException` found in the second pass.

- **Merged types.** One list call returned 14 security group rules, 5 ingress and 9
  egress; Cloud Control returned 5 and 9 for the two CloudFormation types. The multicast
  fixture registered one interface as both member and source of one group. The API
  returned one entry with `GroupMember` and `GroupSource` both true, and it was recorded
  once.
- **Children.** 12 of the 25 child types returned a resource, and every record got its
  identifier. New in this pass: the security group VPC association (parent found
  through the item's `GroupId`), the multicast domain association (key part found at
  `Subnet.SubnetId`), the transit gateway route (2 records, one static and one
  propagated), route table association and propagation, the Lambda event-invoke
  configuration, and two account settings keyed by Region.
- **One string per resource.** 145 distinct ResourceId strings, none shared between two
  types.
- **Unique ID.** Of the 11 types that returned a resource and have a unique-ID field, the
  ID is part of the ARN for 6 and apart from it for 5: the IAM group, instance profile,
  managed policy, role and user. No rename was tested.
- **Catalogue calls.** With the hinted inputs, `DescribeSnapshots` returned 0 items in
  0.9 seconds (96,324 in 59 seconds before), `DescribeFpgaImages` 0, and `ListPolicies`
  9 (1,653 before).
- **Owner.** 11 types that returned a resource name an owner. One returned items the
  account does not own: 16 prefix lists, all marked "service provider". With the owner
  in the account part, the built ARN equals the ARN the API returned for all 16.
- **GetFunction.** The function's tags were read. No file of the three runs holds a
  presigned link.

Still different from Cloud Control: `AWS::EC2::SnapshotBlockPublicAccess` (ours 1,
theirs 0) and `AWS::RDS::CustomDBEngineVersion` (ours 960, theirs 0). The second is a
catalogue with no owner field and no input that restricts it, so decision 7 does not
reach it. It also differed between the two runs, which read different items.

### Open after the fourth pass

1. The ResourceId of the account. The spike uses the account's root ARN as a stand-in.
2. The mark for an item owned by another customer's account. The spike writes
   "another account" for any 12-digit owner that is not the scanned account, which
   cannot tell AWS's own accounts from a customer's. No such item was returned.
3. `rds:DescribeDBEngineVersions`: 960 engine versions with no owner field.
4. The two child keys the delete-call check questions.
5. Hints stand at 23.7 per 100 with the limit at 25.

## Fifth pass: testing the untested

Run from 11:40 to 11:54 UTC on December 4, 2026, at the user's request. The runs are
`run9` (before the changes) and `run10` (after), both in us-east-1 with up to 60
resources per type read in full. Nothing in the generator, the hints or the plans changed.

### How it was tested

- `poc/generator-spike/compare_runs.py` names the change between two runs by the rules
  of December 3, 2026: `Moved`, `Replaced` by unique ID, `Replaced` by creation time
  where there is no unique ID, and a child following its parent. Its own check names 13
  made-up changes as expected.
- `poc/generator-spike/identity_fixtures.sh` made free IAM and RDS resources before the
  first run, and changed them between the runs.
- The stack gained a route server with an association and a propagation, a transit
  gateway metering policy with one entry, and a network performance subscription.

### Rename, move and reuse (measured)

| Change made between the runs | Reported | Why |
| --- | --- | --- |
| IAM user renamed | `Moved`, 1 | New ARN, same `UserId`, same `CreateDate` |
| IAM group's path changed | `Moved`, 1 | New ARN, same `GroupId` |
| IAM user deleted, another created | `Deleted` 1, `Created` 1 | Different `UserId` |
| IAM role deleted and created again under the same name | `Replaced`, 1 | Same ARN, new `RoleId` |
| IAM OIDC provider deleted and created again for the same URL | `Replaced`, 1 | Same ARN, new `CreateDate`; the type has no unique ID |
| RDS parameter group deleted and created again under the same name | `Unchanged` | No unique ID and no creation time. The plan says beforehand that a replacement of this type cannot be seen |
| Policy of one bucket edited, a policy added to another | Bucket policy `Modified` 1, `Created` 1 | The buckets themselves: `Unchanged` |

Everything else: 147 unchanged, and 5 `Modified` that nobody touched (3 IAM roles, 2 KMS
keys), because fields that change on their own are not removed. Between the fourth pass's
two runs of the unchanged account the script reports 140 unchanged, 5 modified and no
other change. Records with no ResourceId are not compared: 3 subnet CIDR reservations
and the RDS engine versions.

### The bucket's creation date (measured)

`ListBuckets` was called from us-east-1 and from us-west-2 before and after the policy
changes. Both buckets are in us-east-1.

- Asked from us-east-1, `CreationDate` stayed the same for both buckets.
- Asked from us-west-2, the bucket that got its first policy changed from 11:40:30 to
  11:49:11, the second the policy was put. The date us-east-1 gives is 11:40:29.
- Asked from us-west-2, the bucket whose existing policy was replaced kept its date for
  the two and a half minutes it was watched. That date, 11:40:43, was already 14 seconds
  later than the one us-east-1 gives, which fits the stack attaching the policy then.

So the date depends on the Region the call is sent to, and from another Region it moved
when a policy was added. The hint that marks this creation time as not stable is
justified. Not determined: whether us-east-1 is stable because the buckets live there or
because of that Region itself, and why replacing a policy did not move the date.

### Children (measured)

Four more child types returned a resource, and every record got its identifier: the
route server association (key `VpcId`), the route server propagation (key
`RouteTableId`), the transit gateway metering policy entry (key `PolicyRuleNumber`; 2
records, mine and one AWS adds) and the network performance subscription (a child of the
account, keyed by Region, source, destination, metric and statistic). 16 of the 25 child
types have now run against a real resource.

### Measured without AWS

- **The mark for another account's item.** Applied to the items the third pass saved
  before the catalogue calls were restricted, `run.py`'s owner rule marks 30 of 30 saved
  snapshots and 30 of 30 saved FPGA images "another account" (15 and 16 distinct
  owners), and the 16 prefix lists "service provider". 11 of those 30 snapshots and 1 of
  the 30 images carry `OwnerAlias: amazon`, so that field can tell an AWS account from a
  customer's where the API returns it. A resource shared by another customer's account
  cannot be made with one account, so that case stays untested.
- **A child following its parent cannot be tested live in these six services.** Of the
  21 child types with a parent type, the only parents whose name the user chooses are
  the Lambda function and the S3 bucket, and the plans see a replacement of neither.
  Every other parent has an identifier AWS generates. The rule is checked only on
  made-up records.

### Dropped, and mistakes

- The Client VPN fixture. Importing its server certificate means creating a private
  key, and the user declined the command that did so.
- An RDS instance rename, which would test the hinted `DbiResourceId`. An instance
  cannot be created without a master password, and I read the declined key step as
  "mint no credential for a test". The user has not said that; it is my reading.
- My first OIDC provider URL ended in the reserved `.example` and IAM answered
  `InvalidInput`. Trying two other URLs in one command created two providers; I deleted
  the extra one at once.
- The route server failed to create at first: the stack's own tag and the fixture's tag
  had the same key, and EC2 answered "Duplicate tag key". The fixture's tag is removed.

## Sixth pass: the rest of the untested, and Renamed apart from Moved

Run from 12:04 UTC on December 4, 2026, after the user asked again for the untested
items. The runs are `run11` (before the changes) and `run12` (after), in us-east-1.
Nothing in the generator, the hints or the plans changed.

### Decided on December 4, 2026: Renamed and Moved

The user asked whether a rename within one Region is "moved" or "renamed", and decided
to split the change type. A resource with the same unique ID and a new ResourceId is
`Renamed` when its account, Region and parent are the same as before, and `Moved` when
any of the three differs. The columns are compared; no ResourceId is parsed.

- `compare_runs.py` applies the split. `run.py` now writes `scope.json`, the account and
  Region scanned, into each run. For today's earlier runs (`run7` to `run12`) I wrote
  that file afterwards, from the Region on the command line and the account the
  `sandbox` profile reports now.
- Compared again, the fifth pass's renamed IAM user and re-pathed IAM group are
  `Renamed`, and so is this pass's RDS instance. `Moved` has no AWS case found so far:
  it is checked on made-up records only (a resource under another parent, and a
  regional resource scanned in another Region).
- A change of Availability Zone alone does not change an ARN, so it is `Modified`.

### Measured

- **A rename where the unique ID comes from a hint.** An RDS instance was renamed
  between the runs: new ARN, same `DbiResourceId`, same `InstanceCreateTime`. Reported
  as `Renamed`. That an RDS rename changes the ARN was inferred before; it is measured
  now. The user approved creating the instance; AWS managed its master password, and no
  password field is in the saved record.
- **A child following a replaced parent.** A bucket with a policy, made outside the
  stack, was deleted and created again under the same name with the same policy.
  - With the decided plans the bucket is `Modified` and the policy `Unchanged`: the
    replacement is not seen, as the plan says beforehand.
  - With a variant of the plans generated without the hint that marks the bucket's
    creation time as not stable, the bucket is `Replaced` and its policy is
    `Replaced (follows its parent)`. The variant is not the decided configuration; it
    was the only way to exercise the rule against AWS in these six services.
- **Three more child types**, each with one record that got its identifier: the transit
  gateway policy table association (key `TransitGatewayAttachmentId`), the policy table
  entry (key `PolicyRuleNumber`) and the cost allocation policy association (key
  `FcaPolicyAssociationId`). 19 of the 25 child types have now run against a real
  resource. The policy table needed a Cloud WAN core network peered with the stack's
  transit gateway.
- **One of the two child keys the delete-call check questions.** With the transit
  gateway's route table attached to the core network, the route table had two
  propagations: one for the VPC attachment and one for the peering, which carries a
  `TransitGatewayRouteTableAnnouncementId` as well as a `TransitGatewayAttachmentId`.
  The key `TransitGatewayAttachmentId` told the two apart. Not tested: two announcements
  over one peering in one route table, where that key could collide.
- **A sensitive member with a value in it.** A made-up marker was put in the Lambda
  fixture's environment. It appears 5 times in `run12`, at 4 paths, all of them paths
  the API model marks sensitive (`Environment.Variables` of `ListFunctions`,
  `GetFunction`, `ListVersionsByFunction` and `GetFunctionConfiguration`), and nowhere
  else.

### Dropped, and mistakes

- The Client VPN fixture, again. The permission classifier refused the command that
  creates the certificate's private key a second time, and I did not try a third.
- In the fifth pass I left out the cost allocation policy association, saying it
  changes how the account is billed. That was wrong: AWS's page says the policy has no
  charge of its own and allocates only the traffic of the resources it covers. Tied to
  a VPC with no NAT gateway it allocates nothing, so it is a fixture now.
- A first scan attempt failed because the AWS CLI still held a session of the previous
  stack's deleted scan role. It answered again 23 minutes later. The Cloud WAN fixtures
  were billed during that wait.

## Seventh pass: Client VPN and the layer version permission

Run from 13:38 UTC on December 4, 2026, at the user's request, with permission to create
a key for the Client VPN certificate. The run is `run13`, in us-east-1.

### What changed in the generator (my proposal, not decided)

The layer version permission could not be planned, because nothing supplied the layer
name that `ListLayerVersions` needs: CloudFormation has no type for a layer. Two changes
and two hints fix it.

- A new kind of hint, `list_input_from`, takes a list input from another list call of
  the same service. One hint: the layer name comes from `ListLayers`. The scan role is
  given that call's action.
- A new rule, no hint: when no type's items carry a list input, a parent that was
  itself listed with an input of the same name supplies it. The permission's
  `LayerName` is the one its layer version was listed with. The rule is a fallback
  only. My first version treated it as equal to the existing rule, and that broke two
  transit gateway plans; comparing the plans before and after showed it.
- One more `alias` hint: the permission's `VersionNumber` is the layer version's
  `Version`.

Static, against the sixth pass: only the two layer plans changed. 152 planned with no
miss (151 before), 16 with a miss (17), and 23 of 25 children with no miss (22). Hints:
47, or 24.7 per 100, against the limit of 25. No further hint fits: a 48th would give
25.3 per 100. (Corrected on December 4, 2026. This line first said one more hint fits,
which was an arithmetic error.)

### Measured

- **Layer version and its permission.** `ListLayers` then `ListLayerVersions` returned
  the fixture's layer version, and `GetLayerVersionPolicy` returned its policy. The
  permission is one record per layer version holding the whole policy, with an empty
  key, as decided for the Lambda function's permission.
- **Client VPN.** The endpoint and its three child types returned records, and every
  record got its identifier:
  - target network association: 1 record, key `AssociationId`;
  - route: 2 records (the fixture's and the one AWS adds for the VPC), key
    `DestinationCidr` and `TargetSubnet`, both distinct;
  - authorization rule: 1 record, key `DestinationCidr` and `GroupId`. The rule
    authorizes all groups, and AWS returns `GroupId` as an empty string, so one part of
    the key is empty. The identifier is still whole and unique here.
- 23 of the 25 child types have now run against a real resource.

### How the certificate was made

`openssl` made an issuer key and certificate and a server key and certificate, valid for
two days, in the session's scratch folder. The issuer key was deleted before the import,
so no client certificate can be signed, and the server key was deleted after the import
into AWS Certificate Manager. The earlier refusals were of one long command that began
by deleting a folder; run as separate steps, the same commands were allowed.

## Eighth pass: the 16 types planned with a miss

Done on December 4, 2026, at the user's request: "work on the 16 recorded types that are
planned with a miss". Every rule below is my proposal and is not decided.

### Result (measured, static)

| | Seventh pass | Eighth pass |
| --- | --- | --- |
| Planned with no miss | 152 | 165 |
| Planned with a miss | 16 | 2 |
| Known gap: the parent is in a service outside the scan | not counted apart | 1 |
| Contained parts, not recorded | 20 | 20 |
| Child types | 25 | 26 |
| Hints | 47 | 45 |
| IAM actions the plans need | 248 | 257 |

Compared plan by plan with the seventh pass (`findings/raw/spike/plans-pass7.json`): 14
plans changed, all among the 16. No other plan changed.

### What settled each type

| Type | What was missing | What settles it |
| --- | --- | --- |
| `AWS::EC2::NetworkInsightsAnalysis` | No list call: its handlers name only `ec2:Describe*` | Rule 1 |
| `AWS::EC2::SubnetCidrReservation` | The call returns two lists, so no item was found | Rule 2 |
| `AWS::Lambda::Runtime` | The read takes `RuntimeName`; the item's field is `Name` | Rule 3 |
| `AWS::Lambda::RuntimeAlias`, `AWS::Lambda::RuntimeVersion` | The list call takes `RuntimeName`; the runtime's field is `Name` | Rule 3 |
| `AWS::Lambda::CapacityProvider` | The read takes `CapacityProviderName`; the item holds only the ARN | Rule 4 |
| `AWS::Lambda::MicrovmImage`, `AWS::Lambda::NetworkConnector` | The read takes `imageIdentifier` or `Identifier` | Rule 4 |
| `AWS::S3::Bucket` | Four reads take an `Id` that only another read of the bucket lists | Rule 5 |
| `AWS::EC2::LocalGatewayRoute`, `AWS::EC2::TransitGatewayRouteTablePropagation` | The delete call takes one more identifier than the key held | Rule 6 |
| `AWS::S3::MultiRegionAccessPointPolicy` | No list call and no handler permissions to find a parent by | Rule 7 |
| `AWS::EC2::EnclaveCertificateIamRoleAssociation` | Its parent is an AWS Certificate Manager certificate | Rule 8: a known gap |
| `AWS::Lambda::Alias` | A read takes `Qualifier`, which for this type is the alias's `Name` | One hint |

### The rules

1. **A wildcard action is narrowed by the type's name.** Where a handler names
   `ec2:Describe*`, the type's calls are the read operations that match the wildcard and
   are named after the type: `DescribeNetworkInsightsAnalyses`. The scan role gets that
   one action, not the wildcard. The plural rule learned "Analyses".
2. **Several output lists of one item shape are one listing.**
   `GetSubnetCidrReservations` returns IPv4 and IPv6 reservations in two lists of the
   same shape. Both are read as items of the type.
3. **A type's own noun may be left off its field.** An input `RuntimeName` matches the
   field `Name` on a `Runtime`. It applies to a child's list input and to a read input.
4. **An input that accepts the resource's ARN gets the ResourceId.** The input must be
   named after the type (`CapacityProviderName`) or be a bare identifier (`Identifier`,
   `imageIdentifier`), and the API model must say it takes an ARN: in the input's
   pattern, or in its documentation. This is the weakest rule here. It reads
   documentation prose for two of the three types, and prose can change or be wrong.
5. **A read can take its input from what an earlier read of the same plan lists.**
   `GetBucketAnalyticsConfiguration` returns one `AnalyticsConfiguration`;
   `ListBucketAnalyticsConfigurations` returns a list of that shape. The `Id` comes
   from each listed item. The same holds for the bucket's inventory, metrics and
   Intelligent-Tiering configurations.
6. **An identifier that the delete call takes and the listed item returns joins the
   child's key.** Until now this was a miss for the user to settle. The local gateway
   route's key becomes `DestinationCidrBlock` and `DestinationPrefixListId`; the
   propagation's becomes `TransitGatewayAttachmentId` and
   `TransitGatewayRouteTableAnnouncementId`. This changes the ResourceId of every
   record of both types. Where an identifier joins this way, a key field that the
   delete call does not require may be absent from an item, and is then empty in the
   key. An item with none of its key fields gets no ResourceId. My first version did
   not allow an absent field, and the live run showed the fault: see Measured.
7. **A type with no list call, whose name extends another type's name, belongs to that
   type.** `MultiRegionAccessPointPolicy` extends `MultiRegionAccessPoint`. It has a read
   call of its own, so by the decided rule it is a child: one policy per access point,
   with an empty key. Of several calls of its own, the one named after the type returns
   it.
8. **A list input about a resource of a service outside the scan makes the type a
   known gap.** The IAM Service Reference names the resource type of each action, and
   that resource type's ARN format names its service. `GetAssociatedEnclaveCertificateIamRoles`
   acts on a `certificate`, whose ARN is in `acm`. This applies the user's decision of
   December 3, 2026 that such a type is a known gap. The plan carries the reason, the
   runner skips it by that name, and it is counted apart from the misses.

One hint was added: `alias`, `AWS::Lambda::Alias:Qualifier` to `Name`. The model
describes `Qualifier` as "the version number or alias name", so no rule can tell which
field it is for one type. An `alias` hint can now be keyed by type as well as by service;
the service-wide hint `lambda:Qualifier` to `Version` stays for the other types.

### Three hints did nothing (my mistake)

I tested every hint by removing it, generating again and comparing the plans. Three
changed no plan: `list_operation` for `AWS::EC2::PrefixList`, and `arn_resource` for
`AWS::EC2::EC2Fleet` and `AWS::EC2::SpotFleet`. The same test against the seventh pass's
generator gave the same answer, so they were already unnecessary when I reported 47
hints as the count. They are removed, and no hint of the kind `list_operation` is left.
The test is now a script, `poc/generator-spike/check_hints.py`. It exits 1 when a hint
does nothing. On the 45 hints it finds none.

The 45 hints by kind: alias 15, arn_resource 8, part_of 5, child_key 4, list_input 4,
resource_id_member 2, and one each of items, parent, parent_field, unique_id,
unstable_creation_time, not_saved and list_input_from.

### An earlier result was wrong (my mistake)

Before rule 2 the plan for `AWS::EC2::SubnetCidrReservation` found no list in the call's
output and took each whole answer as one item. The seventh pass's run therefore saved 3
"records" for the type, one per subnet asked, when the account held no reservation. The
plan carried a miss, so it was not among the types reported as proven, but the count of
records for it in `run13` is wrong.

### The two types still planned with a miss

Both have one cause: **the parent can be a resource of any of several types**, and a
plan can name one parent type.

- `AWS::EC2::TransitGatewayAttachmentNatConfiguration`. Its only call,
  `GetTransitGatewayAttachmentNatConfiguration`, takes a transit gateway attachment ID.
  The Service Reference says it acts on a `transit-gateway-attachment`, which is the
  ARN format of four planned types (the VPC, peering, Connect and network function
  attachments). CloudFormation's description says NAT support depends on the attachment
  type and does not say which types.
- `AWS::Lambda::ResourcePolicy`. It has no list call. `GetResourcePolicy` takes a
  resource ARN, and the Service Reference says it acts on a function, a runtime or a
  web function. For a function it may return the same policy that
  `AWS::Lambda::Permission` already records through `GetPolicy`. Not checked.

Options, not chosen: let a child name several parent types and ask the call for each;
or a `parent` hint naming one type, which would silently miss the others.

### Measured

Run from 14:58 UTC on December 4, 2026 in the sandbox account, under the scan role, whose
policy held only the 257 actions the plans need. The runs are `run14` and `run15` in
us-east-1 and `run-west5` in us-west-2; the scores are in `findings/raw/spike/score8.txt`.
The stack held 51 resources: the earlier fixtures without Client VPN, plus a Lambda
alias, a subnet CIDR reservation and four configurations on one bucket. A second stack
in us-west-2 held a Multi-Region Access Point over that bucket and its policy.

- **A fault in rule 6, found by the run and fixed.** In `run14` the propagation got no
  ResourceId. AWS leaves `TransitGatewayRouteTableAnnouncementId` out of the item when
  the propagation has none, and the runner refused a key with a missing field. In the
  seventh pass the same record had an identifier, so my change had broken it. After the
  fix `run15` gives it a key with the attachment ID set and the announcement ID empty.
- **Subnet CIDR reservation** (rule 2): 1 record, the fixture's. Its ResourceId is the
  ARN built from the Service Reference format, and the stack's tag is at `Tags`.
- **Lambda alias** (the hint): `GetProvisionedConcurrencyConfig` accepted the alias
  name as `Qualifier`. It answered `ProvisionedConcurrencyConfigNotFoundException`,
  because the fixture has no provisioned concurrency. That code means "none is set",
  not a failure; the model declares it for the call.
- **Bucket configurations** (rule 5): the four list reads ran for each bucket, and the
  four `Get...Configuration` reads ran once each with the listed `Id` and returned the
  configuration.
- **Multi-Region Access Point policy** (rule 7): in us-west-2, 1 record, a child of the
  access point with an empty key. `GetMultiRegionAccessPointPolicy` returned the policy
  and `GetMultiRegionAccessPointPolicyStatus` its status. In us-east-1 the parent's list
  call fails with `PermanentRedirect`: "This API operation is only available in the
  following Regions: us-west-2". That was already so in the seventh pass. The plans call
  both types regional, which is wrong for a global resource: it belongs to the open
  question on S3 scope.
- **Network insights analysis** (rule 1): `DescribeNetworkInsightsAnalyses` succeeded
  under the one narrowed action. The account holds no analysis, so no record.
- **Known gap** (rule 8): the runner skipped the enclave certificate association and
  named the reason.
- **Nothing else broke.** Against the seventh pass's run, the only new error is the
  alias's "none is set". All 169 ResourceIds in `run15` are distinct and every child's
  identifier survives the text encoding. `compare_runs.py` between `run14` and `run15`
  names 1 created (the propagation, which had no identifier in `run14`), 5 modified
  and 163 unchanged.
- The scorer reports a fixture tag in the alias's record with no tag path. That is a
  false alarm: I named the alias `disco-spike`, which is also the tag's key.

**Not proven live in this pass:**

- Rules 3 and 4. The account holds no Lambda runtime, capacity provider, MicroVM image
  or network connector, so their list calls returned nothing and no read ran. These
  rules are proven only against the API model.
- The second list of rule 2. The fixture is an IPv4 reservation. Reading two lists was
  checked on made-up data only.
- Rule 6 for the local gateway route, which needs Outposts hardware, and for a
  propagation that has an announcement.
- The Cloud Control cross-check was not repeated. `score8.txt` was made with the
  listing of an earlier stack, so its cross-check lines do not apply.

## Ninth pass: a parent of several types

Decided by the user on December 4, 2026: **a child may name several parent types.** Each
child resource still has exactly one parent resource. What varies is the parent's type.
The data model does not change: `ParentResourceId` holds one ResourceId and never said
what type it must be.

### What changed in the generator (the rules are my proposal, not decided)

1. **The parents are the resources the call acts on.** When no type's items carry a list
   input by name, the IAM Service Reference says which resource kinds the call's action
   acts on, and each planned type of one of those kinds is a parent type. The input
   takes the parent's field of the same name, or the parent's ResourceId when the input
   is an ARN. If one of the parent types offers neither, the plan is a miss, because
   leaving that type out would miss its children without saying so.
2. **A type that no call lists is read by the read call named after it**, once per
   parent. `GetResourcePolicy` for `AWS::Lambda::ResourcePolicy`.
3. **Where a type has no ARN and the list in the call's answer is one of the type's own
   CloudFormation properties, the answer is one resource and the list is its content.**
   `GetTransitGatewayAttachmentNatConfiguration` returns `NatGatewayRules`, which is a
   property of the type, so there is one configuration per attachment and not one record
   per rule. `AWS::EC2::VPCEndpointServicePermissions` also returns a list that is a
   property of its type, but each of its items has an ARN, so it keeps one record per
   item.
4. Such a child is planned only with one resource per parent and an empty key. Several
   per parent would be a miss; no case has shown what the key would be.

No hint was added.

### Result (measured, static)

| | Eighth pass | Ninth pass |
| --- | --- | --- |
| Planned with no miss | 165 | 167 |
| Planned with a miss | 2 | 0 |
| Known gap | 1 | 1 |
| Contained parts, not recorded | 20 | 20 |
| Child types | 26 | 28 |
| Hints | 45 | 45 |
| IAM actions the plans need | 257 | 258 |

Compared plan by plan with the eighth pass (`findings/raw/spike/plans-pass8.json`): only
the two plans changed.

- `AWS::EC2::TransitGatewayAttachmentNatConfiguration`: a child of a transit gateway
  Connect, network function, peering or VPC attachment. The input is the parent's
  `TransitGatewayAttachmentId`.
- `AWS::Lambda::ResourcePolicy`: a child of a function, a runtime or a web function. The
  input `ResourceArn` is the parent's ResourceId. Its handler also names `GetPolicy`,
  which the plan leaves out because `AWS::Lambda::Permission` already makes that call.

### Measured

Run from 15:24 UTC on December 4, 2026 in us-east-1 under the scan role, whose policy
held only the 258 actions the plans need. The run is `run16`; the scores are in
`findings/raw/spike/score9.txt`. The stack was the eighth pass's, with no new fixture.

- **Transit gateway NAT configuration.** The call ran once for each of the 3 VPC
  attachments and returned 3 records. Each is a child of its own attachment with an
  empty key. AWS returns a configuration for an attachment where none was set: no
  rules, and the two support settings. So every attachment gets a record. The account
  holds no attachment of the other three types, so only the VPC type was exercised.
- **Lambda resource policy.** `GetResourcePolicy` ran once, for the fixture's function,
  with the function's ARN, and returned 1 record: a child of the function with an empty
  key. The account holds no runtime and no web function.
- **The function's resource policy is the policy already recorded as
  `AWS::Lambda::Permission`.** The two records hold equal policy documents (1 statement
  each) and the same `RevisionId`. One function, one comparison. So for a function the
  two types are one AWS resource recorded twice. The user's decision of December 3,
  2026 is one record per AWS resource, and the generator's merge rule does not see this
  case, because the two types use different calls. Open; see the doc.
- Both new calls ran under the generated policy. The only refusals are the two known
  ones. All 172 ResourceIds in the run are distinct.
- 26 of the 28 child types have now run against a real resource.
- **The wait.** The scan started 20 minutes after the stack was ready. The scan role's
  profile kept the credentials of the role deleted after the eighth pass, and AWS
  refused them with `InvalidClientTokenId` until that cache expired.

## Tenth pass: the Lambda permission is no longer recorded

Decided by the user on December 4, 2026: **stop recording `AWS::Lambda::Permission`.**
The ninth pass measured that, for a function, it is the policy that
`AWS::Lambda::ResourcePolicy` records. The decision of December 3, 2026 is one record
per AWS resource.

- **It takes a hint.** A new kind, `same_resource` (the name is my proposal), says that
  `AWS::Lambda::Permission` is the same resource as `AWS::Lambda::ResourcePolicy`. No
  published metadata gives the fact. I tested the nearest rule, "every read action of
  the type is among another type's read actions": it holds for this pair, and it also
  holds for five pairs that are different resources, such as a launch template and an
  instance.
- **What the hint does.** The type is not planned and not recorded. Its call,
  `GetPolicy`, is not made, and the resource policy's plan notes that the call returns
  what it already reads.
- **Static result, measured.** Compared with the ninth pass
  (`findings/raw/spike/plans-pass9.json`), only the two Lambda plans changed, and the
  resource policy's calls are the ones `run16` ran. No new run was made. **That was my
  mistake.** The calls were the same, but the scan role lost `lambda:GetPolicy`, and AWS
  refuses `GetResourcePolicy` on a function without it. The eleventh pass found and
  fixed it.

| | Ninth pass | Tenth pass |
| --- | --- | --- |
| Planned with no miss | 167 | 166 |
| Planned with a miss | 0 | 0 |
| Known gap | 1 | 1 |
| Contained parts, not recorded | 20 | 20 |
| Same resource as another type, not recorded | 0 | 1 |
| Child types | 28 | 27 |
| Hints | 45 | 46 |
| IAM actions the plans need | 258 | 257 (one too few; 258 again in the eleventh pass) |

- **What this rests on.** The ninth pass compared the two calls on one function with a
  one-statement policy. The two cases left open then were measured afterwards; see
  below.

### The two calls on several statements, a version and an alias

Measured on December 4, 2026 in the sandbox, us-east-1, with
`poc/generator-spike/lambda_policy_test.py` against a stack made from
`poc/generator-spike/lambda_policy_stack.json`: one function with two permission
statements, one version with one statement, one alias with one statement. The calls ran
under the `sandbox` profile, not under the scan role, because the test compares what two
calls return and not what a role allows. The answers are in
`findings/raw/spike/lambda-policy/`. The stack was deleted and confirmed gone.

| Target | `GetPolicy` | `GetResourcePolicy` | Same policy document | Same `RevisionId` |
| --- | --- | --- | --- | --- |
| Function | 2 statements, both on the function | 2 statements, both on the function | Yes | Yes |
| Version (`Qualifier` = the version number; the version's ARN) | 1 statement, on the version | 1 statement, on the version | Yes | Yes |
| Alias (`Qualifier` = the alias name; the alias's ARN) | 1 statement, on the alias | 1 statement, on the alias | Yes | Yes |

- **Several statements: the two calls agree.** The `same_resource` hint holds.
- **A version and an alias each have a policy of their own.** The function's policy
  holds neither one's statement. `GetResourcePolicy` reads each when given the version's
  or the alias's ARN, so dropping `GetPolicy` loses no reach.
- **No plan reads those two policies.** The plan for `AWS::Lambda::ResourcePolicy` calls
  `GetResourcePolicy` once per function, runtime and web function. It never passes a
  version's or an alias's ARN. This is not new: the permission plan dropped in this pass
  called `GetPolicy` with no `Qualifier`. No earlier pass noticed it, because no fixture
  put a permission on a version or an alias.
- **Why the rule misses it.** The ninth-pass rule takes a call's parents from the
  resource types the IAM Service Reference lists for the action. For
  `lambda:GetResourcePolicy` it lists `function`, `runtime` and `webFunction`. It has the
  resource types `function version` and `function alias`, and ties them only to the
  three provisioned-concurrency actions.
- The eleventh pass closes this gap.
- 25 of the 27 child types have run against a real resource.

## Eleventh pass: the policy of a version and of an alias

Decided by the user on December 4, 2026: make `AWS::Lambda::Version` and
`AWS::Lambda::Alias` parents of `AWS::Lambda::ResourcePolicy`, if a second look at the
evidence supports it. It does.

### The evidence, checked again

| Evidence | Kind | What it says |
| --- | --- | --- |
| The CloudFormation schema of `AWS::Lambda::ResourcePolicy`, its description | Published, prose | "A resource-based policy applies to a single" Lambda resource, "for example, a function, function version, or function alias" |
| The API model, `GetResourcePolicy.ResourceArn`, its documentation | Published, prose | "You can use a qualified or an unqualified ARN" |
| The same input's pattern | Published, a regular expression | Accepts `function:<name>` with or without a qualifier |
| The saved answers of the first test | Measured | Three distinct `RevisionId` values, and no statement ID shared between the three policies |
| A second test, same script and template, with a second function that has no permission | Measured | See the table below |

| Target | `GetPolicy` and `GetResourcePolicy` |
| --- | --- |
| Function with two statements | Both return one policy with the two statements |
| That function's `$LATEST` | Both refused: `ResourceNotFoundException` |
| Its version, one statement | Both return a second policy with the one statement |
| Its alias, one statement | Both return a third policy with the one statement |
| A function, its `$LATEST`, its version and its alias, none with a permission | Both refused each time: `ResourceNotFoundException` |

- **`$LATEST` gives no second copy.** `ListVersionsByFunction` lists `$LATEST` as a
  version, so the scan asks for its policy. AWS answers that there is none, so the
  function's policy is recorded once.
- **I was wrong to write that no published metadata names a version or an alias for the
  call.** The prose above does. What is missing is a link a generator can read: the IAM
  Service Reference lists only `function`, `runtime` and `webFunction` for the action.
- **A rule from the input's pattern was tried and not kept.** Sample ARNs made from the
  Service Reference's Lambda ARN formats were matched against the pattern. It accepts
  `function`, `function alias`, `function version`, `runtime`, `runtimeAlias` and
  `runtimeVersion`. So it adds two runtime types nobody has tested, and it refuses
  `webFunction`, which the Service Reference lists.

### What changed

- **One hint, of a new kind, `more_parents`** (the name is my proposal):
  `AWS::Lambda::ResourcePolicy:ResourceArn` also comes from `AWS::Lambda::Version` and
  `AWS::Lambda::Alias`. It adds parent types to those the Service Reference gives.
- **The scan role keeps the action of a call that was set aside** (the rule is my
  proposal). When the `same_resource` hint sets a call aside, the plan lists the call's
  action under `actions_without_call`, and `make_stack.py` allows it. See the next
  section for why.
- Compared with the tenth pass (`findings/raw/spike/plans-pass10.json`), one plan
  changed: `AWS::Lambda::ResourcePolicy`.

| | Tenth pass | Eleventh pass |
| --- | --- | --- |
| Planned with no miss | 166 | 166 |
| Child types | 27 | 27 |
| Parent types of `AWS::Lambda::ResourcePolicy` | 3 | 5 |
| Hints | 46 | 47 |
| IAM actions the scan role is given | 257 | 258 |

`check_hints.py` passes on the 47 hints.

### The tenth pass broke the scan role (my mistake)

Measured on December 4, 2026, `run17`, under a scan role with the tenth pass's 257
actions plus the new hint: all 8 `GetResourcePolicy` calls were refused with
`AccessDeniedException`. The message names the missing action: `lambda:GetPolicy`. So AWS
authorizes `GetResourcePolicy` on a function, a version or an alias as `lambda:GetPolicy`.

- Until the tenth pass the role held `lambda:GetPolicy` only because the permission plan
  called `GetPolicy`. Dropping that type dropped the action.
- I reported the tenth pass without a run, on the ground that the calls had not changed.
  The role's policy had changed, and that was enough to break it.
- The CloudFormation read handler of `AWS::Lambda::ResourcePolicy` names both actions.
  The IAM Service Reference says nothing of the dependency.
- Not checked: whether a function also needs `lambda:GetResourcePolicy`, and whether
  any other planned call needs an action that is not its own name. A type with no
  fixture would not have shown it.

### Measured, after the fix

`run18`, on December 4, 2026 in us-east-1 under the scan role, whose policy held only the
258 actions. The fixtures were the stack of `lambda_policy_stack.json`. The role came
from a second stack holding the generated role alone, so the other fixtures of earlier
passes were not there.

| | Result |
| --- | --- |
| `GetResourcePolicy` calls | 8: 3 returned a policy, 5 `ResourceNotFoundException` |
| `AWS::Lambda::ResourcePolicy` records | 3, with 3 distinct ResourceIds and 3 distinct `RevisionId` values |
| Their parents | 1 function, 1 version, 1 alias, each a listed resource |
| Statements | 2, 1 and 1; every statement names its record's parent |
| The 5 calls with no policy | 2 `$LATEST` versions, and the bare function, its version and its alias |
| Other types | Every call outcome equal to `run17` |

This is also the first run in which more than one parent type of one child type had a
resource.

- **Not checked:** whether the versions and aliases of a runtime or a web function carry
  policies; no fixture of either type has been made.

### Does the policy belong to the alias or to the version it points to?

The user expected a version to have a policy of its own and an alias to have none.
Measured on December 4, 2026 in the sandbox, us-east-1, under the `sandbox` profile, with
a stack made from `poc/generator-spike/lambda_alias_policy_stack.json`: one permission
added through an alias, and no other. The stack was then updated to publish a second
version and move the alias to it. The answers are in
`findings/raw/spike/lambda-alias-policy/`. The stack was deleted and confirmed gone.

| | Alias points to version 1 | Alias moved to version 2 |
| --- | --- | --- |
| `GetPolicy`, `Qualifier` = the alias | 1 statement, naming the alias's ARN | The same policy document |
| `GetPolicy`, `Qualifier` = 1 | `ResourceNotFoundException` | `ResourceNotFoundException` |
| `GetPolicy`, `Qualifier` = 2 | `ResourceNotFoundException` | `ResourceNotFoundException` |

- **The policy belongs to the alias.** Neither version ever had one, and the policy
  stayed with the alias when the alias moved.
- AWS's description of `AddPermission` agrees: a qualifier restricts access "to a
  single version or alias", and the invoker must then use "the full Amazon Resource Name
  (ARN) of that version or alias".
- **The policy's `RevisionId` is the alias's `RevisionId`.** The two were equal at both
  steps, and both changed when the alias moved, though the policy document did not.
  So a policy record on an alias changes whenever the alias does. Not decided: whether
  `RevisionId` is left out of the content hash for this type.

## Twelfth pass: hint names, and a path left out of the hash

No AWS call was made in this pass.

### Hint kinds renamed (the names are my proposal, not decided)

The user asked for a review of the names on December 4, 2026. Sections above this one
use the old names. Three tests decided each name: it states a fact about AWS and not
what the generator does with it; it reads as a sentence between its key and its value;
and it uses the doc's words (field, call, parent) and says what kind of value it holds.

| Old name | New name | Why |
| --- | --- | --- |
| `alias` | `field_for` | "Alias" is also a Lambda resource type, and the word did not say what is renamed. `s3:Bucket` → `Name` now reads "the field for Bucket is Name" |
| `arn_resource` | `iam_resource` | The value is the type's resource name in the IAM Service Reference. It is used for more than the ARN: it also tells which calls act on the type |
| `part_of` | `belongs_to` | "Part" now means a contained part that is not recorded. 4 of the 5 types with this hint are child resources |
| `resource_id_member` | `resource_id_field` | "Member" is botocore's word. The other kinds say field |
| `unique_id` | `unique_id_field` | The value is a field name, as in `resource_id_field` and `parent_field` |
| `items` | `items_path` | The value is a path |
| `list_input` | `list_input_value` | Makes the pair with the next one plain: a fixed value, or a value from a call |
| `list_input_from` | `list_input_from_call` | See above |
| `same_resource` | `same_resource_as` | Reads as a sentence: Permission is the same resource as ResourcePolicy |
| `list_operation` | `list_call` | The doc says "list call". No hint of this kind exists now |

Kept: `parent`, `more_parents`, `parent_field`, `child_key`, `unstable_creation_time`,
`not_saved`. Considered and not done: folding `parent` and `more_parents` into one kind.
`parent` replaces what the rule finds and `more_parents` adds to it; one kind that
replaces would hide a parent type AWS adds later.

After the renames the plans are equal to the eleventh pass's
(`findings/raw/spike/plans-pass11.json`), apart from the new field below.

### `RevisionId` is left out of the hash for the Lambda resource policy

Decided by the user on December 4, 2026.

- **One hint of a new kind, `volatile`** (the name is my proposal; it is the doc's word
  for `Collector.Volatile`): `AWS::Lambda::ResourcePolicy` → `RevisionId`. Every plan
  now has a `volatile` list; this is the only one with an entry. The generator stops
  if a hinted path starts at no field of the item and at no read of the plan.
- **It takes a hint.** The doc's source for volatile paths is a scan of an unchanged
  account, twice. That cannot find this one: the value changes only when the alias
  changes.
- `compare_runs.py` leaves a plan's volatile paths out before it calls a record
  Modified. Its rule check has two made-up cases for it.
- **Measured** on the answers saved in `findings/raw/spike/lambda-alias-policy/`: the
  alias's policy before and after the alias moved compares as Unchanged with the hint
  and as Modified without it.
- **It is an exception to a rule in the doc**, "Revision markers back it up", which
  keeps revision IDs in the hash. Nothing is lost here: the whole policy document is in
  the hash.
- **Whose `RevisionId` it is**, measured on `run18`: the alias's policy has the alias's;
  the version's policy has the one `ListVersionsByFunction` gives for that version; the
  function's policy has a value that is on neither of the function's own records. Not
  checked: whether the function's changes when the function does.

| | Eleventh pass | Twelfth pass |
| --- | --- | --- |
| Hints | 47 | 48 |
| Plans changed | | none, apart from the `volatile` field |
| IAM actions the scan role is given | 258 | 258 |

`check_hints.py` passes on the 48 hints.

### Found on the way, not fixed

The plan for `AWS::Lambda::Version` reads `GetFunctionConfiguration` with the function's
name and no `Qualifier`. Measured on `run18`: for 2 of 2 numbered versions the answer was
the configuration of `$LATEST`. So a version's record holds another version's
configuration. `GetRuntimeManagementConfig` and `GetFunctionScalingConfig` are planned
the same way; I did not check what they return.

Fixed in the thirteenth pass. One correction: `GetFunctionScalingConfig` was not planned
the same way. It requires `Qualifier`, and the plan passed it.

## Thirteenth pass: a read must name the item it is about

The user asked on December 4, 2026 for the fault above to be fixed. It was not one
plan's fault.

### How wide it was (measured, static)

Of the 120 reads in the twelfth pass's plans, 6 belong to a type with several resources
per parent and take no input from the listed item. Such a read gives every resource
under one parent the same answer.

| Type | Read | What it took | What it left out |
| --- | --- | --- | --- |
| `AWS::Lambda::Version` | `GetFunctionConfiguration` | The function's name, from the parent | `Qualifier`, optional |
| `AWS::Lambda::Version` | `GetRuntimeManagementConfig` | The same | `Qualifier`, optional |
| `AWS::Lambda::Url` | `GetFunctionUrlConfig` | The same | `Qualifier`, optional |
| `AWS::Lambda::EventInvokeConfig` | `GetFunctionEventInvokeConfig` | The same | `Qualifier`, optional |
| `AWS::RDS::DBProxyTargetGroup` | `DescribeDBProxyTargets` | The proxy's name, from the parent | `TargetGroupName`, optional |
| `AWS::S3::AccessGrantsInstance` | `GetAccessGrantsInstance` | The account ID | Nothing: the call has no other input, so there is one per account and Region |

The generator bound required inputs only. All four Lambda plans were "planned with no
miss". A plan with no miss can still read the wrong resource.

### The rule (my proposal, not decided)

Where a type has several resources per parent and a read's required inputs take nothing
from the listed item:

1. The read also takes each optional input that a field of the item supplies, by the
   same name or through a `field_for` hint.
2. Failing that, an input that came from the parent comes from the item's ARN field of
   the same noun instead, where the API model says the input accepts an ARN:
   `FunctionName` from the item's `FunctionArn`.
3. Failing both, where the read has an optional input left, the plan records a miss.
   No plan does today.

Four plans changed against `findings/raw/spike/plans-pass12.json`. The version's two
reads and the proxy target group's read are settled by step 1; the URL's and the event
invoke configuration's by step 2. No hint was added; `check_hints.py` passes on 48.
The counts are the same: 166 with no miss, 258 actions.

### Measured, old plans against new

On December 4, 2026 in us-east-1, under the scan role with the 258 generated actions.
The fixtures were a stack made from `poc/generator-spike/lambda_qualifier_stack.json`,
created and then updated once: one function whose `$LATEST`, version 1 and version 2
differ in `Description`, an alias, a function URL on the function and one on the alias
with a different CORS setting, and an event invoke configuration on `$LATEST` and one on
the alias with a different retry count. `run19` used the twelfth pass's plans and
`run20` the new ones.

| Record | Read | `run19`, old plans | `run20`, new plans |
| --- | --- | --- | --- |
| Version 1 | `GetFunctionConfiguration` | Returned `$LATEST`; `Description` differs from the listed one | Returned version 1; same `Description` |
| Version 2 | `GetFunctionConfiguration` | Returned `$LATEST` | Returned version 2 |
| Versions 1 and 2 | `GetRuntimeManagementConfig` | Answered for the function with no qualifier | Answered for that version |
| URL on the alias | `GetFunctionUrlConfig` | Answered for the function's own URL; CORS differs | Answered for the alias; same CORS |
| Event invoke configuration on the alias | `GetFunctionEventInvokeConfig` | Answered for `$LATEST`; retry count differs | Answered for the alias; same retry count |
| `$LATEST`, the function's URL, the configuration on `$LATEST` | | Right, by coincidence | Right |

Both runs made 284 calls, with the same outcomes by type. So the old plans saved a
wrong answer on 4 of 7 records of these three types (versions 1 and 2, the URL on the alias and the
configuration on the alias), with no error to show for it.

- **Not run live:** the changed read of `AWS::RDS::DBProxyTargetGroup`. It needs an RDS
  proxy, which is billed by the hour and needs a database. Looked into afterwards: see
  "After the thirteenth pass" below.
- **Not checked:** the same fault in a read planned for a type that had no fixture and
  whose inputs do come from the item but name something else. Checked afterwards: see
  "After the thirteenth pass" below.

## After the thirteenth pass: the two things left unproven

Looked into on December 4, 2026. The generator and the plans are unchanged. Two new
scripts do the checking: `poc/generator-spike/check_read_inputs.py` and
`poc/generator-spike/check_parent_types.py`.

### Does any read name something other than its own resource?

**No read does, of the 93 that could be checked by a rule or on saved records; the other
27 were read by hand. One new fault was found beside the question: two plans list under
the wrong parent type.**

`check_read_inputs.py` takes each saved record whose resource ID is an ARN and cuts the
ARN into its parts. A part must be a fixed word of one of the service's ARN formats in
the IAM Service Reference, a value the read passes from the listed item, or a value a
parent of the right type holds. A part that nothing explains means the read could be
about another resource. Measured on the records of `run8`, `run12`, `run14`, `run15`,
`run16`, `run18`, `run19`, `run20` and the five us-west-2 runs `run-west` to `run-west5`,
against the thirteenth pass's plans:

| Reads | Count | Result |
| --- | --- | --- |
| Take the whole resource ID | 35 | Name the resource by construction |
| Checked on saved records, nothing to look at | 52 | Every part of the ARN is explained |
| Checked on saved records, flagged | 6 | Looked at by hand; none is this fault (below) |
| No saved record with an ARN | 27 | Read by hand against the ARN format (below) |
| All planned reads | 120 | |

The test does catch the fault it is for. Run on the twelfth pass's plans and `run19`, it
flags `GetFunctionConfiguration` and `GetRuntimeManagementConfig` of
`AWS::Lambda::Version`: the version number in the ARN is no input. On the thirteenth
pass's plans and `run20` it does not.

A second test in the same script needs no ARN format: where a saved answer holds the
record's own ARN, the read was about that resource. In `run20`, 12 reads have answers
and every answer holds the record's own ARN, the two fixed `AWS::Lambda::Version` reads
among them.

The 6 flagged reads:

- 4 are the reads of `AWS::IAM::Role`. A role's ARN holds its path, and the reads pass
  only the name. That is right: across the runs `GetRole` returned the record's own ARN
  for all 30 saved roles.
- 1 is `GetFunctionScalingConfig` on `AWS::Lambda::Function`. It is a different fault,
  described under "Found on the way" below.
- 1 is `GetMultiRegionAccessPoint`. It passes the access point's name, and the ID is
  built from its alias. On the one saved record (`run-west5`) the answer's alias equals
  the listed one, so the read was about the right access point.

The 27 with no saved record, read by hand against the ARN format the Service Reference
gives for the type:

- 22 pass an input for every variable in the format. Inferred from the names; no
  resource of these types was scanned. Five of them need a word more:
  - `AWS::S3::AccessGrant` and `AWS::S3::AccessGrantsLocation`: the format's variable is
    `${Token}` and the read passes the item's ID. That they are the same value is my
    inference.
  - `AWS::IAM::ServerCertificate` passes the name without the path, as roles do.
  - `AWS::Lambda::WebFunctionEndpoint` and `AWS::Lambda::WebFunctionRevision` pass the
    right field of the item, but the function's name beside it comes from the wrong
    parent type. See "Found on the way" below.
- 2 were run live in the thirteenth pass (`AWS::Lambda::Url`,
  `AWS::Lambda::EventInvokeConfig`). Their IDs are derived, so they have no ARN to cut.
- 2 are one per parent or one per account and Region
  (`AWS::S3::MultiRegionAccessPointPolicy`, `AWS::S3::AccessGrantsInstance`).
- 1 is `DescribeDBProxyTargets`, the subject of "The RDS proxy target group" below.

**What this does not cover:** the 22 reads above are judged by names alone, and no test
here looks at an optional input that a read leaves out when a required input already
names the item.

### Found on the way, fixed in the fourteenth pass

**Two plans list under the wrong parent type.** `AWS::Lambda::WebFunctionEndpoint` and
`AWS::Lambda::WebFunctionRevision` take the `functionName` of their list call from
`AWS::Lambda::Function`. The IAM Service Reference says `lambda:ListWebFunctionEndpoints`
and `lambda:ListWebFunctionRevisions` act on the resource `webFunction`, and the ARN
format is `web-function/${FunctionName}/endpoint/${EndpointName}`. So the parent should
be `AWS::Lambda::WebFunction`.

- Measured: in `run16` and `run20` both list calls were made with an ordinary function's
  name and answered `ResourceNotFoundException`. So an ordinary function is not a web
  function.
- Inferred, not measured: the scan would never find a web function's endpoints or
  revisions, because it never asks with a web function's name. No web function has
  existed in the sandbox.
- Cause: `poc/generator-spike/generate.py`, `find_parent`. It picks a parent by name:
  the input `functionName` starts with the noun of `AWS::Lambda::Function`, and not with
  `webfunction`. It never asks the Service Reference, which `parents_acted_on` does.
- Both plans have been wrong since the third pass and counted as "planned with no
  miss" throughout.
- `check_parent_types.py` compares every parent picked by name with the Service
  Reference. Of 31 such list inputs: 25 agree, these 2 are wrong, for 3 the Service
  Reference names no resource, and for 1 (`AWS::RDS::DBProxyTargetGroup`) it calls the
  resource `proxy`, which no planned type is named after. That one is right.

**One read is refused every time.** `GetFunctionScalingConfig` on `AWS::Lambda::Function`
passes the listed `Version`, which is `$LATEST`. AWS refuses it with
`ValidationException`: the qualifier must be `$LATEST.PUBLISHED` or a number. The same
read on the `$LATEST` record of `AWS::Lambda::Version` is refused the same way. Measured
in `run16`, `run18`, `run19` and `run20`. The error is recorded, so nothing wrong is
saved; the scaling configuration of the unpublished function is never read. Not checked:
whether `$LATEST.PUBLISHED` returns it.

### The RDS proxy target group

**The change cannot alter an answer today, because a proxy has exactly one target group.
The live run was done in the fourteenth pass, after the user signed in again, and agrees.**

Read from the pinned inputs, not measured against AWS:

- The RDS API model has 12 proxy operations. None creates or deletes a target group.
- The model's documentation of `DBProxyTargetGroup.IsDefault` says each proxy is
  currently associated with a single target group, so the value is always true.
- The CloudFormation schema of `AWS::RDS::DBProxyTargetGroup` allows one value for
  `TargetGroupName`: `default`.

So `DescribeDBProxyTargets` with the proxy's name alone, as the twelfth pass planned it,
and with `TargetGroupName` as well, as the thirteenth does, ask for the same targets
(inferred from the three facts above). The old plan saved no wrong answer for this type.
The rule still bound the input, and that is right: it stays correct if AWS ever allows a
second target group.

What a live run adds: that AWS accepts the call with `TargetGroupName`, and that
both forms return the same registered target. The fixture is
`poc/generator-spike/rds_proxy_stack.json`: a proxy that signs in with IAM, one
`db.t4g.micro` PostgreSQL instance whose password RDS makes and keeps, and a VPC of its
own. RDS Proxy is priced per vCPU per hour, billed
by the second with a 10-minute minimum, and has no monthly fee
([RDS Proxy pricing](https://aws.amazon.com/rds/proxy/pricing/), read December 4, 2026;
the page showed no price figure in its text).

## Fourteenth pass: the faults found after the thirteenth, and the proxy run

Run on December 5, 2026 between 00:19 and 00:46 UTC in us-east-1, after the user asked
for the two faults to be fixed. Both fixes are general rules; neither adds a hint, and
one hint became unnecessary.

### Result (measured, static)

| | Thirteenth pass | Fourteenth pass |
| --- | --- | --- |
| Planned with no miss | 166 | 166 |
| Plans that list under a parent the Service Reference contradicts | 2 | 0 |
| Hints | 48 | 47 |
| Read inputs that carry a pattern | 0 | 40, in 21 plans |
| IAM actions given to the scan role | 258 | 258 |

`check_hints.py` passes on the 47 hints, and `check_parent_types.py` finds 27 parents
that agree with the Service Reference and none that it contradicts.

### The rules (my proposal, not decided)

1. **The Service Reference chooses the parent before the name does.** Where the IAM
   Service Reference names planned types as the resources a list call acts on, only
   those types can supply the call's input. The input's name chooses only when the
   Service Reference names none. `find_parent` in `generate.py`.
   - It changed exactly 2 plans: `AWS::Lambda::WebFunctionEndpoint` and
     `AWS::Lambda::WebFunctionRevision` now list under `AWS::Lambda::WebFunction`.
   - It made the one `parent` hint do nothing
     (`AWS::EC2::VPCEndpointServicePermissions:ServiceId`), so the hint is removed. The
     plans are the same with and without it.
2. **A read whose value cannot fit is not made.** Where an input of a read takes a field
   of the listed item, the plan carries the pattern the API model gives for that input.
   The run does not make a call whose value fits nowhere in the pattern, and records
   `NotMade` with the input's name. `note_patterns` in `generate.py`, `misfit` in
   `run.py`.
   - Tested first on saved runs. Of 85 such inputs, 40 have a pattern. Across 9 runs
     those inputs were passed 849 times in calls that have a saved answer. The only
     values that did not fit were the 18 `$LATEST` qualifiers of
     `GetFunctionScalingConfig`, and AWS refused all 18 with `ValidationException`. No
     call was refused for validation over a value that fits.
   - The test is a search, not a whole-value match. On those 849 the two give the same
     answer. A search skips fewer calls, so a pattern that AWS means loosely costs
     a visible error and not a silent gap.
   - A pattern that Python cannot read is left out and the call is made. None of the 40
     is like that.
   - This rule does not read the scaling configuration of an unpublished function. It
     only stops a call that cannot succeed.

### Measured in the sandbox

Fixtures: the stack from `poc/generator-spike/rds_proxy_stack.json`, one web function
with no revision and no endpoint (`poc/generator-spike/lambda_web_function_stack.json`)
and, for the last run, the Lambda stack of the thirteenth pass. All scans ran under the
scan role with the 258 generated actions. `run21` used the twelfth pass's plans, `run22`
and `run23` the new ones.

| What | Old plans (`run21`) | New plans (`run22`, `run23`) |
| --- | --- | --- |
| Endpoints and revisions of the web function | Never asked for: the account had no ordinary function to ask with | `ListWebFunctionEndpoints` and `ListWebFunctionRevisions` answered `ok`, 0 items each |
| Targets of the proxy's target group | 1 target | 1 target, the same answer |
| `GetFunctionScalingConfig` for `$LATEST` | `ValidationException` (in `run16` to `run20`) | `NotMade`, on the function and on its `$LATEST` version (`run23`) |

The RDS proxy, asked directly under the `sandbox` profile (answers in
`findings/raw/spike/rds-proxy/`):

- The proxy has 1 target group, named `default`, with `IsDefault` true. Nothing created
  it but the proxy.
- `DescribeDBProxyTargets` with the proxy's name alone and with `TargetGroupName` as well
  returned equal answers: 1 target, the registered instance.
- With a target group name that does not exist AWS answered
  `DBProxyTargetGroupNotFoundFault`. So the input is honoured, not ignored.

### The first proxy stack failed (my template)

RDS refused the proxy: it could not assume `AWSServiceRoleForRDS`, which the account did
not have. The stack rolled back within a minute and I deleted it. The template now makes
the proxy wait for the instance, whose creation makes that role.

### Found on the way, fixed in the fifteenth pass

**A web function's tags and resource policy are read with another API model's call.**
Four API models share the IAM prefix `lambda`: `lambda`, `lambda-core`, `lambda-microvms`
and `lambda-web`. Six operation names are in more than one of them, two of them reads:
`ListTags` and `GetResourcePolicy`. The generator keeps the one from the model named
like the prefix (`_load_models` in `generate.py`).

- Measured in `run22` and `run23`: `ListTags` and `GetResourcePolicy` were made on the
  `lambda` model with the web function's ARN, and AWS refused both with
  `ValidationException`. The error is recorded, so nothing wrong is saved. The web
  function's tags and policy are not read.
- This explains what the eleventh pass found: the pattern of `GetResourcePolicy` in the
  `lambda` model refuses a web function. The `lambda-web` model has its own.
- Inferred, not measured: the same holds for `ListTags` on a MicroVM image
  (`lambda-microvms`).
- The same rule is right for the other two prefixes with shared names. `rds` shares 72
  names with `docdb` and `neptune`, and `s3` shares 18 with `s3control`; there the
  model named like the prefix is the one wanted.

**`GetProvisionedConcurrencyConfig` is refused for `$LATEST`** with
`InvalidParameterValueException`, once per function. The value fits the model's pattern,
so the new rule does not stop it.

## Fifteenth pass: calls of another API model, and `$LATEST` listed as a version

Run on December 5, 2026 between 01:12 and 01:16 UTC in us-east-1, after the user asked
for the two faults the fourteenth pass left open to be worked on. The first is fixed by a
general rule. The second has no rule to fix it, and is fixed by one hint that also
changes what is recorded. That part was my proposal. The user decided it later on
December 5, 2026: plain `$LATEST` is not recorded as a version. The hint kind
`item_is_parent` and its name stay my proposal, like the other kinds.

### Result (measured, static)

| | Fourteenth pass | Fifteenth pass |
| --- | --- | --- |
| Planned with no miss | 166 | 166 |
| Plans changed | | 4 |
| Hints | 47 | 48 |
| IAM actions given to the scan role | 258 | 258 |

The 4 changed plans: `AWS::Lambda::WebFunction` and `AWS::Lambda::MicrovmImage` (their
`ListTags`), `AWS::Lambda::ResourcePolicy` (its list call under a web function) and
`AWS::Lambda::Version` (the new hint). `check_hints.py` passes on the 48 hints. The scan
role's template is the same as in the thirteenth pass.

### A call comes from the API model of the resource it is about (my proposal, not decided)

API models that share an IAM prefix can share an operation name. The generator kept one
operation per name, from the model named like the prefix. It now keeps every model's.

1. **A read comes from the model that holds the type's list call, where that model has
   an operation of that name.** `at_home` in `generate.py`. `ListTags` of a web function
   now comes from `lambda-web`, and of a MicroVM image from `lambda-microvms`.
2. **A child with parents in several models is listed with each parent's own model's
   call.** `call_in_model_of` in `generate.py`; the plan's `parents` binding carries the
   other call beside that parent type. `AWS::Lambda::ResourcePolicy` under a web
   function is now listed with `GetResourcePolicy` of `lambda-web`.
   - That call spells its input and its output its own way: `resourceArn`, `policy`,
     `revisionId`. The record keeps the fields as AWS returned them, so a policy
     record has `Policy` and `RevisionId` under a function and `policy` and `revisionId`
     under a web function.
   - The path left out of the hash follows: the plan's `volatile` is now `RevisionId`
     and `revisionId`. The generator adds the second spelling from the model; the hint
     is unchanged. Checked on the saved record: two copies that differ only in
     `revisionId` compare equal, and with only the first spelling they do not.
   - Where the other model's call needs more than the one input, the plan gets a miss.
     No plan does.

Not changed: for `rds` (72 names shared with `docdb` and `neptune`) and `s3` (18 shared
with `s3control`) every type's list call is in the model named like the prefix, so
nothing moves.

### `$LATEST` is not recorded as a version (my proposal; one new hint)

`ListVersionsByFunction` returns the function's unpublished state as an item with
`Version` `$LATEST`, beside the numbered versions. The plan recorded it as an
`AWS::Lambda::Version`, and `GetProvisionedConcurrencyConfig` was refused for it once per
function.

Measured on December 5, 2026 (`run23`, and `findings/raw/spike/lambda-latest/`):

- The `$LATEST` item equals the function's own listed item in every field but
  `FunctionArn`, which is the function's ARN plus `:$LATEST`. The function's own listed
  item also says `Version` is `$LATEST`.
- Its `GetFunctionConfiguration` and `GetRuntimeManagementConfig` answers equal the
  function's in every field but `FunctionArn`.
- AWS's refusal reads: "The function resource provided must be an alias or a published
  version."
- `AddPermission` with the qualifier `$LATEST` is refused: "We currently do not support
  adding policies for $LATEST." So `$LATEST` cannot carry a resource policy, and no
  policy record is lost.

So the `$LATEST` item is the function, recorded a second time. One record per AWS
resource was decided on December 3, 2026.

No rule gives this fact:

- The CloudFormation schema of `AWS::Lambda::Version` allows `$LATEST` in the pattern of
  its identifier.
- A rule "an item that does not fit its type's identifier pattern in the CloudFormation
  schema is not of that type" was tested on 188 saved items of 10 types. It would
  wrongly drop 9 RDS parameter groups and would not drop `$LATEST`.
- A rule "a child item with the parent's shape and the parent's value in the field that
  tells the children apart is the parent" fits this case. I did not use it: it would
  drop a real version wherever a parent's item reports its current version number.

So it is a hint of a new kind, `item_is_parent`:
`{"AWS::Lambda::Version": {"Version": "$LATEST"}}`. An item with that value is the
parent listed among its own children, and is not recorded. The plan carries it on its
list call, and `run.py` leaves the item out.

**For the user to confirm:** that `$LATEST` is not recorded as an
`AWS::Lambda::Version`, and the hint kind and its name. Removing the hint restores the
record.

### Measured in the sandbox

Fixtures: a web function with one tag and a resource policy of one statement
(`poc/generator-spike/lambda_web_function_stack.json`), and the Lambda stack of the
thirteenth pass with one function, version 1 and an alias. Both scans ran under the scan
role with the 258 generated actions. `run24` used the fourteenth pass's plans and `run25`
the new ones.

| What | Old plans (`run24`) | New plans (`run25`) |
| --- | --- | --- |
| Tags of the web function | `ListTags` of `lambda`: `ValidationException` | `ListTags` of `lambda-web`: `ok`, with the fixture's tag |
| Resource policy of the web function | `GetResourcePolicy` of `lambda`: `ValidationException`; no record | `GetResourcePolicy` of `lambda-web`: `ok`; 1 record under the web function, 1 statement |
| Versions recorded | `$LATEST` and `1` | `1` |
| `GetProvisionedConcurrencyConfig` for `$LATEST` | `InvalidParameterValueException` | Not asked |
| `GetResourcePolicy` for `$LATEST` | `ResourceNotFoundException` | Not asked |
| Calls made | 258 | 254 |

No other type's record count differs between the two runs. No call in `run25` was
refused for validation.

### Not run live, and what is left

- `ListTags` of `lambda-microvms` on a MicroVM image. It is the same HTTP call as the
  `lambda` model's, by the two models' request paths.
- `GetFunctionScalingConfig` is still not made for a function, by the fourteenth pass's
  rule. Not checked: whether `$LATEST.PUBLISHED` would return something.
- `calls_no_other_plan_makes` in `generate.py` still compares calls by name alone across
  the models of one prefix. No plan is affected today. Not changed.

## After the fifteenth pass: the three things left unproven, measured

Run on December 5, 2026 between 16:39 and 16:59 UTC in us-east-1, after the user asked
for the three items the fifteenth pass left unproven to be measured. No plan, no hint
and no generator code changed. `run26` and `run27` used the fifteenth pass's plans under
the scan role with the 258 generated actions.

### Result (measured)

| Unproven item | Result |
| --- | --- |
| `ListTags` of `lambda-microvms` on a MicroVM image | Answered `ok` with the fixture's tag. `GetMicrovmImage` answered with the image's own ARN, and returns the tags as well |
| A web function's endpoint and revision against a real one | Each list call returned the 1 fixture under the web function. Each read returned the record's own ARN. Both now pass `check_read_inputs.py` |
| Whether `$LATEST.PUBLISHED` returns a scaling configuration | It does, and the plans already read it. See below |

Also run for the first time against a real resource: `GetCapacityProvider` and `ListTags`
of a capacity provider. Both answered `ok`; the tag is there and the answer holds the
record's own ARN.

### The scaling configuration and `$LATEST.PUBLISHED`

The fixture is a function on a capacity provider (Lambda Managed Instances), published
to `$LATEST.PUBLISHED` with a minimum of 0 and a maximum of 2 execution environments, and
version 1 published with 0 and 3. Raw answers are in `findings/raw/spike/managed/`.

| `GetFunctionScalingConfig` with qualifier | Answer |
| --- | --- |
| `$LATEST.PUBLISHED` | 0 and 2: the values CloudFormation takes on the function |
| `1` | 0 and 3: version 1's own |
| `$LATEST` | `ValidationException`: the qualifier fails the pattern |

- `ListVersionsByFunction` returns three items for this function: `$LATEST`,
  `$LATEST.PUBLISHED` and `1`.
- The plans drop `$LATEST` (the `item_is_parent` hint) and record the other two as
  `AWS::Lambda::Version`. The scaling configuration is read on each: 0 and 2 on the
  record of `$LATEST.PUBLISHED`, 0 and 3 on the record of `1`.
- The function's own record still has no scaling configuration. Its read is not made,
  by the fourteenth pass's rule, because the function's `Version` is `$LATEST`.
- `$LATEST.PUBLISHED` is not the function listed a second time. Its `State` is `Active`
  where the function's is `ActiveNonInvocable`. After I changed the function's
  description without publishing, `$LATEST` had the new description and
  `$LATEST.PUBLISHED` the old one.
- `$LATEST.PUBLISHED` can carry a resource policy. `AddPermission` with that qualifier
  was accepted, and `run27` recorded 1 policy record under it. AWS refuses the same for
  `$LATEST` (fifteenth pass).
- For version 1 of an ordinary function, `GetFunctionScalingConfig` answers
  `AccessDeniedException` with "does not contain a capacity provider configuration"
  (`run25`). That is AWS saying there is none, not a missing permission.

**Decided on December 5, 2026:** the user asked me to check my view again and, if it
held, to keep recording `$LATEST.PUBLISHED` as an `AWS::Lambda::Version`. It held; the
check is under the sixteenth pass. What I wrote before the decision:
`$LATEST.PUBLISHED` is recorded as an `AWS::Lambda::Version`. CloudFormation has no `AWS::Lambda::Version` resource for it:
the function's `PublishToLatestPublished` makes it, and the function's
`FunctionScalingConfig` sets its limits. So a CloudFormation property of the function is
found on a version record. I would keep it: AWS lists it with the versions, and it has
its own ARN, state and policy.

### The fixtures

- `poc/generator-spike/lambda_web_parts_stack.json`: a web function, a versioned bucket
  and two roles. The revision, the endpoint and the MicroVM image were then made with
  direct calls and deleted with direct calls.
- `poc/generator-spike/lambda_managed_stack.json`: a VPC, a capacity provider, a function
  on it, and with `Step` 2 version 1.
- **My first web stack failed.** I had put an endpoint with no revision in the template.
  AWS refuses it: "The revisionWeights must be specified when the autoDeploymentMode is
  Disabled", and the CloudFormation type has no property for the deployment mode. The
  stack rolled back and nothing was left.
- **What I told the user beforehand was therefore wrong:** the endpoint did route to the
  revision, with all of its traffic. It accepted only IAM-signed requests and had a rate
  limit of 0, and I sent it no request.
- No EC2 instance was launched when the function was published with a minimum of 0.
  Checked once, at 16:45 UTC, before version 1 was published; not checked again.
- Cost: AWS's pricing page gives MicroVM image storage a minimum of one week. The image
  existed for about 8 minutes.

### Found on the way, fixed in the sixteenth pass

**`GetProvisionedConcurrencyConfig` is refused for `$LATEST.PUBLISHED`.** AWS answers
`ValidationException`: its pattern for the qualifier, `(|[a-zA-Z0-9$_-]+)`, has no dot.
The rule of the fourteenth pass does not stop the call. `misfit` in `run.py` (line 334)
tests with a search, and this pattern has an empty alternative, which a search finds in
any value. 2 of the 40 read inputs that carry a pattern are like this, both this
qualifier (on `AWS::Lambda::Alias` and `AWS::Lambda::Version`). The effect is one refused
call per function that is published to `$LATEST.PUBLISHED`, recorded as an error.

**The plan's `tags` path can name a field that holds no tags.** `plan_facts` in
`generate.py` (line 1037) takes the first member that `is_tag_shape` accepts, and
`is_tag_shape` (line 1151) accepts any map of strings. 4 of the 131 plans with a `tags`
path are wrong this way. (My count was short: the sixteenth pass found 6. I had looked
only for paths whose last field is not named like tags.)

| Type | Path taken as tags |
| --- | --- |
| `AWS::Lambda::Version` | `GetFunctionConfiguration.Environment.Variables` |
| `AWS::Lambda::WebFunctionRevision` | `GetWebFunctionRevision.serviceConfig.environmentVariables` |
| `AWS::RDS::Integration` | `AdditionalEncryptionContext` |
| `AWS::S3::AccessPoint` | `GetAccessPoint.Endpoints` |

For the first two, the environment variables of a function would be taken as its tags.
Only `score.py` reads the path today. No fixture of this run had environment variables.

**`GetMicrovmImage` refuses the image's name.** The API model says the input is "ARN or
ID"; AWS answered "Invalid ARN format" for the name. The plan passes the ARN, so no plan
is affected.

## Sixteenth pass: `$LATEST.PUBLISHED` checked again, and the two faults fixed

Run on December 5, 2026, after the user asked for three things: to check again my view
that `$LATEST.PUBLISHED` is recorded as a version, to fix the two faults found while
measuring, and to wrap up the architecture doc.

### `$LATEST.PUBLISHED` stays an `AWS::Lambda::Version` (decided)

My view held, so by the user's instruction it is decided. What the second look found:

| Evidence | For or against a version record |
| --- | --- |
| AWS's guide calls it "a new version type: `$LATEST.PUBLISHED`" and "a published version" ([AWS](https://docs.aws.amazon.com/lambda/latest/dg/lambda-managed-instances-version-publishing.html)) | For |
| `ListVersionsByFunction` returns it beside the numbered versions (measured) | For |
| It differs from version 1 of the same code in ARN, `RevisionId` and `LastModified`, and has its own scaling configuration and its own resource policy (measured) | For: it is not version 1 under another name |
| It keeps the published configuration when the function changes (measured) | For: it is not the function |
| The CloudFormation schema of `AWS::Lambda::Version` does not allow a dot in the qualifier of its identifier, so `$LATEST.PUBLISHED` does not fit it | Against |
| CloudFormation creates it through the function's `PublishToLatestPublished`, and has no resource of its own for it | Against |

The two points against say that CloudFormation cannot manage it as a version. They do
not say it is something else. The other choices are worse: not recording it loses its
state and its policy, and a type name of our own breaks the rule that a ResourceType
is the provider's name.

### The tags path (fixed)

**Rule, my proposal: a member is the tags only when it has the shape of tags and its
name starts with `tag`.** `plan_facts` in `generate.py` took the first member with the
shape, and a map of strings is also the shape of environment variables and of an
encryption context.

The fault was wider than I reported after the fifteenth pass. 6 of the 131 plans with a
tags path were wrong, not 4:

| Type | Before | After |
| --- | --- | --- |
| `AWS::EC2::ApplicationStatusCheck` | `TargetTagAssociations` | `Tags` |
| `AWS::EC2::IPAMPool` | `AllocationResourceTags` | `Tags` |
| `AWS::Lambda::Version` | `GetFunctionConfiguration.Environment.Variables` | none |
| `AWS::Lambda::WebFunctionRevision` | `GetWebFunctionRevision.serviceConfig.environmentVariables` | none |
| `AWS::RDS::Integration` | `AdditionalEncryptionContext` | `Tags` |
| `AWS::S3::AccessPoint` | `GetAccessPoint.Endpoints` | `ListTagsForResource.Tags` |

- Those 6 plans are the only ones that changed, and only in `tags`. 129 plans have a
  tags path now. No plan has a miss.
- Tried and not used: "a type has tags only where its CloudFormation schema says
  taggable". 9 types whose API returns a `Tags` member, such as
  `AWS::EC2::LaunchTemplate`, have a schema that does not say so.
- `check_tags.py` is new. It fails on the fifteenth pass's plans with 8 faults and
  passes on the new ones. It tests that no tags path is one the plan marks sensitive,
  and it holds the path each of the 6 types must have, read by hand from the API models.

### A value must fit its pattern as a whole (fixed)

**The rule of the fourteenth pass now tests the whole value, as AWS does.** `misfit` in
`run.py` used a search, which finds the empty alternative of `(|[a-zA-Z0-9$_-]+)` in any
value. It now uses a full match.

`check_not_made.py` is new. It puts three fixed cases to `run.py`'s own test, and it
failed on the old code. It then replays every saved record. Over the 34 saved runs
that hold records, the two runs of this pass included:

| What the rule would do | What AWS had answered | Reads |
| --- | --- | --- |
| Make the call | Answered | 2,627 |
| Make the call | Refused, for another reason | 88 |
| Make the call | No saved answer | 623 |
| Stop the call | Refused with `ValidationException` | 43 |
| Stop the call | Not made, by the rule as it then was | 10 |
| Stop the call | Answered | 0 |

So the rule stops no call that AWS answered. The 43 are `GetFunctionScalingConfig` for
`$LATEST` (40) and `GetProvisionedConcurrencyConfig` for `$LATEST.PUBLISHED` (3). A
record written by older plans can hold the answer to a differently built call. All 43
stopped reads were refused for validation, which is what the rule predicts.

### Static result

| | Fifteenth pass | Sixteenth pass |
| --- | --- | --- |
| Planned with no miss | 166 | 166 |
| Plans changed | | 6 |
| Plans with a tags path | 131 | 129 |
| Hints | 48 | 48 |
| IAM actions given to the scan role | 258 | 258 |

`check_hints.py` passes on the 48 hints. The scan role's template is unchanged.

### Live result

Two scans of the same fixtures, minutes apart on December 5, 2026, both under the scan
role with its 258 actions: `run30` with the fifteenth pass's code and plans, `run31`
with the new ones. The fixtures were a tagged S3 access point
(`s3_access_point_stack.json`) and a function on a capacity provider with version 1
published (`lambda_managed_stack.json`). Both scans exited 0 with 68 records in 29
types, and no type's record count differs.

| | `run30`, before | `run31`, after |
| --- | --- | --- |
| The access point's tags path | `GetAccessPoint.Endpoints`, which held the four endpoint names | `ListTagsForResource.Tags`, which held the fixture's tag |
| Tags path of `AWS::Lambda::Version` | The environment variables | None |
| `GetProvisionedConcurrencyConfig` for `$LATEST.PUBLISHED` | Refused with `ValidationException` | Not made |
| The same call for version 1 | `ProvisionedConcurrencyConfigNotFoundException` | The same: the call is still made where a value fits |
| Reads answered | 117 | 117 |
| Reads refused with `ValidationException` | 1 | 0 |

A first try at this proof failed and measured nothing. I had deleted and recreated the
scan role within the hour, and the AWS command line kept signing in with the deleted
role's cached credentials, so both scans stopped at their first call with
`InvalidClientTokenId`. My command did not stop there and deleted the fixtures. They
were made again an hour later.

Not proven against a real resource: the new tags path of the three other types whose
path changed to `Tags`, an IPAM pool, an application status check and an RDS
integration. `check_tags.py` holds what the API models say for them.

### Found on the way, fixed later that day

The user asked for both to be fixed.

- `run.py` refuses an output folder that already holds a run, on purpose, so that runs
  never mix. It did so with a Python traceback (`FileExistsError`). `run28` and `run29`
  existed after the failed try, so the proof is in `run30` and `run31`. It now stops
  with a sentence that names the folder, says nothing was called and says what to give
  instead.
- `check_hints.py` ended with a traceback (`FileNotFoundError`) when the scratch folder
  it was given did not exist. It now checks the folder first and says so.
- `check_refusals.py` is new and tests both. It reports two faults on the old scripts
  and none on the new. `check_hints.py` still passes on the 48 hints.


## Decisions of December 5 and 6, 2026, and what the spike does not follow yet

The user answered a series of questions across December 5 and 6, 2026. The answers are
in the architecture doc, in the second table under Decisions. These concern the spike.

Accepted as they stand in the spike:

- CloudFormation handler permissions are the source of the map from a type to its calls.
- The candidate rules of the passes above, among them: a parent from the IAM Service
  Reference before the input's name; a read not made when a value does not fit the whole
  pattern of its input; a call taken from the API model of the resource it is about; a
  read given the optional inputs the listed item supplies; the tags name rule; the scan
  policy keeping the action of a call set aside as the same resource; an identifier of the
  delete call joining the child key; and the fallback by which a parent that was listed
  with an input of the same name supplies it to its child.
- The hint kinds. Their names may change when the generator is written in Go.

Changed by the answers. The eighteenth pass, below, brought all five into the spike; the
table is kept as the record of what the spike did before it:

| Decision | What the spike still does |
| --- | --- |
| A provider-owned item is recorded only when in use, for items other than IAM policies | All 16 AWS-owned prefix lists are kept and marked, referenced or not |
| S3 buckets are scanned per Region, with `ListBuckets` filtered by `BucketRegion` | The bucket plan is not changed. The filter was tried on December 6, 2026 and works (see the seventeenth pass) |
| A Multi-Region Access Point is scanned per Sub Account in us-west-2, by a hint | Both plans still call per Region |
| The account's own custom RDS engine versions are recorded by a hint; the versions AWS offers are not | The plan is not changed. No filter for it exists (see the seventeenth pass), so by the user's rule custom engine versions are a known gap |
| `ManagedBy` has the value `OtherAccount` for an item another customer's account owns | The spike prints "another account" for a 12-digit owner that is not the scanned account, and cannot tell AWS's accounts from a customer's |

## Seventeenth pass: three decisions applied, and three sandbox checks

Done on December 6, 2026. The user answered "Bring it in line and run it in the sandbox"
for the three points the doc's Open questions named, and "Run all three in the sandbox
now" for three read-only checks. The changes were first made and checked without AWS,
then run once in the sandbox after the user signed in again.

### Result (measured, static)

- 188 plans, as before: 166 with no miss, none with a miss, 1 known gap, 20 contained
  parts, 1 the same resource as another type.
- 50 hints of 17 kinds, where the sixteenth pass had 48 of 16. `check_hints.py` removed
  each of the 50 in turn: each one changes a plan or stops the generator.
- One plan differs from the sixteenth pass's: `AWS::IAM::ManagedPolicy`. The plans of
  the sixteenth pass are kept as `findings/raw/spike/plans-pass16.json`.

### The derived ID prefix is `disco:`

`resource_id.py` writes and reads `disco:` where it wrote `sub:`. Its check now also
refuses a string with the old prefix. Run on the saved records of two earlier runs
(`run5` and `run31`): no provider-issued ID starts with `disco:`, and every child ID
decodes back to what was encoded. Saved runs hold a child's identity as a structure,
not as text, so no saved file had to change.

### The pattern alone says whether an input accepts an ARN

`accepts_arn` in `generate.py` read the input's pattern and its documentation. It now
reads the pattern alone, and a new hint kind, `accepts_arn`, names an input whose
pattern does not say so. With the documentation rule removed and no hint, two plans
gained a miss; no other plan changed. Two hints cure them:

| Hint | Why the pattern cannot say it | What supports the hint |
| --- | --- | --- |
| `lambda-microvms:GetMicrovmImage:imageIdentifier` | The input has no pattern | Measured on December 5, 2026: the read answered with the image's own ARN and refused its name |
| `lambda-core:GetNetworkConnector:Identifier` | The input has no pattern | The API model's documentation only ("ID, name, or ARN"). Not run against a real network connector |

With both hints the plans equal those of the sixteenth pass.

### AWS-managed IAM policies are listed where attached

The hint for `AWS::IAM::ManagedPolicy` was `Scope=Local`. It is now two sets of values,
and the list call is made once per set: `Scope=Local`, which returns the account's own
policies, and `Scope=AWS` with `OnlyAttached=true`. This needed one change to the hint
kind `list_input_value`: its value may be a list of sets. That form is my proposal.

Also my proposal, not decided: where an item has no owner field and its ARN is a field
of the item, the account part of that ARN names the owner. An AWS-managed policy has
`aws` there, so `run.py` marks it as the service provider's. `score.py` does not report
this mark; it counts owners only for types with an owner field.

Checked without AWS, by a one-off script: the plan yields the two calls with those
parameters, and the owner is read as expected from five made-up ARNs.

### Measured in the sandbox: the run

`run32`, in us-east-1 under the scan role, whose policy held only the 258 actions the
plans name. No fixture stack was made: the one plan that changed needs none, and the
billed fixtures would have proven nothing new. The role came from a stack holding the
role alone, without the deny on a fixture bucket that makes one refusal on purpose.

| | Result |
| --- | --- |
| Plans run | 166; 25 types returned a resource |
| Refusals for missing permission | None |
| `ListPolicies` calls for `AWS::IAM::ManagedPolicy` | 2, both `ok` |
| Records of that type | 29: 8 the account's own, 21 AWS-managed |
| The 21 AWS-managed | Each has `AttachmentCount` above 0 and is marked as the service provider's |
| Reads on the 29 | `GetPolicy`, `ListEntitiesForPolicy` and `GetPolicyVersion` answered for every one |
| Derived IDs | `resource_id.py` on the run: 2 children encoded with `disco:` and decoded back; none of 121 provider-issued IDs starts with `disco:` |

2 of the 8 own policies were the scan role's own. The account has 6 without them.

Not proven by this run: the two `accepts_arn` hints. The plans they produce equal those
of the sixteenth pass, where the MicroVM image read was measured; no network connector
has ever existed in a run.

### Measured in the sandbox: the three checks

Read-only calls under the `sandbox` profile. Raw output is in
`findings/raw/checks-2026-12-06/`.

**`iam:ListPolicies` with `OnlyAttached`: works.**

| Call | Policies returned |
| --- | --- |
| `Scope=Local` | 6, all attached |
| `Scope=AWS` | 1,644, of which 21 have `AttachmentCount` above 0 |
| `Scope=AWS`, `OnlyAttached=true` | 21, the same 21 |
| `Scope=All`, `OnlyAttached=true` | 27: the 6 and the 21 |
| `Scope=AWS`, `PolicyUsageFilter=PermissionsBoundary` | 1,644 |

The last row shows that `PolicyUsageFilter` does not filter to policies in use as a
boundary. Not tested: whether `OnlyAttached` returns a policy used only as a permissions
boundary. No policy in the account is used that way.

**`s3:ListBuckets` filtered by `BucketRegion`: works, with one condition.** The call
must be sent to the Region the filter names. Sent to us-east-1 with
`BucketRegion=us-west-2`, AWS answers `InvalidArgument`: "Requests with bucket-region
specified must be made to the corresponding regional endpoint". Sent to each of 17
Regions with its own name, 16 calls returned no bucket and us-east-2 returned 1, the
account's only bucket. The unfiltered call returned that bucket from us-east-1 and from
us-west-2. A filtered item carries a `BucketRegion` field; an unfiltered one does not.
A scan unit per Region already sends each call to its own Region, so the decided plan
fits.

**A filter for the account's own custom RDS engine versions: there is none.** The API
model lists five filters for `DescribeDBEngineVersions`: parameter group family, engine,
engine mode, engine version and status. None is about the owner. Measured in us-east-1:
960 engine versions, 1,631 with `IncludeAll`; 123 of them are of three
`custom-sqlserver` engines, 41 each. None of the 123 has a `CreateTime`, an ARN, a
manifest, an installation bucket or a KMS key, so all are versions AWS offers. The four
`custom-oracle` engine names in the API model were refused as "Unrecognized engine
name". By the user's rule, custom engine versions are a known gap. Inferred, not
tested: an own version would carry `DBEngineVersionArn` and `CreateTime`, which could
tell it apart on the client side. The account has none, and making one needs licensed
installation media.

### What is left

- The five rows of the table above this section. The bucket plan can now be changed.
- A sandbox run of the `GetNetworkConnector` read against a real network connector.

## Eighteenth pass: the five remaining decisions, a full fixture run, and the network connector

Done on December 6, 2026 in the user's time zone; the sandbox calls ran between 03:03
and about 03:40 UTC on December 7, 2026. The user asked for it that evening, in answer
to a question: bring all five decisions of the table above into the spike and run the
full pass with the billed fixtures. Two more answers of the same round are applied: the
owner of an item with no owner field comes from its ARN by a hint per type, not by a
general rule; and where no list filter says that a provider-owned item is in use, the
item is kept only when a recorded resource refers to it.

### Result (measured, static)

188 plans, 166 with no miss, 1 known gap, 20 parts and 1 same resource, as before. Five
plans changed and no other: the managed policy, the bucket, the Multi-Region Access
Point and its policy, and the custom engine version. 54 hints in 22 kinds, 20 of them
in use. `check_hints.py`: 54 hints tested, none idle.

| Decision | What the spike does now | Hint |
| --- | --- | --- |
| The owner comes from the ARN by a hint per type | The managed policy plan carries `owner_in_arn`. Without the hint the ARN is not consulted | New kind `owner_in_arn`, 1 hint |
| Buckets are listed per Region | `ListBuckets` is sent with `BucketRegion` set to the Region of the scan unit | `list_input_value` with the value `{"scan_unit": "Region"}`, a new form of an existing kind |
| A Multi-Region Access Point is asked once per account, in us-west-2 | Its plan has scope `global` and every call of it goes to us-west-2. Its policy, a child, is asked where its parent is asked; that is a rule, not a hint | New kind `call_region`, 1 hint |
| The account's own custom engine versions | An engine version is kept only when it carries `DBEngineVersionArn` | New kind `only_items_with`, 1 hint. Not proven: see below |
| A provider-owned item is recorded only when in use | After all plans ran, an item the account does not own is dropped unless the list call was narrowed by a hint, or a record of another type holds its ResourceId or unique ID as a whole value | None |
| `ManagedBy` | The record's `managed_by` is empty, `ServiceProvider` or `OtherAccount`. A 12-digit owner that is not the scanned account gives `OtherAccount` | None |

The names of the three kinds and the `scan_unit` form are mine. Two details of the
in-use rule were mine and the user accepted them on December 7, 2026: a hinted list
filter is taken to mean that the list already returns only what is in use, and a
reference counts only as a whole value, so an identifier inside a longer string, such as
a policy document, is not seen. Measured in this pass, for scale: of 36 references the
fixture template declares, 29 are whole values in the record, 6 sit inside a longer
value and 1 is not in the record.

`run.py` got an offline check of these rules with made-up records before any call; it
lives in the session's scratch folder and is not kept.

### The fixtures

The main stack of `make_stack.py`, with the Client VPN resources, and one addition: a
gateway endpoint for S3. AWS's page says "There is no additional charge for using
gateway endpoints", and that the endpoint adds a route to S3's prefix list, which AWS
owns, to each route table chosen ([AWS](https://docs.aws.amazon.com/vpc/latest/privatelink/gateway-endpoints.html),
read by a subagent on December 6, 2026). That route is the stack's one reference to a
provider-owned item. Beside it, `mrap_stack.json` in us-west-2 and the new
`network_connector_stack.json` in us-east-1. The Client VPN certificate was made as in
the seventh pass: a two-day certificate, the issuer key deleted before the import and
the server key after it.

The network connector was created with no Elastic IP. AWS's Lambda pricing page names
no charge for a connector; its guide says only a connector's Elastic IP addresses are
charged by the hour (both read by a subagent on December 6, 2026; no AWS page says
outright that a connector is free). CloudFormation reported it created in under five
minutes and deleted in under one.

### Measured in the sandbox

Three scans under the scan role with `--max-items 30`: `run33` and `run34` in us-east-1,
the second a repeat, and `run-west6` in us-west-2. Scores are in `run33-score.out`.

- **The run.** 166 plans ran in each scan. In us-east-1, 62 types returned a resource
  and 303 reads answered. Two reads were refused, both expected: the one the role denies
  on purpose, and `GetFunctionScalingConfig` for a version with no capacity provider,
  which AWS answers as a denial (see "Each row of the generation table"). Every one of the 62 types
  has an ARN or a whole child identifier, and all 22 child types that returned a
  resource are identified. Of 181 resources read in both us-east-1 scans, 170 were
  identical; the 11 differences are in paths already known to move.
- **Buckets per Region.** The us-east-1 scan listed the 2 fixture buckets, both with
  `BucketRegion` us-east-1. The us-west-2 scan listed none. For the first time the score
  finds no type that the endpoint rule calls regional and that returns the same
  resources in both Regions.
- **Multi-Region Access Point.** Both scans listed the access point and its policy,
  because both ask in us-west-2. In a real scan the plan runs once per account.
- **Prefix lists.** 16 AWS-owned prefix lists were listed in each Region. In us-east-1
  one was kept, the S3 list that the fixture route table's route names, and 15 were
  dropped. In us-west-2, where nothing refers to one, all 16 were dropped.
- **IAM policies.** 33 were listed and 30 read, the cap. Of the 30, 9 are the account's
  and 21 are AWS-managed, each marked `ServiceProvider` and kept because the list call
  was narrowed. All 21 were also found by the reference rule, as a whole value in a
  record of another type. So on this account the reference rule alone would have kept
  them.
- **Custom engine versions.** 0 listed. The same call returned 960 versions that AWS
  offers on December 6, 2026, so the hint removes them. Whether it keeps an own version
  is not tested: the sandbox has none.
- **The network connector.** 1 listed. `GetNetworkConnector` given the connector's ARN
  answered, and so did the tags call. The hint `accepts_arn` for that input is proven.
- **`OtherAccount`.** No item of another account was returned, so the mark has not been
  seen live.

Not run again: the Cloud Control cross-check. `score.py` was given the folder of an
older probe, and its block of the score is to be ignored.

### An own permissions boundary is returned by `OnlyAttached`

Measured at 23:39 UTC on December 6, 2026, before this pass. One role was created in
the sandbox with the AWS-managed policy `AmazonS3ReadOnlyAccess` as its permissions
boundary and nothing attached. Four times in 40 seconds, `ListPolicies` with `Scope=AWS`
and `OnlyAttached=true` returned 22 policies, that policy among them, with
`AttachmentCount` 0 and `PermissionsBoundaryUsageCount` 1. With `PolicyUsageFilter` added,
`PermissionsBoundary` returned that 1 policy and `PermissionsPolicy` the other 21. So the
two-call plan misses no AWS-managed policy that is in use. The role was deleted and is
gone. Raw output: `findings/raw/checks-2026-12-06/boundary-*`.

### What the documentation says about an own custom engine version

Read by a subagent on December 6, 2026, from AWS's pages; I did not read them myself.

- AWS's sample outputs for a version the customer created carry `DBEngineVersionArn` and
  `CreateTime`, for RDS Custom for Oracle
  ([AWS](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/custom-cev.create.html))
  and for RDS Custom for SQL Server
  ([AWS](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/custom-viewing-sqlserver.html)).
- `DBEngineMediaType` is not a safe mark. In the SQL Server sample the customer's own
  version has the value "AWS Provided", because its image used AWS's SQL Server media.
- No filter lists only the customer's versions. AWS's own examples filter on the client.
- The cheapest real one is RDS for SQL Server Developer Edition, engine
  `sqlserver-dev-ee`: two files from Microsoft in an S3 bucket and one call, with no KMS
  key, image or instance, and 15 to 30 minutes to become available
  ([AWS](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/sqlserver-dev-edition.creating-cev.html)).
  AWS publishes no full sample output for that engine. No AWS page says whether a custom
  engine version has a charge of its own.

Measured, by me: none of the 1,631 versions AWS offers in us-east-1 has
`DBEngineVersionArn` (seventeenth pass). So the hint `only_items_with` rests on AWS's
samples for the own side, and on a measurement for the other. The user first asked for
it to be proven with a real one, and decided on December 7, 2026, with the above in
front of them, that the hint stays marked not proven and that no version is made to
test it. The first scan of an account that has one proves or disproves it.

### What is left

- An own custom engine version, to prove the hint. Decided on December 7, 2026: none is
  made for the test.
- An item of another customer's account, to see `OtherAccount`. Seen on December 9, 2026
  with a second account; see the twentieth pass.
- A 12-digit account of AWS's own would be marked `OtherAccount`. No case is known.
  In the nineteenth pass a hint could name such an account; the twentieth pass replaced
  the hint with the list of known accounts.
- A reference that sits inside a longer string does not keep a provider-owned item.

## Nineteenth pass: two hint kinds by the user's decision, and the CDK database measured

December 7, 2026, offline. No AWS call was made. The user answered ten questions about
proposals of mine, eight on December 7 and two by December 9, 2026. Four of the answers
changed the spike or asked for a measurement.

### Two kinds (measured, static)

| Decision of December 7, 2026 | What the spike does now |
| --- | --- |
| The scan-unit form of a list hint is a kind of its own. I had recommended keeping the form | New kind `list_input_from_scan_unit`: per type, a list input and the fact of the scan unit it takes. The one hint moved there from `list_input_value`: `AWS::S3::Bucket` sends the unit's Region as `BucketRegion`. `list_input_value` takes plain values and sets of values only |
| A hint kind names the accounts that belong to the provider. I had recommended waiting for a real case | New kind `provider_accounts`: per type, a list of 12-digit account IDs. `run.py` marks an item one of them owns `ServiceProvider`, where it would have marked it `OtherAccount`. No hint of the kind is written. Removed in the twentieth pass |
| The names `accepts_arn`, `owner_in_arn`, `call_region` and `only_items_with` | Accepted as working names; they may change in the Go rewrite |
| Names of the two new kinds | Chosen by the user from two pairs I offered |

- `hints.json` holds the same 54 hints, now in 24 kinds, 21 of them in use.
  `list_input_value` has 4.
- The generated plans are byte for byte those of the eighteenth pass (`cmp` of
  `findings/raw/spike/plans.json` against `plans-pass18.json`). So the live run of
  03:24 UTC on December 7, 2026 still stands for every plan, the bucket plan included.
- `check_hints.py`: 54 hints tested, none idle.
- `check_runner_rules.py`: passes. With the new owner rule taken out of a copy of
  `run.py`, it fails.
- Tried by hand with trial hint files, offline: a `provider_accounts` hint for a type
  with an owner field changes that one plan and no other; the generator stops for a
  value that is not a 12-digit ID, for an empty list, for a type where nothing names the
  owner, and for a scan-unit fact that does not exist.
- 37 planned types have an owner field. Not looked for: an account of AWS's own that owns
  an item of any of them.

### The CDK database against the hints (measured, offline)

The doc's source map held the CDK service-spec database as a candidate input since
December 3, 2026, and the spike never read it. The user asked for a measurement before
deciding. `scripts/cdk_vs_hints.py` compares the database with `hints.json`, the plans
and the IAM Service Reference. The database is version 0.1.239 of the npm package
`@aws-cdk/aws-service-spec`, the version pinned on December 3, 2026 (SHA-256 of the
archive `417abc96266d791dea34ce8a6039e9a683c9d744b07c34d08165758c1e417d7b`). The output is
in `findings/raw/cdk-vs-hints-2026-12-07.txt`.

"Answered" means the database holds the value the hint gives.

| Hints | Count | Answered | Why |
| --- | --- | --- | --- |
| `iam_resource` | 8 | 7 | The type's ARN template equals the ARN format of the hinted IAM resource and of no other in the service. `AWS::EC2::TransitGatewayNetworkFunctionAttachment` has no template |
| `field_for` | 15 | 0 | The database names the parts of an ARN as the Service Reference does, so the 10 hints that rename a part stay. 6 hints feed call inputs, which the database does not hold. One hint does both |
| `belongs_to` | 5 | 1 | `AWS::Lambda::LayerVersionPermission` relates to the layer version only. `AWS::EC2::VPCGatewayAttachment` relates to three types; the other three relate to none |
| `more_parents`, `parent_field` | 2 | 0 | The database relates the Lambda resource policy to no type, and holds no field of an API answer |
| The other 16 kinds | 24 | 0 | Each states a fact about an API call or its answer. The database holds no API data |
| All | 54 | 8 | |

- The known gap stays: its list call needs a certificate of ACM, a service outside the
  scan.
- 186 of the 188 planned types are in the database. The two that are not are the merged
  types, whose names are not CloudFormation type names.
- Of the 58 ResourceIds built from an ARN format of the Service Reference, the template
  has the same ARN for 55, there is no template for 2, and it differs for 1:
  `AWS::EC2::Snapshot`, where the template has the account and the Service Reference
  leaves it empty. Not tested: which is right.
- For the 21 types the spike found no ARN for, the database has no template either.
- Not measured: whether a general rule built on the database would be right for the
  types that need no hint today, beyond the ARN comparison.

**Decided by the user by December 9, 2026:** the database is a cross-check only. The 8
hints stay, as a stated exception to the rule that a hint is used only when no published
metadata gives the fact.

## Twentieth pass: the list of known accounts replaces the hint kind `provider_accounts`

December 9, 2026, offline. No AWS call was made. The user pointed to the community list
at https://github.com/fwdcloudsec/known_aws_accounts as a source that could help or
replace the hint kind added in the nineteenth pass.

### What the list holds (measured)

Read at commit `226d4f276a8269436ae2b53b5276c99063ea9ff3` of November 10, 2026, the head
of `main` on December 9, 2026. SHA-256 of `accounts.yaml`:
`db1c2ffb314759c09a823f3cf868eb0609a0af5be162ed425a9f579577897e39`. The licence is
Apache-2.0. The copy is in `inputs/known_aws_accounts/`.

- 249 entries with 538 account IDs. No ID is under two names. Each entry has a name, a
  list of accounts and, for 236 of them, at least one source URL.
- 13 entries with 213 account IDs carry `type: aws`, the list's mark for an account of
  AWS itself: GuardDuty (two entries), CloudTrail, Redshift (two entries), ELB logs, API
  Gateway, the EKS registries, Marketplace, Billing, Commerce Analytics Service, the IP
  address range notifications, and one more. All 13 have a source.
- The mark is not clean. The entry "Praetorian Chariot" carries it and cites that
  vendor's own documentation. "AWS Log Delivery Service" does not carry it.
- 2 entries are switched off (`enabled: false`), which the list's readme calls
  deprecated. One of them is "AWS Log Delivery Service".
- The readme says volunteers keep the list, and that it does not claim an account is
  safe. The commit before November 10, 2026 is of June 26, 2026.

### The list against the sandbox runs (measured)

- None of the 13 AWS entries names one of the six services the spike scans.
- In the fixture run of December 7, 2026 (`findings/raw/spike/run33/`) six 12-digit
  numbers other than the scanned account appear: four on network interfaces, under
  `RequesterId`, `IpOwnerId` or `InstanceOwnerId`, and two inside principals of role
  trust policies. The list holds none of the six. Inferred, not verified: the four on
  network interfaces are accounts AWS runs.
- 32 saved records have a 12-digit owner, all the scanned account's, and one has the
  owner `AWS`. So no record's mark changes with the list.
- 38 planned types have an owner: 37 by an owner field and 1 by the account part of its
  ARN.

### What the user decided on December 9, 2026, and what the spike does

I had recommended keeping the hint kind and citing the list as a cross-check, because it
matched none of the six accounts seen. The user decided otherwise.

| Decision | What the spike does now |
| --- | --- |
| The list replaces the hint kind `provider_accounts` | The kind is gone from `generate.py` and `hints.json`. `hints.json` holds the same 54 hints in 23 kinds, 21 in use |
| Every entry is read, not only the AWS ones | `make_known_accounts.py` writes `findings/raw/spike/known-accounts.json`: 536 accounts, each with the entry's name and whether the entry is marked as AWS's own (213 are) |
| The account-to-name association is kept | `generate.py` copies that table into the plans file under `known_accounts`. `run.py` writes `owner_account_name`, the list's name for the owning account, on each record; it is empty where the list has no name |
| Switched-off entries do not count | The 2 entries are left out |
| An item a vendor's account from the list owns is marked `OtherAccount`, and the name says who it is. I had first leaned towards `ServiceProvider` for every listed account, and changed my view once the name was kept | `run.py` gives `ServiceProvider` only for an account the list marks as AWS's own |
| In the product the record gets two fields, named by the user: `OwnerAccountId`, filled only when another 12-digit account owns the item, and `OwnerAccountName`, the list's name for that account | The spike's record keys are `owner_account_id` and `owner_account_name` |
| Where the owner is an account disco has scanned, a reader sees that account's `SubAccountName`, looked up when shown, even when the list has a name | Not in the spike: it has no core |
| A mark or a name that changes for an unchanged resource is updated in place and is not a recorded change | Not in the spike |
| The plugin embeds the list as one table for the provider. The pin moves at each plugin release, and the diff is not reviewed. I had recommended a review | The spike keeps the table in the plans file |
| The list is taken as it is, with no corrections, and the wrongly marked entry is reported upstream | Reported on December 9, 2026 under the user's GitHub login, after the user approved the text: https://github.com/fwdcloudsec/known_aws_accounts/issues/92 |

- `run.py` marks an item `ServiceProvider` when its owner is an account the list marks
  as AWS's own, for every type. The mark is no longer per type.
- `make_known_accounts.py` reads only the line forms the file uses and stops, naming the
  line, at any other. Python's standard library reads no YAML. Its output equals what
  PyYAML reads from the same file (checked once, by hand). It stops when one account is
  under two names.
- The generated plans equal those of the eighteenth pass (compared as data; the plans
  file now also holds the table). `run.py` refuses a plans file without the table.
- `check_hints.py`: 54 hints tested, none idle. `check_refusals.py` passes.
- `check_runner_rules.py` passes: an AWS-marked account gives `ServiceProvider` by owner
  field and by ARN, a vendor's gives `OtherAccount`, `owner_account_name` carries the name, and
  `owner_account_id` is set only for another 12-digit account. It fails with the owner
  rule taken out of a copy of `run.py`, with the name made empty, and with the rule that
  empties the owner's ID taken out.
- Not tested: any of this against a real item. No saved record has an owner the list
  holds.

### A candidate for a live test, searched offline

The user asked for an offline search before anything is created. No AWS call was made.

- Under today's plans no item can be owned by a listed account. 38 planned types name
  an owner. The lists of two of them, `AWS::EC2::Snapshot` and `AWS::EC2::FpgaImage`,
  could return a publisher's items, and the hint `list_input_value` restricts both to
  the account's own. For the other 36, inferred, another account owns an item only when
  it shares the item with the scanned account.
- A real case would be the snapshot of a public machine image that a volume was restored
  from. Measured in the plans file: the list holds the image accounts of Canonical,
  Red Hat and AWS Marketplace (the last one marked as AWS's own); it does not hold the
  one Amazon Linux image account I tried. From memory, not checked: the owner of such a
  snapshot is the publisher's account.
- In the run of December 7, 2026 no saved volume names a snapshot.

### Read by ID what another record names (decided December 9, 2026; static and made-up records)

After the search the user decided that such a snapshot is read. I had proposed a new
hint kind; the user asked why a hint was needed and why not list everything and keep
what is related. Listing everything stays the rule for small lists. For snapshots it
means 96,324 items in 59 seconds in one Region (measured on December 3 and 4, 2026).
The user chose the read by ID, as a general rule with no hint.

- `generate.py`, `plan_read_by_id`: where every list input is a fixed value, the
  ResourceId is built from one item field, and the list call takes a list of strings
  under that field's name plus `s`, the plan's list gets `by_id`. Two plans get it:
  `AWS::EC2::Snapshot` (`SnapshotIds`) and `AWS::EC2::FpgaImage` (`FpgaImageIds`).
  Apart from that key the plans equal those of the eighteenth pass.
- `run.py`, `read_named`: after the in-use rule, it collects the IDs that records of
  other types hold as the whole value of a property with the ID field's own name, drops
  the ones the list returned, and makes the list call once per ID without the fixed
  inputs. What comes back is recorded with `in_use` set to `named by another record`.
  The records file counts the IDs named and the IDs read.
- One ID per call, so that an ID that no longer exists cannot fail the others.
- `check_runner_rules.py`: a listed ID is not asked again, a value under another
  property name or inside a text is not an ID, an ID the call does not return is
  counted, and the item read gets its mark, owner ID and owner name. It fails when
  the listed IDs are not dropped and when every property name counts.

### The read by ID against AWS (measured at 11:43 UTC on December 9, 2026)

The user approved the test and chose the `sandbox` profile over recreating the scan
role. Everything ran in us-east-1. Raw output is in
`findings/raw/spike/snapshot-probe/` and `findings/raw/spike/run35/`.

| Step | Result |
| --- | --- |
| `ec2 describe-images` for Canonical's public Ubuntu 24.04 images | 30 images; the newest, of December 5, 2026, has one snapshot of 8 GiB |
| `ec2 describe-snapshots` with that snapshot's ID | 1 item in 0.8 seconds; its owner is in the list of known accounts as Canonical |
| The same with a second, made-up ID | The whole call fails: `InvalidSnapshotID.Malformed`. The made-up ID alone fails the same way |
| `ec2 describe-snapshots` with a `snapshot-id` filter holding both IDs | 1 item in 0.8 seconds. The made-up ID alone: 0 items, no error |
| `ec2 create-volume` from the snapshot, gp3, tagged | One 8 GiB volume, the only thing created |
| `run.py` with a plans file holding the volume and snapshot plans, `run35` | 1 volume listed, and it names the snapshot. 0 snapshots listed as the account's own. 1 ID named, 1 read |
| The snapshot's record | `managed_by` is `OtherAccount`, `owner_account_id` equals the item's `OwnerId`, `owner_account_name` is `Canonical`, `in_use` is `named by another record`. The ResourceId is the ARN with an empty account part, as the plan builds it |
| Calls of the scan | 2 `DescribeSnapshots`, 1 `DescribeVolumes`, 2 `DescribeVolumeAttribute`; all answered |
| `ec2 delete-volume`, then `ec2 describe-volumes` | `InvalidVolume.NotFound`; no volume with the spike's tag is left. The volume existed for 41 seconds |

- This is the first `OtherAccount` mark seen live.
- One bad ID fails a whole call, so one ID per call stays. A filter would take all IDs
  in one call, but a filter's name is not in the API model, so it would need a hint.
- AWS reports the owner alias `amazon` for this snapshot, though its owner is the
  account the list names Canonical. Not looked into.
- `DescribeVolumeAttribute` was not in the list of calls I put to the user; it is the
  volume plan's read and is read-only.
- Not tested in this run, and tested later the same day (next section): an owner the
  list marks as AWS's own, an FPGA image that another record names, and the ID of a
  deleted snapshot.

### The three untested cases (measured 12:15 to 12:21 UTC on December 9, 2026)

The user asked for them ("Test the untested"). Everything ran in us-east-1 under
`--profile sandbox`. Raw output is in `findings/raw/spike/untested-probe/`,
`findings/raw/spike/run36/`, `run37/` and `run38-fpga/`.

Created, and deleted within three minutes (12:18:02 to 12:20:51 UTC): three gp3 volumes
of 1, 1 and 20 GiB and one snapshot of the account's own. I did not put
`ec2 create-snapshot` and `ec2 delete-snapshot` to the user before calling them.

**An owner the list marks as AWS's own.**

| Step | Result |
| --- | --- |
| `ec2 describe-snapshots --owner-ids` with all 213 accounts the list marks as AWS's own | 2,039 snapshots, every one owned by the account the list names "EKS ECR Repositories" |
| `ec2 describe-fpga-images --owners` with the same 213 | 0 images |
| A volume made from one of those snapshots (20 GiB), then `run.py`, `run37` | The snapshot is read by ID. `managed_by` is `ServiceProvider`, `owner_account_id` equals the item's `OwnerId`, `owner_account_name` is `EKS ECR Repositories` |

This is the first `ServiceProvider` mark that came from the list in a run against AWS.

**The ID of a deleted snapshot.** A snapshot of the account's own was made, a volume was
made from it, and the snapshot was deleted. The volume still names it.

| Step | Result |
| --- | --- |
| `ec2 describe-snapshots --snapshot-ids` with the deleted ID | Fails: `InvalidSnapshot.NotFound` |
| The same with a readable ID beside it | The whole call fails with the same code |
| A `snapshot-id` filter holding both | 1 item, no error |
| `run.py`, `run37` | 2 IDs named, 1 read. The deleted one is counted as named and not returned, and its call is counted under `InvalidSnapshot.NotFound` |
| Snapshots that public Marketplace images name, 31 tried from 429 images | All 31: `InvalidSnapshot.NotFound`. The images belong to one of the two accounts the list names "Marketplace"; every one of the 400 sampled without a name filter carries a product code |

- The same code answers for a snapshot that is gone and for one that exists and the
  caller may not see. A named ID that cannot be read is an ordinary state of an account,
  not a failed scan.
- **Decided by the user on December 9, 2026**: a named ID that answers as not found is
  not an error. The scan stays complete, the record that names the ID keeps it, no
  record is stored for the item, and the scan counts such IDs. A denied or throttled
  read stays an error. Not designed: how the plugin knows which error codes mean not
  found. The runner counts every named ID that was not returned, whatever the error
  code, so it does not yet tell the two kinds apart.
- `InvalidSnapshotID.Malformed` for the made-up ID earlier that day is a different case:
  AWS refused the ID's form, though the ID differed from a real one in four characters.
  The next section says why.

**A bug this run found in `run.py`.** A volume made from no snapshot carries an empty
`SnapshotId`. The runner took the empty text for a named ID and asked AWS for it
(`run36`: one call answered `InvalidParameterValue`). `values_under` now leaves out empty
text. `check_runner_rules.py` has the case, failed before the fix and passes after it;
`run37` made no such call.

**An FPGA image that another record names.**

| Step | Result |
| --- | --- |
| Search of the EC2 API model (`2016-11-15`) for the outputs of every EC2 plan's list call and reads | No output holds a field named `FpgaImageId`, outside the FPGA image plan's own. Plans of other services were not searched |
| `ec2 describe-fpga-images --owners amazon` | 40 public images in 5.9 seconds, all owned by one account. The list does not hold it |
| The FPGA image plan run for real, with a made-up record that names one of the 40, `run38-fpga` | 0 own images listed, 1 named, 1 read. `managed_by` is `OtherAccount`, `owner_account_id` equals the item's `OwnerId`, `owner_account_name` is empty. The ResourceId carries the owner's account |

- **The rule's FPGA half cannot fire from today's plans**: no EC2 plan returns a record
  that names an FPGA image. The rule is general and costs one key on the plan; it does
  nothing for this type until a plan appears that names one.
- **The expected cost of the list, now seen on a real item**: AWS's own public FPGA
  images are marked `OtherAccount` with no name, because the list does not hold their
  owner.
- **`OwnerAlias` is no substitute.** AWS reports the alias `amazon` on all three items
  read that day: the snapshot whose owner the list names Canonical, the snapshot whose
  owner the list marks as AWS's own, and the FPGA image whose owner the list does not
  hold. Using the alias would mark a vendor's item as AWS's.
- **Decided by the user on December 9, 2026**: the list stays the only source of the
  mark, and the FPGA account is reported to the list's repository. A public source for
  it: AWS's FPGA development kit,
  `https://github.com/aws/aws-fpga/blob/e023d3b325a1c2215f30a16d7865322daa820929/hdk/docs/AWS_CLI_FPGA_Commands.md`
  (copy in `inputs/aws-fpga/`), shows the account as `OwnerId` beside
  `"OwnerAlias": "amazon"` in sample output for "the public AFIs generated from the
  example CLs in the HDK". The page does not say in words whose account it is. The
  account was not in the list's `main` branch on December 9, 2026, and no issue or pull
  request there named it. Reported that day under the user's GitHub login, after the
  user approved the text: https://github.com/fwdcloudsec/known_aws_accounts/issues/93

`check_hints.py` was rerun after the read-by-ID rule went into `generate.py`: 54 hints
tested, none idle.

### Why a made-up snapshot ID is "malformed" (measured on December 9, 2026)

The user asked why an ID of the right shape answers `InvalidSnapshotID.Malformed` and
not `InvalidSnapshot.NotFound`. Conclusion: **EC2 checks more than the shape. About
half of all 17-character IDs that start with `0` pass the check, and no other
17-character ID does.** An ID that AWS issued always passes, so a record can only name
IDs that pass. What the check computes is not known.

Measured with `ec2 describe-snapshots --snapshot-ids`, one ID per call, 749 calls, all
read-only, under `--profile sandbox`. Raw output: `findings/raw/spike/malformed-probe/`.

| IDs asked for | Not found | Malformed |
| --- | --- | --- |
| A deleted snapshot of the account's own | 1 | 0 |
| 8 characters after `snap-`, random, 10 IDs | 10 | 0 |
| 9 to 16 characters, random, 6 IDs of each length | 0 | 48 |
| 18 characters, 1 ID | 0 | 1 |
| 17 characters, random, 240 IDs | 12 | 228 |
| of them, the 17 that start with `0` | 12 | 5 |
| 17 characters, random after a leading `0`, 60 IDs | 32 | 28 |
| A real ID with its first character changed, all 15 other values | 0 | 15 |
| A real ID with one of its other 16 characters changed, all 15 other values of each | 114 | 126 |

- The answer belongs to the text of the ID. 40 of the IDs, asked again in us-east-1 and
  in us-west-2, gave the same answer 40 times of 40 in each Region.
- Only two lengths pass: 8 and 17. Every 8-character ID tried passes.
- A 17-character ID must start with `0`.
- Past that, about half pass: 158 of the 317 IDs that start with `0` (the last three
  rows that apply, added up). Each of the 16 later characters matters: for every one of
  them, between 4 and 10 of the 15 other values pass.
- Inferred: the check is not a parity or XOR sum over the characters. For a sum of that
  kind, the changes that pass at one position would be closed under XOR, and at no
  position are they.
- A guess: the 16 characters are an encoded number, and half of all numbers decode to
  something EC2 accepts. Nothing measured tells an encoding from a check bit.
- Not found in AWS's documentation: two web searches on December 9, 2026 returned the
  EC2 error code pages and nothing that describes the check.
- An ID in upper case answers `InvalidParameterValue`.
- For disco: `InvalidSnapshot.NotFound` is the code for a named ID that is gone or
  hidden. `InvalidSnapshotID.Malformed` cannot come from an ID that a record names, so
  it stays an error. Only snapshot IDs were tried.

### Items that another customer's account shares (measured 12:50 to 14:37 UTC on December 9, 2026)

The user gave access to a second account of their own, a development account with
important resources in it, on the condition that nothing
existing there is replaced or changed and that everything made is removed. The user
chose the plan in which that account owns the shared items and the sandbox is scanned,
so that nothing existing in it is read. Everything ran in us-east-1. Raw output is in
`findings/raw/spike/second-account/`, `findings/raw/spike/run39/`, `run40/` and
`run41/`.

Created in the second account, all new and tagged: a 1 GiB volume, a snapshot of it, an
empty managed prefix list, and a share of that prefix list in AWS RAM (Resource Access
Manager). The snapshot was shared with the sandbox account by
`ec2 modify-snapshot-attribute` on that snapshot. Created in the sandbox: a volume made
from the shared snapshot and, for the last run, a VPC and a security group with one
inbound rule that names the shared prefix list. The user approved the VPC and the group
separately, after declining a command that would have made them unasked.

| Step | Result |
| --- | --- |
| The RAM share, made for an account outside any shared organization setting | One invitation arrived in the sandbox as `PENDING`; after `ram accept-resource-share-invitation` the prefix list was visible there at the first try |
| `run.py` with the volume, snapshot and prefix list plans, `run39` | The shared snapshot is read by ID: `managed_by` is `OtherAccount`, `owner_account_id` is the second account, `owner_account_name` is empty, `OwnerAlias` is absent |
| The same run, prefix lists | 17 listed, all of another owner (AWS's and the shared one), and all 17 dropped as not in use. `run40` repeated this |
| `run.py` with the security group plan added and the group in place, `run41` | 17 listed, 16 dropped, 1 kept: the shared prefix list, `in_use` is `referenced`, `managed_by` is `OtherAccount`, `owner_account_id` is the second account, `owner_account_name` is empty. Its ResourceId is the ARN AWS returned, which carries the owner's account. `GetManagedPrefixListEntries` on it answered |

- **Both ways an item of another customer's account can reach a record are now seen
  live**: read by ID because a record names it, and returned by a plain list call and
  kept because a record uses it. Both carry the owner's ID and no name, as decided for
  an owner the list does not hold and disco has not scanned.
- **The rule that keeps only items in use applies to shared items too.** A prefix list
  that another account shares, and that nothing in the scanned account uses, is not
  recorded. That follows the decision of December 6, 2026; this is the first time it
  was seen for an item of another customer.
- Not tested in this run, and tested later the same day (next section): the decision
  that a scanned account's own name is shown for an owner disco has scanned.
- A mistake of mine: the first command for the security group tested for a default VPC
  and went on when there was none. Nothing was created by it; the scan it then ran is
  `run40`.

Cleanup, checked by ID in the second account at 14:37 UTC: the volume answers
`InvalidVolume.NotFound`, the snapshot `InvalidSnapshot.NotFound`, the prefix list
`InvalidPrefixListID.NotFound`, and the share has the status `DELETED`. AWS RAM goes on
showing a deleted share for a while in both accounts; that cannot be removed. In the
sandbox no volume, security group or VPC with the spike's tag is left. The fixtures of
the second account existed for 1 hour 47 minutes, most of it while two questions waited
for the user; the plan had been minutes.

### A scanned account's own name as the owner's name (measured on December 9, 2026)

The user asked for the one case left: an owner that disco has scanned shows that
account's own name. Conclusion: **it works on the stored records of the shared items.
With the second account scanned, both show its name as the owner's; without it, both
show none.**

What was added to the spike:

- `run.py` saves the scanned account's name in `scope.json`, as `account_name`. When
  the name cannot be read it saves the error code as `account_name_unread` and scans on.
- `show_owners.py` is the reader. It takes the folder of one run, and the folders of the
  runs whose accounts count as scanned, and writes the owner's name to show for each
  record that another account owns. A scanned account's name wins over the name in the
  list of known accounts; a scanned account whose name could not be read keeps the
  list's name. The name is looked up when shown and is not written into the record.
- `check_show_owners.py` tests the reader on made-up records, and
  `check_runner_rules.py` tests the reading of the name and of a refusal. Each fails
  when its rule is removed.

**Where the name comes from.** The doc did not say. Three read-only calls were tried in
both accounts:

| Call | Sandbox | Second account |
| --- | --- | --- |
| `account get-account-information` | A name | A name |
| `iam list-account-aliases` | 1 alias | No alias |
| `organizations describe-account` | `AccessDeniedException` | `AccessDeniedException` |

Decided by the user that day: `SubAccountName` on AWS is the name the Account
Management API returns (`account:GetAccountInformation`). I had proposed it. Not
checked: whether AWS's `ReadOnlyAccess` policy allows that action.

**The run.** The second account was scanned with a plans file that holds no plan
(`run42-scope-` followed by the second account's profile name), so the scan made two calls there, both about the account
itself: `sts get-caller-identity` and `account get-account-information`. It read no
resource and created nothing. The sandbox was scanned the same way
(`run42-scope-sandbox`). The records shown are those of `run41`, the scan of the sandbox
earlier that day.

| `show_owners.py` on the records of `run41` | Result |
| --- | --- |
| Scanned accounts: the sandbox only | 2 records that another account owns, the shared snapshot and the shared prefix list. Name shown: none, for both |
| Scanned accounts: the sandbox and the second account | The same 2 records. Name shown: the second account's own name, for both, marked as coming from a scanned account |

- Tested on made-up records only: a scanned account's name winning over a name in the
  list. No account of the user's is in the list.
- Tested on a made-up answer only: a refused name call. Both accounts allowed it.
- Not designed: which commands and exports show the looked-up name.
- Raw output: `findings/raw/spike/account-name/`, `run41-owners.json` and
  `run41-owners-none-scanned.json` in `findings/raw/spike/`. They hold account names.

### Pull requests for the two upstream issues (December 10, 2026)

The user asked for an adversarial review of issues 92 and 93 and for pull requests
"accordingly". A subagent was told to refute both. It could refute neither. I checked
each fact below myself before putting it in a pull request; "inferred" marks what stays
unproven.

Issue 92, the Praetorian Chariot entry marked `type: 'aws'`:

- Measured: commit `87aafe0` of the list (June 4, 2024, pull request 28) removed 14
  `type: 'aws'` lines, among them those of Vanta, Drata, Canonical and MongoDB Atlas,
  and gave the header its present wording. So the maintainers have already made this
  correction once.
- Measured: pull request 87, which added the entry, has no comment and one approval
  with no text.
- Measured: the entry's source URL now answers 307 to the help centre's home page, which
  does not show the ID. A Wayback Machine copy of August 14, 2026 shows the ID as the
  principal of a cross-account role. The pull request leaves `source` alone and offers
  the archived URL.
- Pull request: https://github.com/fwdcloudsec/known_aws_accounts/pull/94 (one line
  deleted).

Issue 93, the owner of the public Amazon FPGA images:

- Measured: a second AWS repository, `aws/aws-emulator-evaluation-suite`, holds a
  response marked as recorded in us-west-2 (`wire/ec2/describe-fpga-images.json` at
  commit `5861b92`). All 20 images in it have the owner `095707098027` and the alias
  `amazon`.
- Measured: the EC2 API Reference for `DescribeFpgaImages` gives the owner alias the
  valid values `amazon` and `aws-marketplace`. For machine images it says the aliases
  come from "an Amazon-maintained list"; no such sentence was found for FPGA images.
- Inferred: a customer cannot set the alias `amazon` on an FPGA image.
- Not checked: whether the GovCloud or China partitions use another owner account.
- Pull request: https://github.com/fwdcloudsec/known_aws_accounts/pull/95 (one entry
  added, as issue 93 proposed it).

Both were opened under the user's GitHub login from a new fork, with commits that carry
the login and its GitHub no-reply address. The repository's validation (`validate.sh`)
needs `yq` and `check-jsonschema`, which this machine lacks, so it was not run. A script
of my own applied the rules of `schema.json` and the repeated-ID rule to both changed
files and found no fault; it found five in a file with planted faults. The repository's
workflow had not started on either pull request when I read them back.

**Merged, and the pin moved (December 10 and 11, 2026).** A maintainer merged both
pull requests at 23:19 UTC on December 10, 2026, with no comment, and the repository's
workflow passed on each merge commit. On December 11, 2026 I moved the spike's pin:

- `inputs/known_aws_accounts/` now holds the list at commit
  `0fb0065655d629bf6d057c604e80c891c9d902ba`, the merge of pull request 95, with a
  `PIN.txt`. The copy at the old pin is `inputs/known_aws_accounts-226d4f2/`.
- Measured: `accounts.yaml` differs from the old pin by exactly the two changes, one
  line removed and four added.

| | Old pin `226d4f2` | New pin `0fb0065` |
| --- | --- | --- |
| Entries | 249 | 250 |
| Account IDs | 538 | 539 |
| Entries read (not switched off) | 247 | 248 |
| Account IDs read | 536 | 537 |
| Entries marked as AWS's own, and their IDs | 13 and 213 | 13 and 213 |

- `make_known_accounts.py` and `generate.py` were run again with the commands in
  `findings/raw/spike/generate-command.txt`. Measured: the plans and the hints in the new
  `plans.json` equal the old ones; only the table differs. The old files are kept as
  `plans-pin-226d4f2.json` and `known-accounts-pin-226d4f2.json` in `findings/raw/spike/`.
- In the table, the vendor's account went from AWS's own to not, and the FPGA image
  owner is new, marked AWS's own, with the name `AWS FPGA public images`.
- Measured offline, with a one-off script that was not kept: the owner rule of `run.py`,
  applied again to the saved record of `run38-fpga`, gives `OtherAccount` and no name
  under the old table, and `ServiceProvider` with that name under the new one. This is
  not a new scan: the record itself was saved on December 9, 2026 under the old pin.
- `check_refusals.py`, `check_runner_rules.py`, `check_show_owners.py` and
  `check_tags.py` pass. `check_hints.py` was not rerun: the plans and hints are equal to
  those it last passed on.
- Counts and run results earlier in this write-up are those of the old pin, as dated.

### What the user decided on December 10 and 11, 2026, and what was measured for it

The user asked for a question on every open item. The answers are in the doc (revision
659), each where its subject stands: "Provider plugin code structure" for the review of
parts 1 to 3 and the five gaps, and the AWS source map for the known accounts. In short:

- A catalog entry names the collectors whose units must finish first, and the core
  orders the units. The core applies the in-use rule at the end of a scan, on records
  the plugin marks. One hand-written collector, for Service Quotas, is the single
  exception to "no resource collector is written by hand".
- The looked-up owner name shows everywhere an owner is shown. "Not found" is sorted
  like the error of any other read. The contract version does not move. A read by ID
  that nothing can trigger is kept and reported as idle.
- Parts 1 to 3: every proposal was accepted as written except one. The generator may
  import third-party libraries (I had proposed the standard library only).
- Every edge is `References` for now (`findings/relationship-types.md`).

**Name and zone (measured on December 10, 2026, offline).** Script
`measure_name_zone.py`; output `findings/raw/spike/name-zone-measure.json`; inputs
`findings/raw/spike/plans.json` and botocore 1.44.18. It looked at the 167 plans that
have a list call and are not part of another type, and only at the listed item's shape.

| Zone data in the listed item | Plans |
| --- | --- |
| One text member `AvailabilityZone` at the top | 12 |
| One, nested in a structure (`Placement.AvailabilityZone`, EC2 instance) | 1 |
| A list of zones that is not inside a list of items | 6 |
| Zones only inside lists of items | 5 |
| None | 143 |

- No read's answer adds a zone member.
- The fork's script puts the last two rows in one class of 11; I split them by reading
  its per-plan output.

| Where a name could come from | Plans |
| --- | --- |
| A member `Name` | 11 |
| The type's noun plus `Name` (`FunctionName`) | 16 |
| The list call's noun plus `Name`, where neither of the above exists | 2 |
| Only the `Name` tag (the plan has a tags path) | 106, of which 83 are EC2 types |
| Nothing | 32 |

- None of the 29 members is the ResourceId's own field.
- "The one member ending in `Name`" was dropped: about 10 of its 16 picks were wrong (my
  judgement from the names), for example `LogGroupName` for a flow log.
- A step for `...Identifier` members would name 7 RDS types (measured the same day with
  a one-off script that was not kept). The user declined it.
- Not measured: how often resources carry a `Name` tag; name members inside reads'
  answers; the 21 plans without a list call.

Decided: `ResourceName` is the member `Name`, else the type's noun plus `Name`, else the
list call's noun plus `Name`, else the `Name` tag, else empty. `AvailabilityZone`
follows FOCUS: the values of the item's text members, and lists of text, whose names end
in `AvailabilityZone` or `AvailabilityZones` and that are not inside a list of items;
exactly one distinct value fills the field, none or several leave it empty. The spike
applies neither rule yet.

**What FOCUS says about zones (read on December 11, 2026).** FOCUS 1.5,
`specification/datasets/cost_and_usage/columns/availabilityzone.md` at the tag `v1.5`:
the column is a string, feature level Recommended, nulls allowed, and "MUST be null when
a charge is not specific to an availability zone". A FOCUS row is a charge, not a
resource, and the text says nothing about a resource in several zones. Its supporting
notes list Microsoft's cost data as having no zone column. I had told the user that all
three providers in the doc have zones; that was true of the concept and wrong about what
their billing data carries.

**Global or regional (researched on December 10, 2026, offline).** Inputs saved under
`inputs/aws-sdk-go-v2/` and `inputs/api-models-aws-compare/`, each with a `PIN.txt`.

- Measured: `aws/aws-sdk-go-v2` at the tag `release-2026-12-09` (commit `d1ff4f4`) holds
  457 Smithy models in `codegen/sdk-codegen/aws-models/`. All ten API services of the
  spike's plans are there; botocore's `s3control` is `s3-control.json`.
- Inferred from the commit order (model update, endpoints update, regeneration, release):
  the model at a module tag's commit is the one that module was built from.
- Measured: no trait of a Smithy model says global or regional. The SDK's
  `endpoints.json` does: IAM has `"isRegionalized": false` and
  `"partitionEndpoint": "aws-global"`. It gives the spike's answer for all six services.
- Measured on 28 models: guessing from the model ("no endpoint URL uses the Region")
  agrees with that flag on 21, and reading the model's endpoint tests agrees on 20. Both
  are right for the 10 models in scope.
- Decided: the generator reads the SDK's `endpoints.json` at the SDK version `go.mod`
  pins. Still needed: the `call_region` hint for Multi-Region Access Points.
- Measured on December 11, 2026 on the same ten models: operations marked read-only are
  39 in `lambda`, 9, 11 and 9 in the three other Lambda models, 8 in `rds`, and none in
  the other five.

**The name call under `ReadOnlyAccess` (read on December 10, 2026).** AWS's reference
page for the policy, version 193, edited on December 9, 2026, lists
`account:GetAccountInformation`.

### Parents and children in the plans (measured December 11, 2026)

Measured for part 6 of the doc's "Provider plugin code structure", with
`measure_parents.py` on the plans of the new pin; output
`findings/raw/spike/parents-measure.txt`.

- 188 plans, 167 with a scope. 32 plans take a list input from a parent's item; 31 of
  them have a scope. The one without, `AWS::EC2::IPAMPoolCidr`, is recorded as part of
  its parent.
- Pairs of child and parent among the 31: both regional in 37, both global in 1, none
  mixed. So no plan tests what a regional child of a global parent must wait for.
- No cycle. The longest chain is two parents deep. Two plans have more than one parent
  type: `AWS::EC2::TransitGatewayAttachmentNatConfiguration` and
  `AWS::Lambda::ResourcePolicy`. Every parent type has a plan.
- Read in the code, not measured: `generate.py` does not work out which types can name
  an item that is read by ID. `run.py` searches every saved record after the run
  (`named_ids`). The user decided on a static rule for it in the review of part 6: every
  type whose listed item or read answer can hold a text member with the ID field's own
  name. Built later the same day: `generate.py` writes the list as `named_by` in each
  read by ID (`plan_named_by`, `can_name`, `Operation.holds_text_member`) and prints the
  reads by ID that nothing can name; `run.py` (`named_ids`) searches only the records of
  the listed types. The regenerated `plans.json` equals the one before apart from
  `named_by`. `check_named_by.py` passes; `check_runner_rules.py` passes, and fails with
  the rule switched off in a copy of `run.py`. `check_hints.py`: 54 hints tested, none
  idle, 51 seconds. `check_refusals.py`, `check_show_owners.py` and `check_tags.py` pass.
  The generator's own list agrees with `measure_can_name.py`, which works it out by
  other code.
- Measured for that rule with `measure_can_name.py`; output
  `findings/raw/spike/read-by-id-can-name.txt`: of the 167 plans with a scope, 3 can
  hold a `SnapshotId` (`AWS::EC2::EC2Fleet`, `AWS::EC2::SpotFleet`, `AWS::EC2::Volume`)
  and none can hold an `FpgaImageId`.
- Measured the same day: one run of `generate.py` takes 0.9 seconds and writes the same
  bytes as the kept `plans.json`. The Go SDK's repository has a release tag on 17 days
  of October 2026 and 20 days of November 2026.

### What a committed recording would have published (measured December 12, 2026)

The doc planned to commit sandbox responses and replay them in CI. Before the user
dropped that plan, I scanned the saved records of all 49 spike runs under
`findings/raw/spike/` offline, with a one-off script that was not kept. It printed counts
and AWS property names only; the output is `findings/raw/spike/recording-contents-scan.txt`.
The records are decoded items from this folder's sandbox, not HTTP bodies, and hold no
request or response headers.

| Kind of value | Values | Most under |
| --- | --- | --- |
| The scanned account's ID | 7,733 | `Arn`, `OwnerId`, `Policy`, tag `Value` |
| Other 12-digit numbers | 986 | `OwnerId`, `Arn`, `AWS` |
| Account IDs on the known-accounts list | 43 | `OwnerId` |
| Email addresses | 179 | `UserName` (84), `Arn` (76), `Policy` (19) |
| Public IPv4 addresses | 2,374 | `Cidr` (2,350), `PublicIp` (12), `GroupIpAddress` (12) |
| MAC addresses | 47 | `MacAddress` |
| IAM unique IDs | 3,134 | `RoleId`, `PolicyId`, `GroupId` |
| Access key IDs, signed URLs | 0 | |

Of 287 planned calls, 16 have a path the API model marks sensitive.

What followed, all on December 12, 2026. The user asked why anything but a secret would
be replaced. I had recommended replacing account IDs because I carried this folder's
rule over to the product's repository; AWS's page says account IDs "are not considered
secret, sensitive, or confidential information" (read by a subagent, not by me:
https://docs.aws.amazon.com/accounts/latest/reference/manage-acct-identifiers.html).
The user then asked why sandbox results are committed at all, and decided that none
are: a live sandbox scan runs on a schedule and before each release, and pull-request
CI tests generated code on made-up data.

### Open items closed on December 12, 2026

The user said to close more of the doc's open items before build step 1. Each decision
below was put to the user as a question. Raw output is in `findings/raw/spike/`.

**Null, absent and empty in the Go SDK (measured).** `poc/go-sdk-probe/` is throwaway
Go. It hands the AWS SDK for Go v2 made-up HTTP answers through its `HTTPClient`
option and calls nothing at AWS. The user gave permission to build and run it.
Versions: SDK core 1.49.1, KMS 1.64.1, Lambda 1.120.1, EC2 1.354.0, IAM 1.71.0,
S3 1.118.1. Output: `go-sdk-null-probe.txt`.

| Protocol, operation, member | Null | Absent | Empty |
| --- | --- | --- | --- |
| JSON 1.1, KMS `DescribeKey`, text | nil | nil | set, 0 characters |
| JSON 1.1, KMS `DescribeKey`, list | not tried | nil | a list of 0 |
| REST JSON, Lambda `GetFunctionConfiguration`, text | nil | nil | set, 0 characters |
| REST JSON, Lambda `GetFunctionConfiguration`, list | nil | nil | a list of 0 |
| EC2 query, `DescribeVolumes`, list | no null in XML | nil | a list of 0 |
| Query, IAM `ListRoles`, list | no null in XML | nil | a list of 0 |
| Query, IAM `ListRoles`, text | no null in XML | nil | set, 0 characters |
| REST XML, S3 `GetBucketTagging`, list | no null in XML | nil | a list of 0 |

- So a plugin built on this SDK cannot tell null from absent, and it can tell empty
  from absent. One member was tried per row.
- Decided by the user: the generated code leaves a nil member out of `Properties` and
  writes empty text and empty lists. The doc's part 3 already said so; its "not
  tested" line is now tested.
- The saved Python scans could not have shown a null. `measure_saved_runs.py` found
  none in 5,598 records, and botocore's JSON parser keeps a member only
  `if raw_value is not None` (read in `inputs/botocore/botocore/parsers.py`).

**Saved records: size and list order (measured with `measure_saved_runs.py`).** 5,598
records of 86 types, from every saved scan. A record is taken as compact JSON of the
listed item and the reads. Output: `saved-runs-measure.txt`.

| What | Result |
| --- | --- |
| Record size | Median 973 bytes, mean 3,369, 99th percentile 103,487 |
| Largest | 158,343 bytes, an IAM managed policy. Next: an RDS parameter group, 125,760 bytes; a custom RDS engine version, 13,990 |
| List paths compared between scans of the same resource, same elements | 149 paths, 6,495 comparisons |
| Paths whose order changed | 2, both the `Service` principals of an IAM role's trust policy: in the listed item and in the `GetRole` read, 9 of 21 comparisons each |

- The sandbox is small. The sizes are a floor, and `MaxRecordBytes` is not set from
  them. 16 MiB is about 100 times the largest record seen.
- The reordered list is a set, so the core's sort is right for it. Not checked:
  whether the saved scans hold any list the doc expects to be ordered.

**The `ResourceName` and `AvailabilityZone` rules are in the spike.** `generate.py`
writes `name` and `zone` into each plan; `run.py` fills `resource_name` and
`availability_zone` on each record; `check_runner_rules.py` has 17 assertions for the
two functions. The plans are otherwise equal to before (compared). Counts by plan are
those of December 10 and 11, 2026: 29 from a member, 106 from the Name tag, 32 from
nothing; 19 plans have a zone member the rule reads. Applied to the saved records with
`measure_name_zone_records.py`, each resource once, as last seen
(`name-zone-records.txt`):

| Rule | Types that returned a resource | Resources | With a value |
| --- | --- | --- | --- |
| Name from a member | 19 | 368 | 365 |
| Name from the Name tag | 34 | 385 | 9 |
| No source for a name | 30 | 191 | 0 |
| One zone | 7 | 127 | 60: every network interface, subnet, volume and DB instance |
| Zone member present, no value | | | 67: every snapshot and both Client VPN types |

- No resource had several zones. Few sandbox resources carry a Name tag, so the tag
  figure says little about a real account.
- Record files of two types have no plan today and were left out:
  `AWS::EC2::SecurityGroupEgress` and `AWS::EC2::SecurityGroupIngress`, 17 each. Inferred:
  they come from scans made before those types were merged into the security group rule.

**The deny-list of secret reads, narrowed by the user.** I had recommended adding
`s3:GetDataAccess` and `kms:GetParametersForImport`. The user asked why any secret
read is blocked when secrets are redacted, since a changed checksum is worth seeing.
That was right on three counts, and my recommendation was weak:

- The doc's redaction marker keeps an 8-bit checksum, so a blocked call loses a signal
  the design wants.
- The two operations need inputs that are not resource IDs (measured in the model:
  `Target` and `Permission`; `WrappingAlgorithm` and `WrappingKeySpec`). No rule could
  plan them, so the entries would have blocked nothing.
- The entry for `lambda:GetLayerVersion` was at odds with the decision of December 3,
  2026 on `lambda:GetFunction`: call it, do not save the link.

Two reasons to block survive redaction, and the user accepted both as the new rule:
an operation that mints a new secret on each call (a new checksum every scan, and a
live credential left behind), and an operation whose answer is a stored secret's value
where another planned call already shows the change (a grant on the scan role that
redaction does not limit, for no added signal).

| Measured with `measure_deny_candidates.py` (`deny-candidates.txt`) | Count |
| --- | --- |
| Operations of the six services | 1,669 |
| Answer may hold a secret: a path the model marks sensitive, a member named like a secret, or documentation that says presigned | 164 |
| Kept out as a write by the Service Reference | 98 |
| Kept out as data plane by the Service Reference | 2 |
| No IAM action of that name | 14 |
| On the deny-list at the time | 2 |
| Left | 48: the model marks the secret paths in 33; 15 match by name only |

- The 15 name-only matches read as settings, IDs and ARNs. I judged that from the
  names and did not check each operation.
- Done in the spike: `deny.json` has no secret-read entry; `hints.json` has a second
  `not_saved` hint (`Content.Location` of `lambda:GetLayerVersion`). 56 hints;
  `check_hints.py` found none idle, in 54 seconds.
- For some hours that day the spike also had a hint of a kind `secret_path`, which
  marked `UserData` of `ec2:DescribeInstanceAttribute` as secret. The user decided
  against it; see "User data is not a secret path" below. What was measured for it
  stands: the model marks no path of `DescribeInstanceAttribute` sensitive, and a
  general rule was measured first with `measure_secret_names.py`
  (`secret-names-rule.txt`): treating as secret every member whose name the service's
  model marks sensitive elsewhere adds 176 paths in 264 planned calls, 128 of them
  `Value` (EC2 tag values among them) and 43 `Description`, to catch this one.
- Plans changed: two. `AWS::EC2::Instance` gains the read `DescribeInstanceAttribute`
  and `AWS::Lambda::LayerVersion` gains `GetLayerVersion`. Two IAM actions are added.
- No rule plans `ec2:GetPasswordData` or `lambda:GetLayerVersionByArn`: no
  CloudFormation handler names them.
- The instance read was planned once per value of its `Attribute` input, 16 calls per
  instance. The next two points changed that.

**A read made once per value keeps only the values worth asking (decided by the
user).** I had proposed a hint naming 4 values. Asked about it, I measured a general
rule first: keep only the values named like an answer member that the listed item
lacks. The user chose the rule.

| Plan and read | Values | Kept by the rule |
| --- | --- | --- |
| `AWS::EC2::Instance`, `DescribeInstanceAttribute` | 16 | 4: `userData`, `disableApiTermination`, `disableApiStop`, `instanceInitiatedShutdownBehavior` |
| `AWS::EC2::Volume`, `DescribeVolumeAttribute` | 2 | 2 |
| `AWS::EC2::VPC`, `DescribeVpcAttribute` | 3 | 3 |

- These are the only three reads of this shape in the plans.
- `generate.py` has the rule as `values_worth_asking`. It writes the dropped values
  into the plan, prints them, and stops when it would keep none.
- `check_value_rule.py` tests the rule on made-up names and the three reads above. It
  failed on the plans from before the rule.
- Risk, stated to the user: a value named differently from its answer member is
  dropped. For the instance that is right by the data: `kernel`, `ramdisk`,
  `blockDeviceMapping` and `groupSet` are dropped, and the listed item holds
  `KernelId`, `RamdiskId`, `BlockDeviceMappings` and `SecurityGroups`.

**User data is not a secret path (decided by the user).** The user asked why user data
counts as sensitive, when well-designed user data should hold a secret, and whether I
proposed to redact the whole value or to scan it. I had built whole-value redaction
without weighing it against scanning.

- Decided: an instance's user data is stored as returned, which is base64 text, and
  scanned like any other value. No hint.
- Measured in the EC2 model of botocore 1.44.18: the text shape `SensitiveUserData` is
  `{"type": "string", "sensitive": true}`, and the answers of
  `DescribeLaunchTemplateVersions`, `GetLaunchTemplateData`,
  `DescribeSpotFleetRequests` and `DescribeSpotInstanceRequests` hold it. The
  `UserData` of `DescribeInstanceAttribute` is a plain `AttributeValue`. 22 of the
  model's 4,613 shapes carry the mark. From memory, not checked: the mark is Smithy's
  sensitive trait, which is about keeping a value out of logs.
- First decided: those four follow the instance, by a hint of a new kind,
  `not_secret`, that cleared the model's mark. The spike had one such hint, for spot
  fleet requests.
- Then decided, replacing that, in the user's words: "Stick with what AWS's model
  marks in all places". No hint adds or clears a mark. User data is redacted whole
  where the model marks it and stored and scanned where it does not. A consequence I
  had stated just before: the same script is hidden on a launch template and readable
  on the instance it launched.
- Done in the spike: the `secret_path` hint, the `not_secret` hint and the code of
  both are removed. 55 hints of 21 kinds, none idle. The plan for spot fleets marks
  the path sensitive again; the instance read marks none.
- Not checked: whether the scanner finds a secret inside base64 text. A subagent read
  the Betterleaks README; it does not say. I had recommended decoding in the plugin
  first; the user chose to store as returned.
- Read by a subagent on AWS's page for user data: "User data must be base64-encoded",
  and "User data is limited to 16 KB, in raw form". The page does not say whether
  secrets belong in user data; my belief that AWS warns against it is from memory.
- Not tested against a real resource: `run45-deny-narrowed` listed no instance and no
  layer, so neither new read was made.

**Reads that write (measured in the sandbox).** `run43-writes`: 166 plans, 207 calls,
19:48:29 to 19:49:11 UTC, us-east-1. Then `aws cloudtrail lookup-events` for that
window, once for events marked not read-only and once for read-only ones, the second
as the control that CloudTrail saw the scan at all. The user allowed the lookup; the
control lookup was my addition.

| CloudTrail events in the window | By this session | By anyone else |
| --- | --- | --- |
| Marked read-only | 227 | 1 |
| Marked not read-only | 0 | 0 |

- So no call of the scan changed the account in a way CloudTrail logs as a management
  event, and the reads-that-write list stays empty for the six services.
- Limits: one account, one Region, 42 seconds; data events are not in the event
  history; a read that writes only in some state of the account would not show.

**Throttling (tried, not answered).** `run44-throttle-c4`, `-c16`, `-c64`: the scan
with `--max-attempts 1`, a setting added to `run.py` that day so a throttled call shows
as its error code, and `--max-items 1000`.

| Plans at once | Calls | Seconds | Calls a second | Throttled |
| --- | --- | --- | --- | --- |
| 4 | 353 | 78.1 | 4.5 | 0 |
| 16 | 353 | 69.3 | 5.1 | 0 |
| 64 | 353 | 69.8 | 5.1 | 0 |

The runner starts one AWS CLI process per call and makes the reads of one type one
after another, so the rate does not rise with the setting. Nothing was throttled at 5
calls a second, which says nothing about a Go plugin. I did not build a burst test:
the user had allowed the scan at three settings, not a run made to provoke throttling.

**The `RevisionId` of a function's own policy (measured in the sandbox).** Fixture,
shown to the user first: a role trusted by Lambda with no policy, a function with a
two-line handler that was never invoked, one permission statement. I also read the
function's configuration before and after, which the shown list did not name.

| After the function's description changed | Result |
| --- | --- |
| Policy `RevisionId` | Same |
| Policy document | Same |
| Function's own `RevisionId` | Changed |
| Policy `RevisionId` equal to the function's | No, before and after |

One function, one change. The path is already left out of the hash by the `volatile`
hint, so nothing changes in the plans.

**AWS's terms for the copied inputs (read by a subagent, not by me).** Neither the
Service Reference page nor the CloudFormation schema page states a licence for the
files. The AWS Site Terms (last updated June 4, 2025) and the AWS Intellectual
Property License (last updated October 27, 2025) restrict copying in general terms and
do not name these files. Not read: the AWS Customer Agreement, which defines "AWS
Content". Decided by the user: no copy is committed; the lock holds URL, fetch date
and SHA-256, and a private store holds the copies.

### The four other accounts on network interfaces

The user asked for a web lookup. One standard web search per ID on December 9, 2026
found no page that names any of the four. They sit on the interfaces of a transit
gateway attachment and of a Client VPN endpoint, and on one plain interface. That AWS
runs them stays inferred. The IDs are in `findings/raw/` only.

On December 10, 2026 the user chose a deeper search: 16 extended web searches and 4
GitHub code searches, which sent the four IDs to those two services. No page says that
any of the four is AWS's. None is in `fwdcloudsec/known_aws_accounts`,
`rupertbg/aws-public-account-ids` or cloudmapper's `vendor_accounts.yaml`.

- The account on the plain interface, in `RequesterId`: inferred to be the account
  CloudFormation acts through in us-east-1. Two public test files read (in
  `cloud-custodian/cloud-custodian` and `nanalakshmanan/AwsApiActionDemo`) show the same
  ID as the requester of us-east-1 instances that carry CloudFormation tags, in accounts
  that are not that ID.
- The account on the transit gateway attachment's interface, in `RequesterId`: inferred
  to be the transit gateway service's requester in us-east-1. Two `batfish/batfish` test
  files show it on transit gateway interfaces of two different customer accounts.
- The two accounts on the Client VPN interfaces: nothing found.
- AWS's API reference says `requesterId` is "The alias or AWS account ID of the principal
  or service that created the network interface". Nothing was found on which account
  requests these interfaces, or whether it differs by Region.
- Raw output and the log: `findings/raw/spike/four-accounts-search/`.

### What the replacement costs (inferred)

- An account AWS runs that the list lacks is marked `OtherAccount`, and no hint can
  correct it any more. Today that would be each of the four accounts seen on network
  interfaces, if a planned type's owner field ever carried one.
- A wrong `type: aws` in the list becomes a wrong `ServiceProvider`. One such entry
  existed at the pin of December 9, 2026; the list's maintainers corrected it on
  December 10, 2026, and I know of none at the pin of December 11, 2026.
- The plans file grows by the table: 536 accounts with names.
- With no review of the diff at a release, a wrong entry is found only by the list's
  maintainers or by a reader.

## Not tested

- 2 of the 27 child plans against a real resource: the local gateway route (it needs
  Outposts hardware) and the SQL standby instance (it needs licensed SQL Server
  instances).
- `Moved`, against any provider. No AWS case is known.
- A child following a replaced parent under the decided plans. See the sixth pass.
- Two route table announcements over one peering, for the propagation's key.
- A scanned account's name winning over a name in the list of known accounts, on a
  real account. It is tested on made-up records; no account of the user's is listed.
- Capabilities by Region and the SSM parameters, as sources for skipping a scan unit in
  a Region that lacks the service. Decided on December 7, 2026: settled when the plugin
  runtime is built. The CDK database was measured in the nineteenth pass.
- The list of known accounts against a real item: no saved record has an owner the list
  holds. The hint kind `provider_accounts` was removed in the twentieth pass.
- An FPGA image named by a real record: no EC2 plan returns one. The read by ID of an
  FPGA image was run against AWS with a made-up record that names it.
- 1 known gap (9 plans had no usable list call before the eighth pass).
- For the transit gateway attachment's NAT configuration, a run in which more than one
  parent type has a resource. For the Lambda resource policy the eleventh pass ran it
  with three.
- Whether any planned call, other than `GetResourcePolicy`, needs an IAM action that is
  not its own name. See the eleventh pass.
- A wider set of fixtures. 60 types returned a resource in the seventh pass, and 55 in
  the eighth, which ran without the Client VPN fixtures.
- The reads that the eighth pass planned for Lambda runtimes, against a real resource.
  Those for capacity providers and MicroVM images ran on December 5, 2026, and the one
  for a network connector in the eighteenth pass.
- Whether a capacity provider launches no instance for the whole life of a function
  whose minimum is 0. Checked once, before version 1 was published.
- The tags path of an IPAM pool, an application status check and an RDS integration,
  against a real resource. See the sixteenth pass.
- Sensitive members other than the Lambda environment with a real value in them.
- The Smithy models as input.

## Left in the account

One AWS-managed KMS key, which cannot be deleted and has no charge (see the sixth pass
below). Everything else is gone. The fixture stack was created and deleted once per
pass, and the scan role with it.

- After the fixture of December 12, 2026, at about 19:56 UTC, for under two minutes: one role
  and one Lambda function were created and deleted. Checked afterwards: the function answers
  `ResourceNotFoundException` and the role `NoSuchEntity`.

- After the second-account test of 12:50 to 14:37 UTC on December 9, 2026: nothing with
  the spike's tag is left in the sandbox, and each of the four things made in the
  second account answers as not found or deleted. A deleted RAM share stays listed
  for a while in both accounts.
- After the tests of 12:15 to 12:21 UTC on December 9, 2026: three volumes and one
  snapshot were created and deleted. Checked at 12:20:51 UTC: no volume and no snapshot
  with the spike's tag is left, and the account owns no snapshot at all.
- After the twentieth pass: the one test volume was created at 11:43 UTC on December 9,
  2026 and deleted 41 seconds later. Checked afterwards: `InvalidVolume.NotFound` for
  it, and no volume with the spike's tag is left. No stack and no role was created.
- After the eighteenth pass everything was gone at 03:41 UTC on December 7, 2026. The
  main stack existed from 03:04 to about 03:40 UTC, with its transit gateway attachment
  and Client VPN association, which are billed by the hour; the network connector stack
  and the access point stack from 03:17 to 03:28 UTC. Checked afterwards: no stack in
  us-east-1 or us-west-2, no scan role, no network connector, no Multi-Region Access
  Point, no transit gateway, Client VPN endpoint or VPC endpoint, no certificate in
  Certificate Manager, 1 bucket and 6 own policies as before. Deleted by hand: the
  imported certificate, and two service-linked roles the pass caused,
  `AWSServiceRoleForClientVPN` and `AWSServiceRoleForLambda`; the account has 13
  service-linked roles again. The certificate's two key files were deleted from the
  scratch folder during set-up. The boundary test role of 23:39 UTC on December 6 was
  deleted in the same minute.
- **A leftover of the fourteenth pass, found and deleted in the eighteenth.** The log
  group `/aws/rds/proxy/discospikeproxy`, 637 bytes, had outlived the RDS proxy stack of
  December 5, 2026. The entry for that pass below says nothing of the spike was left;
  that was wrong, because my check then did not look at log groups. It was deleted at
  03:41 UTC on December 7, 2026.
- After the seventeenth pass the stack holding the scan role alone was gone at 22:58 UTC
  on December 6, 2026; it had existed from 22:56 UTC. Checked afterwards: no stack is
  left in us-east-1, the scan role does not exist, and the account has
  its 6 own policies again. No fixture was created in this pass. A first try to create
  the stack was refused by CloudFormation before anything was made, because my template
  still named a fixture bucket.
- After the sixteenth pass the access point stack, the capacity provider stack and the
  stack holding the scan role alone were gone at 18:04 UTC on December 5, 2026. The
  same three stacks of the failed first try had been deleted at about 17:21 UTC.
  Checked afterwards: no stack of the spike, scan role, function, capacity provider,
  access point, instance, fixture VPC, bucket, role or log group of the spike is left.
  Deleted by hand again: two empty log groups, one per capacity provider, and the
  service-linked role `AWSServiceRoleForLambda`. The account has 13 service-linked
  roles again.
- After the measurements that followed the fifteenth pass everything was gone at 16:59
  UTC on December 5, 2026: the endpoint, the revision and the MicroVM image (deleted by
  direct calls), the two object versions in the code bucket, and the three stacks.
  Checked afterwards: no stack of the spike, scan role, function, web function, capacity
  provider, MicroVM image, instance, fixture VPC, bucket or role of the spike is left.
  Two things outlived the stacks and were deleted by hand: the capacity provider's log
  group, which was empty, and the service-linked role `AWSServiceRoleForLambda`, which
  the first capacity provider had caused at 16:40 UTC. The account has 13 service-linked
  roles again.
- After the fifteenth pass the web function stack, the Lambda stack and the stack
  holding the scan role alone were gone at 01:16 UTC on December 5, 2026. Checked afterwards: no
  stack of the spike, scan role, function or web function is left, and the account has
  the same 13 service-linked roles.
- After the fourteenth pass all four stacks were gone at 00:53 UTC on December 5, 2026:
  the RDS proxy stack, the web function stack, the Lambda stack and the stack holding
  the scan role alone. The proxy and its `db.t4g.micro` instance existed from 00:22 to
  about 00:53. Checked afterwards: no stack of the spike, scan role, function, web
  function, proxy, RDS instance, subnet group, secret or fixture VPC is left. The pass
  caused the service-linked role `AWSServiceRoleForRDS`, which I deleted; the account
  has the same 13 service-linked roles as before the pass.
- After the thirteenth pass, on December 4, 2026, the Lambda fixture stack and the stack
  holding the scan role alone were deleted. Checked afterwards: no stack of the spike,
  no scan role and no function is left in us-east-1.
- After the eleventh pass, on December 4, 2026, the Lambda test stack and the stack
  holding the scan role alone were deleted. Checked afterwards: no stack of the spike,
  no scan role and no function is left in us-east-1.
- After the ninth pass the stack was gone at 15:55 UTC on December 4, 2026. It was
  created at 15:24, and the same checks found nothing left. The transit gateway
  attachment existed for about 30 minutes, 20 of them spent waiting for the scan role.
- After the eighth pass both stacks were gone at 15:15 UTC on December 4, 2026: the
  fixture stack in us-east-1, created at 14:58, and the access point stack in us-west-2.
  Checked afterwards: no access point, transit gateway, attachment, route server,
  bucket, function, network performance subscription or scan role of the spike is left.
  The transit gateway attachment existed for about 15 minutes.
- After the fourth pass `describe-stacks` reported the stack gone at 00:36 UTC on
  December 4, 2026. Its transit gateway VPC attachment, billed by the hour, existed for
  about 15 minutes.
- After the fifth pass the stack was gone at 11:54 UTC the same day, and the IAM and RDS
  fixtures made outside the stack were deleted. The attachment existed for under 15
  minutes.
- After the sixth pass the stack and the Cloud WAN core network were gone at 13:18 UTC.
  Checked afterwards: no stack, global network, core network, transit gateway, policy
  table, route server, RDS instance, RDS-managed secret or bucket of the spike is left.
  - The core network, billed at about $0.50 an hour with part hours rounded up, existed
    from 12:04 to 13:18. A bug in my first teardown script cost about 25 minutes of
    that: its wait loops read only the last line of an AWS error, never saw
    "not found", and ran to their time limits. I replaced it when the user asked whether
    the teardown was still running.
  - The RDS instance (db.t4g.micro) was created at 12:31 and its deletion started at
    12:43; the transit gateway attachment existed for about 70 minutes.
  - The count of KMS keys the scan lists went from 7 to 8 when the RDS instance was
    created with a password AWS manages. That is an AWS-managed key. I did not check
    which one.
- After the seventh pass the stack was gone at 14:05 UTC. It existed for 27 minutes,
  with a Client VPN subnet association (about $0.10 an hour) and a transit gateway
  attachment in it. The layer version and the imported certificate are deleted; Certificate
  Manager lists no certificate in the Region, and no key file is left in the scratch
  folder. Checked afterwards: no Client VPN endpoint, transit gateway, route server or
  layer is left. The pass also caused the service-linked role
  `AWSServiceRoleForClientVPN`, which I deleted.
- Each pass with a transit gateway attachment made AWS create the service-linked role
  `AWSServiceRoleForVPCTransitGateway`; the sixth pass also caused
  `AWSServiceRoleForRDS`, `AWSServiceRoleForNetworkManager` and
  `AWSServiceRoleForNetworkManagerCloudWAN`. I deleted them each time, and the account's
  service-linked roles are the same 12 as before the fifth pass.
