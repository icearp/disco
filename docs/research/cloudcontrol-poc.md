# Cloud Control runtime PoC

Run on December 3, 2026 in a sandbox account. Cloud Control is the AWS API that reads
any CloudFormation resource type through two calls: `ListResources` (which resources of a
type exist) and `GetResource` (one resource's properties). The PoC asks how those calls
behave, to test the proposal to generate the AWS package from the CloudFormation
registry schemas.

Every figure is measured unless a line says "inferred" or "not tested". Raw output is in
`findings/raw/cloudcontrol/`, which is not committed.

## How it was run

- A CloudFormation stack of free test resources, `poc/cloudcontrol/fixtures.yaml`, was
  created in us-east-1 and deleted at the end.
- `poc/cloudcontrol/make_type_list.py` listed the 1,834 types Cloud Control serves and
  put each in a class, from the schema archive and the registry listing.
- `poc/cloudcontrol/probe.py` ran `aws cloudcontrol list-resources` and `get-resource`
  through the AWS CLI 2.34.15, each call once, with the CLI's own retries switched off.
- `scripts/cloudcontrol_poc_stats.py` counted the results.

| Run | Types | Region | Calls in flight | Identity |
| --- | --- | --- | --- | --- |
| First pass | all 1,834 | us-east-1 | 4 | admin role |
| Second pass | the 93 that returned resources | us-east-1 | 4 | admin role |
| Throttling | the 190 of the six first-milestone services | us-east-1 | 16, then 32 | admin role |
| Second Region | the same 190 | us-west-2 | 4 | admin role |
| Unavailable types | 10 that Capabilities by Region marks Unavailable | us-west-1 | 2 | admin role |
| Restricted | S3 buckets, SNS topics, SQS queues | us-east-1 | 1 | a role with three permissions denied |

128 of the 1,834 types have a list or read handler that declares a secret-returning or
write-class action. They were probed like the rest, by the user's decision for this PoC.

## The three results that matter most

1. **A call that AWS classes as a read created a role in the account.** A
   service-linked IAM role for Redshift appeared during the first pass. A service-linked
   role is one an AWS service creates for itself. The cause is one Redshift Serverless
   operation, `GetExpressConfiguration`, and it does the same when called directly. A
   scanning role without `iam:CreateServiceLinkedRole` prevents it. See "The role the
   probe caused" below.
2. **A partly denied read is silent.** Under a role denied
   `s3:GetEncryptionConfiguration` on one bucket, `GetResource` succeeded and returned
   the bucket without its `BucketEncryption` property. The admin role saw that property
   on the same bucket. No error and no marker. A lost permission would look the same as
   a removed setting, so disco would log a false `Modified`.
3. **Error codes do not say why a list failed.** "The service is not set up in this
   account" arrived under six different error codes. Telling `NotEnabled` from `Denied`
   from `Failed` needs the message text or a per-type hint.

## Do list calls work?

| Class, from the schema | Types | Result |
| --- | --- | --- |
| Lists with no input | 1,356 | 1,171 worked, 185 failed |
| Needs a parent identifier | 407 | All 407 returned `InvalidRequestException` when called without one |
| No list handler | 71 | 69 returned `UnsupportedActionException`; 2 asked for a parent instead |

The 185 failures, sorted by words in the handler's message. The sorting is my keyword
rule in `cloudcontrol_poc_stats.py`, so the split is inferred:

| Likely cause | Types | Error codes it arrived under |
| --- | --- | --- |
| Service not set up for this account | 81 | `AccessDeniedException` 25, `InvalidRequestException` 21, `GeneralServiceException` 17, `ResourceNotFoundException` 14, `AlreadyExistsException` 3, `ServiceInternalErrorException` 1 |
| Needs a parent the schema does not declare | 59 | `InvalidRequestException` 35, `GeneralServiceException` 15, `HandlerInternalFailureException` 4, `ResourceNotFoundException` 4, `AccessDeniedException` 1 |
| No reason given, or not classified | 32 | `AccessDeniedException` 16, `GeneralServiceException` 12, `ResourceNotFoundException` 3, `InvalidRequestException` 1 |
| Service endpoint unreachable | 13 | `HandlerInternalFailureException` 11, others 2 |

- So about 466 types need a parent: the 407 the schemas declare plus the 59 inferred
  here.
- With a parent taken from the fixtures, 8 of 9 child lists worked. The ninth,
  `AWS::Lambda::Permission`, returned `ResourceNotFoundException` because the function
  had no permission policy: "nothing configured" arrives as an error.
- In the six first-milestone services, 4 of the no-input types failed:
  `AWS::RDS::DBProxyTargetGroup`, `AWS::S3::AccessGrant`,
  `AWS::S3::AccessGrantsLocation` and `AWS::S3::MultiRegionAccessPointPolicy`.
- 89 types returned at least one resource in this account.

## Does a list return full records?

Compared for the 84 types where a `GetResource` call succeeded:

| What the list returned for a resource | Types |
| --- | --- |
| Only the identifier | 39 |
| Some properties, fewer than the get | 25 |
| The same properties and values as the get | 16 |
| A property the get did not return | 4 |

So a full record needs one `GetResource` call per resource for 64 of 84 types.

**A list can name a resource the get cannot read.** 25 of 174 `GetResource` calls
failed, across 12 types, on identifiers the list had just returned. Examples:
`AWS::EC2::SubnetRouteTableAssociation` (inferred from the message: a route table's main
association), `AWS::Lambda::Version` (inferred: the function's unpublished version) and
`AWS::SSM::PatchBaseline`.

**Lists include resources the account does not own (inferred).**
`AWS::IAM::ManagedPolicy` returned 500 policies in 5 pages and was still paging, in a
sandbox account. `AWS::SSM::Document` and `AWS::CloudFormation::PublicTypeVersion` were
also still paging at 5 pages. `AWS::EC2::PrefixList` returned 16 prefix lists in each of
two Regions with no identifier in common, and the fixtures created none.

## Is there a partial-result signal?

- A list response has `TypeName`, `ResourceDescriptions` and, when there is more,
  `NextToken`. Nothing else was ever returned: no flag for a partial or capped result.
- 17 types returned a `NextToken`. For 15 of them a page was empty and still carried a
  token, so an empty page does not mean the end.
- The probe stopped at 5 pages. Three types were still paging then.

## Is a denied read silent?

Under the restricted role:

| Denied | What happened |
| --- | --- |
| The list call's action (`sqs:ListQueues`) | `ListResources` failed with `AccessDeniedException`. Visible |
| One whole resource (`sns:GetTopicAttributes` on one topic) | The list still showed the topic. `GetResource` on it failed with `AccessDeniedException`. Visible |
| One part of a resource (`s3:GetEncryptionConfiguration` on one bucket) | `GetResource` succeeded with the property missing. **Silent** |

Not tested: a list that hides some resources by permission while returning others.

## Is ResourceId derivable?

For the 84 types read:

| ARN in the record | Types |
| --- | --- |
| The property the schema predicts is present | 43 |
| The schema predicts one, but it is absent | 2 (`AWS::GameLift::Location`, `AWS::S3::StorageLens`) |
| None predicted, and no property holds an ARN | 37 |
| None predicted, but some property holds an ARN | 2 |

- 39 of 84 types give no ARN of their own. For those, ResourceId has to be built from
  an ARN format and the identifier.
- 5 types have an identifier that joins its parts with `|`, for example
  `AWS::EC2::Route` and `AWS::ApiGateway::Resource`.

## Does Cloud Control return what the schema says?

- 1 type returned a property its schema does not declare: `Status` on
  `AWS::RAM::Permission`.
- No type returned a property its schema marks write-only.

## What is unstable between two reads?

The second pass ran a few minutes after the first, with nothing changed on purpose.

- 148 of 149 resources read identically.
- 1 differed: a KMS key's policy returned the entries of a nested list in another order.
  The doc's rule of sorting every list for the hash covers it.
- Not tested: values that drift over hours or days.

## How fast, and when does it throttle?

- Each call took about 0.9 to 1.0 seconds, the CLI's start-up included. The 95th
  percentile was 1.1 seconds for a list and 1.4 for a get.
- At 4 calls in flight, 1,843 list tasks ran with no throttling, in 9 minutes.
- At 16 in flight, 66 of 190 first attempts returned `ThrottlingException` ("Rate
  exceeded"). At 32 in flight, 69 of 190.
- Retried one at a time, all but one of the throttled calls then went through.
- Inferred: the limit sits between 4 and 16 concurrent calls from one identity. The
  near-equal counts at 16 and 32 suggest a burst allowance of about 100 calls. That is a
  guess, and each call was a new CLI process, so higher sustained rates are not tested.

## Regions

- **Global resources repeat in every Region.** In us-west-2, the IAM types and
  `AWS::S3::Bucket` returned the same identifiers as in us-east-1. Cloud Control gives no
  sign that a type is global, so the plugin must know it from elsewhere or it will
  count each such resource once per Region.
- **An unavailable type fails cleanly.** 9 of 10 types that Capabilities by Region marks
  Unavailable in us-west-1 returned `TypeNotFoundException`. The tenth,
  `AWS::IoTSiteWise::AccessPolicy`, is registered there and asked for a parent, so
  Capabilities and the registry disagree on it.

## Creation lag

All 18 fixture resources checked were in the first list for their type. Those lists ran
between 20 seconds and 9 minutes after the stack finished; the probe did not record the
time of each call. So this shows no long lag, and nothing finer.

## What this means for the proposal

My reading, not a decision:

- For: 86% of no-input list handlers worked, records matched their schemas, two reads
  agreed, and an unavailable type fails with one clear code.
- Against, and serious: a partly denied read is silent; error codes need message
  parsing or hints; lists carry AWS-owned resources and identifiers the get cannot read;
  global types repeat per Region; 39 of 84 types have no ARN.
- The silent partial read conflicts with the doc's completeness rules: disco could not
  list the call as unread, because Cloud Control does not say a call was denied.
- The role creation happens on either path (measured for this one operation). AWS's
  read flags did not predict it.
- The user decided on December 3, 2026: disco does not dictate the permissions of the
  role a user scans with, and the scan output warns when a service-linked role is
  created. The generator also keeps a deny-list of read operations known to change the
  account. Scanners do not call them, unless the entry names a service-linked role and
  that role already exists.

## The role the probe caused

Tested the same day, after a CloudTrail lookup the user approved. CLI 2.43.2 for the
last test, 2.34.15 before it.

**What CloudTrail showed.** At 19:06:26 UTC Cloud Control made two Redshift Serverless
calls with the scanning role's identity, `ListNamespaces` and `GetExpressConfiguration`.
In the same second the Redshift Serverless service called
`iam:CreateServiceLinkedRole` with that identity. During the probe this was the only
real write: CloudTrail lists 16 other events as not read-only, all `List` or `Describe`
calls.

**Which call did it.** The role was deleted, then each call was made alone and the role
checked for 30 seconds:

| Call, under the admin role, role absent before | Role afterwards |
| --- | --- |
| Cloud Control list of `AWS::RedshiftServerless::Namespace` | Absent |
| Cloud Control list of `AWS::RedshiftServerless::ExpressConfiguration` | **Created** |
| Cloud Control list of `AWS::RedshiftServerless::Workgroup` | Absent |
| Cloud Control list of `AWS::RedshiftServerless::Snapshot` | Absent |
| `redshift-serverless:GetExpressConfiguration` called directly, no Cloud Control | **Created**, in the same second |

So the cause is the service's own API, not Cloud Control.

**AWS says so, and its metadata does not.**

- The operation's description in botocore 1.44.18 says the first call in an account and
  Region "activates Amazon Redshift Serverless with express configuration", and that the
  caller needs `iam:CreateServiceLinkedRole` if the role does not exist.
- The IAM Service Reference marks the action `IsWrite: false`. CloudTrail marks the
  event read-only. The CloudFormation schema's list and read handlers declare only
  `redshift-serverless:GetExpressConfiguration`.
- `scripts/read_ops_with_side_effects.py` searched the documentation of all 8,573
  read-named operations in botocore 1.44.18 for the same kind of admission. It found 8
  word matches. On reading them, 2 are real: this one, and
  `controltower:ListLandingZones` ("also creates an ARN"). The search only finds what
  the documentation admits.

**Without the permission.** A test role was created with `AdministratorAccess` and an
explicit deny of `iam:CreateServiceLinkedRole`, so it differed from the admin role in
that one action. Both service-linked roles were absent.

| Call, under the test role | Result | Role afterwards |
| --- | --- | --- |
| `GetExpressConfiguration` called directly | Failed with `ValidationException`. The message names the missing role and the permission | Absent |
| Cloud Control list of `AWS::RedshiftServerless::ExpressConfiguration` | Failed with `InvalidRequestException`, same message | Absent |
| Cloud Control list of all 18 Redshift and Redshift Serverless types and all 37 API Gateway types | 54 of 55 gave the same outcome as the first pass. The one that changed is `ExpressConfiguration` | Both absent |

- So removing the permission prevents the write, and costs one type out of 55.
- The refusal is not an access-denied error. A scanner has to recognise it by other
  means, or it will read as `Failed`.
- Not tested: whether the call succeeds without the permission when the role already
  exists. AWS's description implies it does.

**A second Region, with the role present.** This tests the user's rule: call the
operation only when the role already exists. CloudTrail showed no Redshift Serverless
call in us-west-2 in the 90 days before. The role was recreated through IAM, then the
operation was called twice in us-west-2 under the admin role, at 20:05:16 UTC.

- Both calls succeeded in under a second and returned the same record: a workgroup name
  and ARN, a database name, an endpoint address and port, and nine parameters.
- Namespaces, workgroups and snapshots in us-west-2 numbered 0 before and 0 after.
- CloudTrail, read 7 minutes later, lists no event in us-west-2 that it does not class
  as read-only, and no event made under the service-linked role.
- It lists one `sts:AssumeRole` by the Redshift Serverless service, taking the
  service-linked role, in the same second as the calls. There were two calls and one
  such event (inferred: the service checks the role on the first call in a Region and
  remembers the result).
- So with the role present, the first call in a new Region made no change that
  CloudTrail records. Not checked: whether the endpoint in the record is real, and
  anything the service keeps on its own side.

**API Gateway.** Its service-linked role was created at 18:57:39 UTC while the fixture
stack was being created (inferred: by creating the REST API, a write no scanner makes).
With that role deleted, listing all 37 API Gateway types under the admin role did not
recreate it, and every outcome matched the first pass. Not tested: reading existing API
Gateway resources with the role absent, because the fixtures were already deleted.

## Left in the account

- Both service-linked roles were deleted at the user's request. `iam get-role` reported
  both absent at 20:12 UTC, after the last test.
- The test role's stack was deleted and confirmed gone.
- Redshift Serverless "express configuration" was called for the first time in
  us-east-1 and us-west-2, which AWS's description says activates it there. A list after activation showed no workgroup and no namespace. Not
  checked: whether activation can be undone, or costs anything.

## A rule the user set during the PoC

On December 3, 2026 the user said: generation can depend on a few APIs, but scans must
reach out to each service's own API directly. So Cloud Control is not a scan-time path.
The results above still apply where they describe the service APIs behind the handlers:
the silent partial read, the side effect of `GetExpressConfiguration`, and resources a
list returns that the account does not own.
