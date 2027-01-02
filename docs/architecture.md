# Cloud asset discovery CLI: architecture

`disco` is a small Go core (CLI, TUI, scan engine and SQLite store) that runs each service provider as a separate plugin executable, speaking JSON Lines over stdio. Each plugin is generated from its provider's SDK and API definitions.

**How to read this doc.** It is the complete design for a new codebase. Decisions lists the main design decisions, each with its reason where one was recorded; "Not recorded" marks a reason that nobody wrote down. The sections after it give the detail. Build order says what is built first, and Open questions lists what is not settled.

- **Evidence labels.** "Measured on", with a date, is something that was run and counted. "Inferred", "Not verified", "Not measured", "Not tested" and "From memory" mark statements that nobody has checked: treat them as open. "Read second-hand" marks a page that an AI research agent read and reported on: the report was not checked against the page. "Read on", with a date and without "second-hand", says when a page was read and not how. "Candidate (not confirmed)" marks a proposal that the project owner has not confirmed.
- **The research.** Write-ups behind many of the measurements are in `docs/research/` of this repository. They came from the handoff folder, the folder the design was researched in. That folder's measurement scripts (`scripts/`) and throwaway prototypes (`poc/`) are not in this repository, and none of that code is product code.
- **The generator spike** is the prototype cited most often: Python in `poc/generator-spike/` that tests the rules for generating collectors against a sandbox, a disposable AWS account that holds test fixtures.
- **The six services** are the first milestone: IAM, EC2 and VPC, S3, RDS, Lambda and KMS.
- **The predecessor.** `github.com/icearp/disco-cli` is an earlier tool by the same owner. This design replaces it and ports none of its code.

## Decisions

Decisions summarises the main design decisions, each with its reason where one was recorded. A Why cell that says "Not recorded" marks a decision of the project owner for which this doc holds no reason. The later sections give the detail, and a row names the section where that helps.

**Product and scope**

| Topic | Decision | Why |
| --- | --- | --- |
| Name | The tool is `disco`. Provider plugins are `disco-aws`, `disco-azure` and so on. | Not recorded. |
| Language | Standard Go. | TinyGo, the alternative, fails the tests of standard-library packages that the tool's dependencies sit on. The TinyGo note below this section's tables has the detail. |
| Platforms | Linux on x86-64, and that alone up to and including release 0.1. Intended after 0.1, with no build step or date set: Linux on ARM64, macOS on ARM64 and Windows on x86-64. Nothing is planned for macOS on x86-64. | Each platform added before 0.1 adds release, signing and test work that does not prove the product. Not recorded: the reason for the three later platforms, and for none on macOS on x86-64. |
| License | MIT. The copyright holder is Icearp Consulting, LLC. | Not recorded. |
| Module path | `github.com/icearp/disco`. | Not recorded. |
| Repository visibility | The core's repository is public. | The core requires the contract module at a tagged version, and every build fetches that tag with no credential: a developer's, a plugin's, and pull-request CI's, which uses no secret (inferred). Measured on December 15, 2026 with Go 1.27.5, while the repository was private: `go mod tidy` in the core's module could not find the contract module. The cost: what is pushed cannot be taken back, and that holds for a tag of the contract module above all, because other modules pin it. |
| Change tracking | Detect and record only. The tool never writes to a cloud. | Not recorded. |
| Scan boundary | Control-plane configuration only. | Not recorded. |
| Identity | One identity per scan, resolved by the provider's SDK. | The plugin inherits the environment, so the SDK's default credential chain behaves as it does for the provider's own tools, and the core stores the resolved identity and never a credential. The reason for the limit of one identity per scan is not recorded. |
| Scheduling | None built in. Cron or CI runs scans. | Not recorded. |
| Scale target | About 1 million resources. | Not recorded. |
| Scan time | No target yet. | The first real scans set a budget, which a CI benchmark then guards. |
| First milestone | AWS in depth, on IAM, EC2 and VPC, S3, RDS, Lambda and KMS. These are "the six services" in the rows below. | Not recorded. |
| First release | 0.1 is for Linux on x86-64 and is the command line only, on AWS. The TUI and draw.io export come after it. It also needs secret redaction. That is build steps 1 to 4, so it has no FOCUS import. | Not recorded. Inferred: the release waits for less, because the two spikes that diagrams need, layout and draw.io export, are not on the path to it. |
| Build steps | Each step under Build order is done when its check passes. | Not recorded. |
| Schema promise | The documented views and the JSON output are stable within a major version, starting at 1.0. A 0.x release may change them and says so in its notes. Tables are internal. The view columns listed under The stable surface are the baseline for 0.x. | Not recorded. |

**FOCUS and naming**

| Topic | Decision | Why |
| --- | --- | --- |
| FOCUS | Where FOCUS, a billing specification, defines a term, disco uses that term. One such term is Sub Account: an AWS account, an Azure subscription or a Google Cloud project. There is no conformance claim and no `x_` prefix. | The aim is no second vocabulary for something FOCUS already names, not conformance. |
| ServiceName | The service title in the provider's API model, until a FOCUS import supplies the billing name. | FOCUS defines a service as an offering that can be purchased, and SDKs are organized by API namespace. The model's title can differ from the billing name, and an import replaces it for the resources the export lists. |
| ResourceType | Each provider's own type names. For AWS that is the CloudFormation type name; Resource identity names the two exceptions. | A billing export may carry a display name instead, so joins to billing data use `ResourceId`. For AWS, each collector is planned from a CloudFormation type, so nothing has to be matched. |
| Billing data | Optional per provider and owned by its plugin. The plugin imports the provider's FOCUS export, as CSV or gzip CSV, for resource IDs only. There is no import where no export exists. | Billing is a second source to check coverage against: `coverage --billed` lists billed resources the inventory lacks. An export and an API can spell one resource differently, so the plugin canonicalizes billed IDs as it reads them. No cost figure is stored. |

**Core, plugins and binaries**

| Topic | Decision | Why |
| --- | --- | --- |
| Packaging | A small core plus one plugin executable per service provider, installed on demand. | The core links no cloud SDK, so its size stays flat as providers and services are added, and the disk holds only the providers a user scans. A crashed plugin costs failed units, never a corrupt database. |
| Plugin protocol | JSON Lines over stdio, behind a transport seam. Protobuf over gRPC can be added later as an optional second transport, with no change to providers or to the default binaries. | JSON Lines keeps the contract module, `plugin`, standard-library-only and the binaries small, and anyone can read the wire. Most of each record is the provider's own JSON either way, so protobuf saves little space. Transports has the measurements. |
| Plugin pipes | The host makes the pipes for a plugin's stdout and stderr itself and watches for the plugin's exit. Once the plugin has exited, the host closes its ends after a short drain time, and every request still open ends with an error. Candidate (not confirmed): the drain time, 2 seconds. | A plugin can exit and leave a process it started holding its stdout, and a read from that pipe then never ends. Transports has the measurements. |
| Plugin process group | Each plugin runs in a process group of its own. A kill goes to the whole group, and on a second interrupt the core kills every plugin's group before it exits. | A kill then reaches the helpers that a plugin started. Expected, from memory and not measured: an interrupt typed at the terminal reaches the core alone, which shuts the plugin down in order. Transports has the measurements. |
| Line size | Over JSON Lines, the host accepts a line of up to `MaxRecordBytes` plus an allowance for the envelope. A longer line means a broken plugin, which the host kills. Candidate (not confirmed): the allowance, 1 KiB. | The `plugin` module checks each record before it sends one, so a correct plugin never sends a record line that long, and a line that long has no `id` the host can read. |
| Releases | The core and each plugin are released and updated separately, each with its own version. | Not recorded. |
| Contract version | The plugin contract has a version of its own, of two numbers, MAJOR.MINOR, in the field `ContractVersion`. A plugin reports it in its first answer. The core runs the plugin only when the major number matches. The minor number tells the core which optional parts a plugin has. The contract module's tags have three numbers, as Go requires, and the first two are the contract version. Until disco's own first release, 0.1, the contract version is 0.1, and a change to the contract gets a new patch tag, `plugin/v0.1.N`. The release of a plugin before that does not end this. | The core and the plugins are released separately, so the contract carries a version of its own. Before disco is released, only someone who builds it from source can use a released plugin. Cost: such a disco may not work with an older plugin, and the version does not show that. |
| Repositories | One repository per plugin, such as `icearp/disco-aws`, beside the core's `icearp/disco`. The contract package is a Go module of its own inside the core's repository, `github.com/icearp/disco/plugin`, with its own tags. | A plugin depends on the contract module at a tagged version and never on the core. |
| Repository layout | The core's module sits at the root of its repository. Each plugin's repository holds its own generator, its hints (lines of data the generator reads) and its deny-lists (lists of calls a generated plugin leaves out). Nothing is shared between providers, apart from the contract module, until a second provider shows what is common. No `go.work` file is committed: a developer who changes both modules makes one locally, and CI makes one to test a contract change that is not tagged yet. | Reason not recorded for the layout. For `go.work`: Go's module reference calls committing it "generally inadvisable" ([Go](https://go.dev/ref/mod#workspaces)). Not verified against the source. |
| Size goal | Installed size on disk: the core plus only the plugins a user installs. | Not recorded. |
| Size budget | Each binary's measured size plus 10%, enforced in CI. Binary size gives the size that counts for each. | A change that pushes a binary past its budget fails the build, and the budget is raised only on purpose. |
| Storage | SQLite through a pure-Go driver, behind a storage interface. Another DBMS can follow behind a build tag. | The driver needs no cgo, so a cross-build needs no C compiler (inferred). Not checked: that the driver supports the three later platforms in the Platforms decision. With the interface, a second backend reimplements persistence and not the change rules. The build tag keeps it out of the default binary. |
| Configuration | Flags, `DISCO_` environment variables and a config file. The file is TOML at `$XDG_CONFIG_HOME/disco/config.toml`, and `--config PATH` names another. A flag wins over an environment variable, which wins over the file. The file never holds credentials. | Not recorded. |

**Plugin trust and release integrity**

| Topic | Decision | Why |
| --- | --- | --- |
| Plugin verification | Each plugin release publishes one signed manifest of its own. The core checks the signature with a public key it embeds, then checks the archive's SHA-256 against the manifest. The manifest also lists the SHA-256 of each platform's executable. The core keeps the manifest and its signature beside the installed plugin and checks both again each time it starts the plugin. The core holds no list of plugin releases. | Plugins are released apart from the core, so the core cannot carry their checksums and holds only the public keys. |
| First-party | One rule: the core itself verified the plugin's signed manifest against a public key it embeds, and the executable matches the manifest. A plugin never declares itself first-party. There is no partner grade, no key of another publisher and no registry. | Not recorded. |
| Unverified plugins | A plugin the core cannot verify as first-party is refused unless the user opts in. One yes-or-no setting covers all plugins and is off by default: `plugins.allow-unverified` in `config.toml`, the flag `--allow-unverified-plugins` or the environment variable `DISCO_ALLOW_UNVERIFIED_PLUGINS`. The flag or the environment variable turns it on for one run. An unverified plugin that runs prints one warning line that names it at each start. A refusal names the plugin, the reason and the setting. | Not recorded. Cost: with the setting on, a first-party plugin whose executable was replaced also runs, with only the warning. |
| Finding a plugin | `disco install <key>` takes a first-party plugin from `icearp/disco-<key>`, through that repository's latest-release link. `disco install OWNER/REPO` takes a plugin from any GitHub repository. Such a plugin is unverified, and its install is refused before anything is downloaded unless unverified plugins are allowed. One plugin per key: an install is refused when an installed plugin already has the key, and names `disco upgrade`, which does all replacing. Candidate (not confirmed): where the installed one is another publisher's, it names `disco uninstall` and `disco install`. | Not recorded. |
| Another publisher's release | It has the first-party form, without a signature the core can check. The core reads the key, the version and the contract version from `manifest.json`, checks the archive's SHA-256 against it, unpacks only the one executable and records the repository beside the plugin. A release with no manifest is refused. | The recorded repository tells `upgrade` and `doctor` the source. The hash check catches a broken download and nothing more, because the publisher writes the manifest. |
| Manifest form | Files `manifest.json` and `manifest.json.sig`, as release assets and beside the installed plugin. Fields: `Name`, `Version`, `ContractVersion`, and `Archives` with `OS`, `Arch`, `FileName`, `SHA256` and `ExecutableSHA256` for each platform. The signature covers the exact bytes of `manifest.json`, in ASN.1 DER, the form in which AWS KMS returns it. | Not recorded. |
| Signing key | ECDSA with the P-384 curve and SHA-384. There are two keys, the current one and the next. Both private keys are AWS KMS keys and cannot be copied out. The release workflow holds no credential: it reaches the current key through GitHub's identity federation, and its role may not use the next key. The core embeds both public keys. | P-384 has three reasons: compliance rules that name NIST curves, key services that hold such keys, and two outside events that Threat model and release integrity describes, namely OpenSSH's change of its default key type on December 3, 2026 and a reported NSA advisory. Not verified: the advisory itself was not read. Because the core embeds the next key too, a key is retired by an ordinary core release. |
| Signing account and next key | An AWS account of its own in the owner's AWS Organization, used only for release signing, holds both KMS keys. The owner uses the keys as the account's root user or in its administrator role, and there is no other user. The next key's policy names the owner alone, requires multi-factor authentication and denies the release role. | Not recorded. Cost of one account: whoever takes it over can use both keys, where a key kept offline would have stayed out of reach. Cost of the Organization: whoever takes over its management account can reach this one. Not chosen: an account outside it. Cost of the administrator role: whatever runs under the owner's user on the owner's computer, which has a profile for the role, can manage both keys. Not chosen: the root user alone. |
| Key rotation | A key is rotated only when needed: after suspected misuse, or to change the algorithm. There is no schedule. After a rotation, a new core no longer embeds the retired key, so a plugin installed under it fails the check at start and is refused until it is upgraded. The message says that no key this core trusts made the signature, that the manifest was changed or the key is not in use any more, and names the upgrade command. It does not say which, because an altered manifest and a retired key look the same. The steps are in the Signing key bullet under Threat model and release integrity. | Not recorded. |
| Revocation | There is no revocation list. A stolen key is withdrawn by a core release that leaves it out. A bad release is deleted and superseded. Copies already installed keep running until the user upgrades. | A signed revocation list is more than the design needs. |
| Plugin downgrade | The core refuses to replace an installed plugin with an older version unless `--allow-downgrade` is given and the release is named, by `--version` or by `--from`. | Not recorded. |
| Release integrity | Every release archive, of the core and of each plugin, carries signed build provenance: a GitHub artifact attestation through Sigstore. The core does not verify it. Each core release also publishes a checksum file of its archives, `SHA256SUMS`, which is not signed. macOS notarization is not bought. | The attestation needs no key for the project to keep. Measured on December 6, 2026 (`docs/research/plugin-signing.md`): verifying it in the core adds 12.7 MB to a 5.9 MB baseline. The checksum file is for Homebrew and for people. It is unsigned because a self-update command is the only thing that would read the signature, and 0.x has none. The reason for no notarization is not recorded. |
| Self-update | 0.x has no self-update command. Homebrew, the install script and `go install` upgrade the core. Candidate (not confirmed): the design kept under Self-update (parked). | Not recorded. |
| `doctor` and attestations | `doctor` does not run `gh`. It lists each installed plugin with its version and verification state, and prints the `gh attestation verify` line a user can run. The line checks the installed executable, so a plugin's release attests that file beside its archive. | An installed plugin has no archive any more, and the executable is the file that runs. |
| Toolchain | The Go version is pinned for release builds only. Developers and CI may use a newer one. Each `go.mod` has a `toolchain` line that names a patch release: the Go that a machine with an older Go downloads. | Not recorded for the pin. Cost: a size or pruning regression can first show at release time. Without the `toolchain` line, a machine with an older Go downloads the first release of the Go version, which for Go 1.27 has known vulnerabilities; Toolchain, under Threat model and release integrity, has the measurement. Cost: the line is raised by hand. |
| Go version | Both modules of the core's repository, the core and `plugin/`, require Go 1.27 in their `go.mod`. A plugin therefore builds with Go 1.27 or newer. | Measured on December 12, 2026 from go.dev's download list: the stable releases are Go 1.27.5 and Go 1.26.12. Go supports a release "until there are two newer major releases" ([Go](https://go.dev/doc/devel/release), read second-hand on December 12, 2026). Measured on December 12, 2026 from the `go.mod` of each module's latest version on the Go module proxy: Bubble Tea v2.3.0, Lip Gloss v2.1.1 and the SQLite driver v1.64.0 each require Go 1.26.0. A new project has no users on an older toolchain to protect. Not chosen: Go 1.26, because the floor would have to be raised when Go 1.28 ships. |
| Dependencies | `go.sum` pins every module. CI fails on a `govulncheck` finding and on a licence outside MIT, BSD, 0BSD, ISC, Apache-2.0 and MPL-2.0. Two exceptions are named: the EPL-2.0 layout engine, and SQLite's own code, which is in the public domain and which the SQLite driver carries. | These checks limit the threat of a compromised dependency or build step, a row of the threat model. |

**Generated provider code**

| Topic | Decision | Why |
| --- | --- | --- |
| Provider code | Generated from each provider's SDK and API definitions, around a thin hand-written runtime per plugin. No resource collector is written by hand; the one hand-written collector is the quota collector for Service Quotas. An exception to a general rule is a declarative hint the generator reads, never code. | Coverage grows by regenerating and not by writing collectors, and the runtime does not grow with coverage. Service Quotas is one API that covers every service, so its collector does not grow with coverage either. |
| Collectors | The generator emits a call stub: one Go function per SDK operation in use. A plan is the whole of what is known about one resource type, as data, and plans ship as data. A hand-written plan engine in the plugin's runtime runs them. | With a stub per operation, the linker still sees every SDK call. A plan can be read, compared and tested without building Go code. |
| SDK response to `Properties` | Generated writers, one per response shape, under the API model's member names. | No reflection at run time. |
| Shape of `Properties` | The listed item's members are on top. Each read's answer sits under a member named after its operation, for example `Properties.GetBucketPolicy.Policy`. Nothing is merged or renamed. | Not recorded. |
| Generator language | Go. The reference for its rules is the generator spike, a throwaway Python prototype in `poc/generator-spike/` of the handoff folder. | Not recorded. |
| Plan format and engine | Per provider for now, in the AWS plugin's repository. | Azure and Google Cloud may show what is common. Nothing is shared before then. |
| Generated packages | One Go package per API service. | Not recorded. |
| Calls that read a type | The list and read handler permissions in a type's CloudFormation schema are the source of the map from a resource type to the calls that read it. | Measured on December 4, 2026 in the generator spike (`docs/research/generator-spike.md`): the 190 CloudFormation types of the six services give 188 plans. 166 are planned with no miss and none with a miss. 1 is a known gap, 20 are contained parts that are not recorded, and 1 is the same resource as another type. |
| Generation rules | The rules of the generator spike are the generation rules, and Collection strategy and coverage lists them. Whether a read's input accepts an ARN is read from the input's pattern in the API model alone, and a hint covers the rest. The hint kinds are those under Expected hints. Their names are working names and may change when the generator is rewritten in Go. | Not recorded. |
| Hints | A hint is used only when required: where no general rule and no published provider metadata gives the fact. There is no limit on their number. A `list_input_value` hint may hold several sets of values, and a list input that takes a fact of the scan unit is a kind of its own, `list_input_from_scan_unit`. A scan unit is one collector run in one scope: collector, Sub Account, Region. | Generation is the rule, and a hint is the exception where a general rule cannot do the job. The reason for having no limit is not recorded. |
| CDK service-spec database | A cross-check only. The hints whose value it holds stay, as a stated exception to the rule on hints. | Each hint is one line, only CDK's own build publishes the ARN templates, and one template of 56 differs from AWS's IAM Service Reference. Measured on December 7, 2026 (`scripts/cdk_vs_hints.py` in the handoff folder): the database holds the value of 8 of the spike's 54 hints. |
| Regions without a service | A scan unit runs in each Region that the account has enabled. Where the Region lacks what it lists, AWS answers with a code that says so, and the unit is `Unsupported`. No table of services by Region is used. | A table can be wrong, and then a scan leaves out what is there: the two tables that exist disagree on 685 pairs of a service and a Region. Measured on December 26, 2026 on EC2, RDS, S3, Lambda and KMS in 17 Regions of one account: 2,637 units, of which 28 were `Unsupported` and 3 `Denied`. Cost: one call for each such unit. |
| Scan sources | For AWS, a scan calls each service's own API directly, and only generation may depend on a few shared APIs. That rules out Cloud Control, Resource Explorer and every other aggregating index as an AWS scan source. Generated collectors cover the long tail. Each other provider's plugin sets its own rules when it starts, including whether it scans from its provider's index, such as Azure Resource Graph or Cloud Asset Inventory. | Not recorded. Cost: a plugin that scans from an index would need change rule 7, which is unused today, back in the core, and that changes the change rules after a release. |
| Embedded policy documents | Decoded in the plugin, where the API model or a hint names a member that holds JSON inside a string. | So that a diff has paths. |
| S3 scope | Buckets are scanned per Region: `ListBuckets` filtered by `BucketRegion`, by a hint. A Multi-Region Access Point is scanned per Sub Account in one fixed Region, us-west-2, by a hint. | Measured on December 3, 2026: without the filter, `ListBuckets` returned the same buckets in both Regions scanned. No source states the Region that answers for Multi-Region Access Points. |
| Lambda versions | The listed version `$LATEST.PUBLISHED` is recorded as an `AWS::Lambda::Version`. Plain `$LATEST` is not. | Measured on December 5, 2026 in the sandbox: `$LATEST.PUBLISHED` has its own ARN, scaling configuration and resource policy, and keeps the published configuration when the function changes. `$LATEST` equals the function's own listed item in every field but the ARN, so it is the function itself. |

**Resource identity and ownership**

| Topic | Decision | Why |
| --- | --- | --- |
| ResourceId | One string for every resource: the provider's own fully qualified ID, else a derived ID. A derived ID encodes the type, a key and the parent's ResourceId behind the reserved prefix `disco:`, as `disco:<ResourceType>[;<field>=<value>...]@<ParentResourceId>`. In the type, the field names and the values, `%`, `;`, `=` and `@` are percent-encoded. `ParentResourceId` holds the parent. Not tested: the grammar on a second provider. | The prefix keeps a derived ID from passing for a provider ID. With `ParentResourceId`, nothing parses the string to find the parent. Known cost: a derived ID is not assigned by the provider, which departs from the FOCUS definition of the column. |
| Derived ID code | The encoder lives in the `plugin` module. Product code has no decoder; tests have one. | The core and every plugin build the same string. `ParentResourceId` and `Properties` already hold the parts, so nothing needs to decode. |
| The account's ResourceId | On AWS, the root ARN `arn:aws:iam::<account>:root`. | Not recorded. The account is the parent of an account-level setting that has no ARN and no parent. |
| Parts of a resource | A type with no ID of its own is a part of its parent. A part contained in its parent's record is not recorded. A part with a call of its own is recorded as a child resource. | Not recorded. |
| Parent of several types | A child may name several parent types. Each child resource still has exactly one parent resource, held in `ParentResourceId`. Only that parent's type varies. | Some provider calls attach a thing to a resource of any of several kinds. |
| Parent of a child | The plugin fills `ParentResourceId` for every resource that its collector lists under a parent, whether the ResourceId is a derived ID or the provider's own. | The core never parses a ResourceId, and two change rules read the column: a child follows a `Replaced` parent, and `Moved` compares it. The plan knows the parent already, because the list call takes it as input. |
| Hierarchy inside a provider's ID | The plugin emits a relationship for a parent that a provider's own ID encodes and that the collector does not list the resource under, as an Azure ID does. The relationship is `References` for now, as every relationship is. | The core never parses a ResourceId. |
| Reused names | A resource created again under a reused name is a new resource and is logged as `Replaced`. A child follows its parent. | Names get reused, and identity should not silently carry over. |
| Replacement detection | The provider's unique ID decides, else the creation time. The column and record field `CreatedTime` holds the creation time the provider reports, and the core compares it where there is no unique ID. The plugin's catalog, the list of everything a build can collect, says per type what shows a replacement, in `Collector.Replacement`: `UniqueId`, `CreatedTime` or `None`. | Some types have neither a unique ID nor a creation time, and a replacement of such a type cannot be seen. |
| Renames and moves | The same unique ID under a new ResourceId is `Renamed` when Sub Account, Region and parent are unchanged, and `Moved` when any of them differs. The children of a renamed or moved parent follow it, as `Renamed` or `Moved`. Not built yet for a child with no unique ID, which is `Deleted` and `Created` until then. A resource renamed and edited in one scan gets two change rows: the rename, then the modification. | It is one resource whose ResourceId changed, so the log holds one change with both IDs, not a `Deleted` and a `Created`. |
| Rename storage | A rename writes a new `Resource` row, linked to the old one by the column `PreviousResourceKey`. The old row is closed by its `DeletedScanId`. The change log gets one `Renamed` row that holds both IDs, and no `Deleted` or `Created` row. | Not recorded. |
| Ownership | A list call that returns a public catalogue is restricted, by a hint, to the account's own resources. Any other item the account does not own is recorded only when it is in use: something in the account refers to it, or it acts in the account. An item that is only a possible value for another resource's property is not recorded. So AWS-managed IAM policies are recorded only where attached, and the RDS engine versions AWS offers are not recorded. A KMS alias with no key behind it, which is a name that AWS reserves in each Region, is not recorded either, by a hint. The account's own custom engine versions are recorded by a hint that keeps an engine version only when it carries `DBEngineVersionArn`. Not proven: the hint for engine versions. The sandbox has no custom engine version, and none is made to test it. | Not recorded. Measured on December 4, 2026: restricted to the account's own, the snapshot list returned 0 items in under a second, where it had returned 96,324 in 59 seconds. |
| `ManagedBy` | Three values: empty for the account's own, `ServiceProvider` for a provider-owned item in use, and `OtherAccount` for an item of another customer's account. The owner's ID stays in `Properties`. | Not recorded. |
| Owner columns | The record has two fields and the store two columns. `OwnerAccountId` is filled only when another 12-digit account owns the item. It is empty for the account's own items and for an owner that is not an account ID, such as `AWS`. `OwnerAccountName` holds the name that the list of known AWS accounts gives that account. Where the owner is an account disco has scanned, a reader sees that account's `SubAccountName`, looked up when the resource is shown, even when the list has a name. An owner that is neither listed nor scanned shows its ID and no name. A mark or a name that changes for an unchanged resource is updated in place and is not a recorded change. | Not recorded. |
| Known AWS accounts | A community list, [Known AWS accounts](https://github.com/fwdcloudsec/known_aws_accounts), says whether an owning account is AWS's own. The generator reads every entry, not only those marked as AWS's own, and leaves out the entries the list has switched off. The plugin embeds the list as one table for the provider. An owner the list marks as AWS's own gives `ServiceProvider`. A vendor's account from the list stays `OtherAccount`. The list is the only source of the mark: the owner alias that EC2 returns is left out. | Measured on December 9, 2026: EC2 reports the alias `amazon` on a snapshot whose owner the list names Canonical. The reason for taking the mark from this list is not recorded. Inferred cost: an account AWS runs that the list lacks is marked `OtherAccount` and no hint can correct it, and a wrong mark in the list becomes a wrong `ServiceProvider`. |
| Upkeep of the accounts list | The pin moves at each plugin release, and the diff is not reviewed. The list is taken as it is, with no corrections in disco. | Not recorded. Inferred cost: a wrong entry is found only by the list's maintainers or by a reader. |
| Owner of an item with no owner field | A hint per type says that the account part of the item's ARN names the owner. | Not recorded. |
| When a provider-owned item is in use | Where a hint narrows the list call, the item is kept without a reference check. IAM policies keep their list filter, `OnlyAttached`. Where the list call has no filter for it, a provider-owned item is kept only when a recorded resource refers to it, and a reference counts only as a whole value. | Not recorded. Cost: a reference that disco misses drops an item that is in use. Measured on December 6, 2026: `OnlyAttached` also returns a policy used only as a permissions boundary. |
| An item another record names | Where a hint keeps a list call to the account's own, an item that another record names is read by its ID. It is a general rule with no hint. A named ID that answers as not found is not an error, and no record is stored for it. | The API model shows that the list call takes a list of the type's IDs, so no hint is needed. Measured on December 9, 2026 in the sandbox: the read by ID returned a publisher's snapshot with its owner's ID and name, and EC2 gives one code for a deleted snapshot and for a snapshot the caller may not see, so the two cannot be told apart. |

**Scans and changes**

| Topic | Decision | Why |
| --- | --- | --- |
| Child types and scan units | A child type is its own scan unit. It runs after its parent types' units, and it is `Complete` only if every parent unit was `Complete`. | Not recorded. |
| Collector levels | A collector runs once per Sub Account or once per Region. There is no per-partition level. | Not recorded. |
| Completeness | A unit is complete only when its end line claims it, with a record count the core checks. A failed call about one resource never ends the listing: its result is left out, and a denied call is listed as unread. | A scan may infer a deletion only inside a unit that finished completely. The list call alone decides which resources exist. |
| A unit cut short | A unit that timed out or was cancelled after records arrived is `Partial`, not `Failed`. | It follows the general rule: any error after records have arrived gives `Partial`. |
| Unit retries | A unit that failed for a reason that may pass is retried once, at the end of the scan. | Not recorded. |
| Expired credentials | The scan stops with exit code 5. Finished units are kept, and a new scan is the way forward after signing in again. | Not recorded. |
| No scan resume | A scan that was cut short is not continued. A new scan follows it, narrowed with `--sub-account`, `--region` or `--service` where that is wanted. | It complicates the tool. The outcome rows of units are kept, so it can be added later. |
| Concurrent scans | Locked per Sub Account. Scans of different Sub Accounts may write one file at once. | SQLite serializes the commits, and each commit is one scan unit. |
| Write transactions | On the write pool, every transaction takes SQLite's write lock when it begins. The read pool's transactions do not. | A transaction that reads first and writes later fails with `SQLITE_BUSY_SNAPSHOT` when another process wrote in between ([SQLite](https://www.sqlite.org/rescode.html#busy_snapshot)). Measured on December 13, 2026 with Python's SQLite 3.46.1: a busy timeout of 2 seconds did not prevent it, and the error came at once. Measured the same day on `modernc.org/sqlite` v1.56.0: on a `query_only` connection, a transaction that begins as a write fails to begin. |
| A busy database | A unit whose write cannot start waits for the other writer, up to a fixed time. It then ends `Failed`, with the reason that the database was busy, and is tried again once, at the end of the scan. Candidate (not confirmed): the time, 30 seconds. | SQLite allows one writer at a time, and scans of different Sub Accounts share the file. Not measured: how long a unit's transaction takes. Not designed, and under Open questions: how that outcome is recorded while the database stays busy. |
| Connection pools | Each process has a write pool of one connection, and a read pool that is opened with SQLite's `query_only` setting and has a fixed limit. Candidate (not confirmed): the limit, 4. | Go's `database/sql` opens connections without limit unless told. Measured on December 13, 2026 on `modernc.org/sqlite` v1.56.0: a transaction marked read-only could still write, and a write on a `query_only` connection failed. |
| Interrupted run | A run that the user's interrupt stopped exits with code 130, after the clean stop and after a second interrupt alike. | From memory: 130 is what a shell reports for a program that an interrupt killed, so a script sees one value either way. |
| Exit code when several apply | What stopped the scan first decides: 130 for an interrupt and 5 for expired credentials. Code 3, for `--fail-on`, is given only to a scan that ran to its end. | The code then says why the scan stopped, and `--fail-on` judges only a scan that finished. |
| API pressure | Fast by default: high concurrency, backing off only when throttled. The flag `--concurrency` lowers it. | Not recorded. Cost: a scan can use up request allowance that the account's other tooling needs while it runs. |
| Relationships | Each resource version records its own edges. A relationship cannot change without a new version. | The difference between two versions then lists edges added and removed beside property changes. |
| Collector upgrades | Two versions from different collector versions are compared on the fields both emit. A shape-only change is logged as `Rebaselined` and hidden by default. Change rule 8 has the rule, with its handling of volatile paths, secret paths and reference paths. | A plugin upgrade then cannot flood the change log. |
| Quota usage and volatile members | `QuotaUsage` is content: a usage that moved logs `Modified`. A resource's own volatile members are refreshed in place on each scan, with no new version and no change. | Not recorded. Cost: a change on most scans for a quota in active use. |
| Null members | Null members are kept, stored and hashed as the provider sent them. The other rules are under Canonical form, paths and diffs. | Not recorded. Cost: a false change wherever a provider sometimes sends null and sometimes leaves the member out. Tested on December 12, 2026 on made-up answers (`poc/go-sdk-probe`, a throwaway Go program in the handoff folder): this cannot arise in the AWS plugin, because the Go SDK gives nil for a null member and for an absent one, and the generated code leaves a nil member out. |
| List order | The core stores each list as the provider returned it. For the hash it sorts every list, duplicates kept, except the lists a provider plugin declares ordered. The sort runs after redaction. | The order a provider happens to return then never causes a change. The sort runs last, so it sees only redacted values and no volatile member. |
| Canonical JSON | The Go standard library makes the stored form: `jsontext.Value.Canonicalize`, with integers kept as written. `-0` is stored as `0`. A number written with a fraction or exponent that lies beyond a double's range is stored as the largest double of its sign, and one too small for a double as `0`. Candidate (not confirmed): the call runs on `Properties` as the plugin sent it, before anything decodes it, and once more on the assembled document after redaction. | Measured on December 13, 2026 on Go 1.27.5 (`poc/canonical-json-probe` in the handoff folder): the output is what rules 2 to 7 of the stored form ask for. Inferred: a number written with a fraction or exponent is already stored as the nearest double, so the number out of range is the same kind of loss. Cost: no sentence was found that puts the package under the Go 1 compatibility promise, so the golden vectors have to catch a change in a later Go. |
| A record that cannot be stored | A record that the library's call refuses, in a line the host could read, ends its unit: `Failed`, or `Partial` when records had arrived, and not tried again at the end of the scan. The call refuses, among others, a duplicate member name and text that is not valid UTF-8. Candidate (not confirmed): how the core ends the unit, in the table under Unit outcomes. | Inferred: such a record comes from a fault in the plugin, or from provider text that is not valid UTF-8. A repair would store what the provider did not send, and a skip would hide a resource. |
| Paths | JMESPath syntax for every path: collector fields, edge paths and diff entries. | One grammar serves every path, and it is the syntax that `aws --query` and `az --query` already use. |
| Diffs | Before and after: each entry holds a path, the old value and the new value. | Entries hold whole values, as the redactor left them, so a diff still reads after `db prune` has dropped the versions it came from. |
| `MaxRecordBytes` | Not set. Candidate (not confirmed): 16 MiB. | The limit waits for measurements of the largest records. |

**Secrets and data safety**

| Topic | Decision | Why |
| --- | --- | --- |
| Secrets | disco redacts no secret yet. It has to before release 0.1, and the core keeps the place for it: a redactor that each record passes before it is hashed or written. Until then a secret is stored as the provider sent it, and `disco scan start` warns of that. The scanner is chosen when redaction is built: Betterleaks, or something better. | Redaction costs the most where databases already exist, because what they hold has to be redacted again for each new rule. Before a release a database can be deleted and scanned again. Cost: the history in such a database is lost with it. |
| Secret checksum | For when redaction is built. Unkeyed and 8 bits: SHA-256 over one fixed prefix plus the secret. | A reused secret always gives the same 8 bits; otherwise each extra copy would leak 8 more. There is no key to manage. With 8 bits, about 3,900 candidates survive a million-word dictionary, and each must be tried online. |
| Secret reads | A reviewed deny-list holds only two classes of read: an operation that mints a new secret on each call, and an operation whose answer is a stored secret's value where another planned call already shows that the secret changed. Every other read is called, and once redaction is built its secret paths are redacted to the marker with the checksum. The secret paths are those the API model marks sensitive: the model's marks are followed in all places, and no hint adds or clears one. `lambda:GetFunction` is called for a function's tags, and the time-limited link to the code that it returns is not saved. | A changed secret then shows as a change. A minted secret's checksum would differ on every scan, so it carries no signal, and the call leaves a live credential behind. For the second class, the scan role would need a grant that redaction does not limit, for no added signal. |
| Reads that write | A second reviewed deny-list names the read operations known to change the account. Generated plugins do not call them, with one exception: an entry may name a service-linked role, and is then called only when that role already exists. The scan output warns when a service-linked role is created during a scan. Such a role is found by its path `/aws-service-role/` and a creation time inside the scan window. | The flags of AWS's IAM Service Reference, which filter out write actions, miss these operations. |
| File at rest | disco does not encrypt the inventory file: mode 0600, plus the machine's disk encryption. | Not recorded. |
| Durability | SQLite's `synchronous=NORMAL`, with a full sync at each checkpoint on macOS. | SQLite's documentation says that with `NORMAL` a power cut cannot corrupt the file but may roll back the last commits. A unit lost that way is scanned again. On macOS an ordinary sync does not reach the drive. Inferred, not tested: the file stays sound on macOS with the full sync at checkpoints only. The macOS setting and its test wait until disco is built for macOS. |
| Crash safety | The crash-safety measures listed under Operations. | They keep a crash from leaving corrupt or half-written data. |
| Foreign keys | The store's read and write connections enforce the schema's foreign keys. `db migrate` alone runs with enforcement off. | SQLite enforces a foreign key only on a connection that turns enforcement on ([SQLite](https://www.sqlite.org/foreignkeys.html)). With it on, a row that points at a missing row fails inside the unit's transaction, and nothing of that unit is stored. Not measured: what the check costs per row. |
| Migration order | `db migrate` takes SQLite's write lock, stops if a scan lock with a fresh heartbeat exists, has a second connection make the safe copy, and then runs every pending migration in that one transaction. Its two connections are its own, with foreign-key enforcement off, and `PRAGMA foreign_key_check` runs before the commit. | No writer can slip in between the copy and the migration, and the file ends either fully migrated or untouched. With enforcement on, a table that other rows point to cannot be rebuilt. Migrations, under Data model, has the measurements, the cost and what the scan-lock check does not cover. |
| `db check` | It runs SQLite's `integrity_check` and its `foreign_key_check`, and fails when either reports a problem. | `integrity_check` "does not find FOREIGN KEY errors" ([SQLite](https://www.sqlite.org/pragma.html)). |
| Network filesystem | No detection. The documentation says not to keep the database on a network filesystem. | SQLite's write-ahead log does not work there. The reason for not detecting one is not recorded. |

**Testing and diagrams**

| Topic | Decision | Why |
| --- | --- | --- |
| Testing | A sandbox account per provider, scanned live by a command that is run by hand after each change to the plugin and before each release. A scheduled job for it comes after release 0.1. Nothing from the sandbox is committed, so no recorded responses are replayed in CI. | What recordings alone would test is small: the SDK's own decoding of real answers, and real quirks, which made-up test cases already pin. Their cost is a tool to rewrite them, stale files, a weekly pull request and sandbox data in a public repository. Cost of having none: a break that only real answers show is found when the live scan is next run, and no check in CI notices that nobody ran it. Why no schedule yet: part 7 of Provider plugin code structure. |
| CI speed | Pull-request CI is as fast as reasonably possible. It is a goal, with no target and no limit, and the measure is the time a developer waits for the result. The tests run in two tiers, and no test has a short form. Every pull request runs `make check`. Every push to main runs `make check-full`, which is `make check` with the slow tests: the crash test with the race detector, which `make check` runs without it, and the scan of a million fake resources. The tests that need the live sandbox or a platform that disco is not yet built for run in neither. | Not recorded, for the goal. The two tiers: with both slow tests in it, `make check` took 723 seconds on the development machine (measured on December 17, 2026, one run), which is too long to wait for before a commit and on a pull request. Cost of the tiers: a defect that only the full suite finds shows on main, after the merge. The wait counts, and not the billed minutes, so a parallel job is allowed where a measurement shows that it shortens the wait by more than the start-up it adds. Cost: the wait grows with the slowest test, and each parallel job adds runner time, which Ubicloud bills by the minute ([Ubicloud](https://www.ubicloud.com/docs/about/pricing), read second-hand on December 13, 2026). Not checked: whether a job shorter than a minute is billed as a whole one. |
| CI runners | Every CI job runs on a Ubicloud runner, and none on a runner that GitHub hosts. That holds for the jobs that use credentials too: release signing, build provenance and the live sandbox scan. It holds for a job for macOS or Windows as well. Not designed: how such a job meets it, because Ubicloud's quickstart names runners for Linux only. | Not recorded. Cost: Ubicloud's machines hold what a job holds while it runs, which is the job's GitHub token, the release role's right to sign and the sandbox's scanning role, and Ubicloud's GitHub app holds rights in every repository of the organization at all times. Threat model and release integrity has the detail. What that app can do in a repository is not checked; Open questions has it. |
| Diagrams | The CLI exports relationships as draw.io files: rich, laid out to need little rearranging, with colors and shapes supplied by each provider plugin. D2 is the planned second format. | draw.io is the one common format that stores positions, editable shapes and per-shape data in the same file. The theme comes from the plugin because future providers are unknown. |
| Icons | Colors and shapes in the first release with diagrams. Icons are optional: by URL later, and embedded only after a legal read. Candidate (not confirmed): the details of icon delivery. | Provider icons are not under the MIT license. By URL, the user's machine fetches the provider's package and disco redistributes nothing. Embedded, the plugin redistributes the files, which the provider's terms must allow. |
| Layout | The first release with diagrams ships whichever layout wins the layout spike. An EPL-2.0 engine is allowed in 0.x, and a legal read is needed before 1.0. Candidate (not confirmed): the layout engine. | Both candidate engines are EPL-licensed and the release is MIT. Diagrams do not wait for the legal read. |
| TUI diagram | A simple diagram for one resource to a chosen depth, on Lip Gloss's canvas and layers. Boxes when the pane is wide, a tree when it is narrow. More than 8 neighbors of one type fold into one counted node. | A PoC picked the canvas: the alternative, mermaid-ascii, failed on correctness, with lines that mislead and a crash on a self-reference. Past depth 1 the boxes do not fit 80 columns with edge labels, and the tree drew the same neighborhood in 58 columns. |
| `diagram` command | Its flags are those under Diagram export, without `--icons` and `--icons-from`. | Those two flags are designed when icons are. |

**TinyGo: no, on current evidence.** The tool builds with standard Go. TinyGo was considered only as a route to a smaller binary, which the Binary size section pursues directly. TinyGo's own compatibility table for linux/amd64 shows `net` and `net/http` passing their standard-library tests. It shows `reflect`, `encoding/json`, `encoding/xml`, `crypto/x509`, `crypto/sha256`, `database/sql`, `os/signal` and `syscall` as importable but failing theirs ([TinyGo](https://tinygo.org/lang-support/stdlib)). Cloud SDKs, a SQLite driver and a terminal UI sit on exactly those packages.

**The names follow FOCUS 1.4.** FOCUS 1.5 was published on December 3, 2026 ([FOCUS releases](https://github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS_Spec/releases), read on December 12, 2026). Only `AvailabilityZone` has been read against 1.5, and whether the other names move to it is under Open questions. The Steering Committee ratified FOCUS 1.4 on June 4, 2026, adding the Invoice Detail and Billing Period datasets ([FinOps Foundation](https://www.finops.org/insights/introducing-focus-1-4/)). FOCUS is a billing specification. Its four datasets define no resource relationships, quotas, partitions or change records, so those concepts take plain names.

**100% coverage is a direction.** Providers add resource types continuously. Not verified: none of the providers' own inventory indexes covers every type. The design treats coverage as a ratio per provider that the tool reports and a scheduled job tracks.

## Non-goals

What disco will not do. Most of these restate decisions above.

- **Change a cloud.** It detects and records. It never writes, fixes or reverts.
- **Read data.** Control-plane configuration only: no objects, rows, messages or secret values.
- **Schedule itself.** No daemon and no scheduler. Cron or CI runs it.
- **Say who, or exactly when.** A change is dated between two scans. Audit logs can answer both and are the later enrichment.
- **Store costs.** A FOCUS import reads which resources are billed, never what they cost.
- **Judge what it finds.** No policy checks, compliance rules or security findings. Other tools can read the views.
- **Cross identities.** A scan has one identity, and disco assumes no role into another account. On AWS that means one profile per account: `--profile` repeated, one scan each, in sequence.
- **Encrypt the inventory file.** Mode 0600, plus the machine's disk encryption.
- **Grade or vouch for third-party plugins.** The core runs a plugin it cannot verify as first-party only when the user opts in, and after a warning. Out of scope: a partner grade, a store of other publishers' keys, a plugin registry, Sigstore verification inside the core, and a signed revocation list.

## FOCUS mapping

FOCUS is a billing specification. Where FOCUS 1.4 defines a term, the CLI and the schema use it verbatim. Where it does not, they use a plain name in the same style. The aim is no second vocabulary for something FOCUS already names, not conformance.

A FOCUS concept keeps its exact column ID: `SubAccountId`, never `AccountId`. Everything else is plain Pascal case with the same `Id` and `Name` suffixes. A small test rejects the usual synonyms as column names: `AccountId`, `ProviderName`, `SubscriptionId`, `ProjectId`, `Location`, `Zone` and `Labels`.

| FOCUS column ID | AWS | Azure | Google Cloud |
| --- | --- | --- | --- |
| `ServiceProviderName` | AWS | Microsoft | the name Google's own export uses |
| `BillingAccountId` | management account | billing account (EA) or billing profile (MCA) | Cloud Billing account |
| `SubAccountId` | member account | subscription | project |
| `RegionId`, `RegionName` | us-east-1 | eastus | us-central1 |
| `AvailabilityZone` | us-east-1a | zone 1, 2, 3 | us-central1-a |
| `ServiceName`, `ServiceCategory`, `ServiceSubcategory` | the API model's service title until a FOCUS import supplies the billing name; the two enums come only from an import | same | same |
| `ResourceId` | ARN | ARM resource ID | full resource name |
| `ResourceName`, `ResourceType`, `Tags` | name, type, tags | name, type, tags | name, asset type, labels |

The account rows follow the FOCUS appendix on grouping constructs and Microsoft's own mapping ([FOCUS](https://focus.finops.org/docs/specification/v1-1/sections/appendix/grouping-constructs-for-resources-and-or-services/), [Microsoft](https://learn.microsoft.com/cloud-computing/finops/focus/convert)). Providers further down the roadmap are mapped when their plugins start, following the provider's own FOCUS export where one exists. The value for AWS comes from real, anonymized exports: measured on December 24, 2026, `ProviderName` is `AWS` in all 9,441 AWS rows of the FinOps Foundation's [FOCUS 1.0 sample data](https://github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS-Sample-Data). Inferred: an export with the later name of the column keeps the value.

FOCUS and an inventory pull apart at these points:

- **Provider is gone.** FOCUS 1.4 removed `ProviderName` and `PublisherName`; the terms are `ServiceProviderName`, `HostProviderName` and `InvoiceIssuerName` ([release notes](https://www.finops.org/insights/introducing-focus-1-4/)). The CLI noun is therefore `service-provider`, never `provider`.
- **Host provider.** `HostProviderName` equals `ServiceProviderName` unless the host is chosen by the customer or exposed ([column definition](https://focus.finops.org/docs/specification/v1-4/columns/cost-and-usage/host-provider-name/)). The schema stores it anyway, because marketplace resources inside a cloud account are where the two differ.
- **Service is a billing term.** FOCUS defines a service as an offering that can be purchased. SDKs are organized by API namespace. An AWS transit gateway is created through the EC2 API, yet its usage is reported under Amazon VPC ([AWS billing codes](https://docs.aws.amazon.com/vpc/latest/userguide/vpc-billing-usage-reports.md)). So there are two columns: `ServiceName` holds the billing name, and `ApiService` holds the namespace the collector called. Until a FOCUS export is imported, `ServiceName` holds the service title from the provider's API model, which can differ from the billing name. An import replaces it for the resources the export lists.
- **ResourceType stays API-native.** `ResourceType` holds the provider's own type name, such as `AWS::EC2::Instance`. A billing export may carry a display name instead: Microsoft's mapping looks one up for each ARM type ([Microsoft](https://learn.microsoft.com/cloud-computing/finops/focus/convert)). Joins to billing data therefore use `ResourceId`.
- **No word for the rest.** Partition, relationship, quota, scan and change have no FOCUS term and take plain names. Organization hierarchy above the Sub Account (OUs, management groups, folders) is modeled as resources joined by relationships. Those relationships have the type `References`, as every relationship has for now. Types that say more are designed later.

Timestamps are UTC ISO 8601, absent values are null rather than empty strings, and `Tags` is one JSON object, as FOCUS formats them. The FOCUS version is pinned in a metadata row, so a rename in a later version is a migration.

## System shape

Two front ends call one application layer inside a core that links no cloud SDK. Each service provider runs as its own executable, a plugin, on the far side of a process boundary.

```mermaid
flowchart TB
  subgraph core["disco, the core: one process, no cloud SDK"]
    cli["CLI (cobra)<br/>commands, flags, JSON output"]
    tui["TUI (Bubble Tea v2)<br/>scan launcher, result browsers"]
    app["app: use cases<br/>StartScan, ListResources, ListChanges, Export:<br/>the only API the front ends call"]
    engine["engine<br/>runs scan units, passes records<br/>through the redactor,<br/>classifies every outcome"]
    store["store: an interface<br/>SQLite today, pure Go;<br/>versions, changes, queries"]
    host["plugin host<br/>starts provider executables,<br/>multiplexes requests"]
    cli --> app
    tui --> app
    app --> engine
    app --> store
    app -- "starts plugins" --> host
    engine --> store
    engine -- "requests scan units" --> host
  end
  subgraph providers["provider plugins: the plugin module plus one SDK each, installed on demand"]
    aws["disco-aws"]
    azure["disco-azure"]
    gcp["disco-gcp"]
  end
  host -- "JSON Lines over stdio,<br/>across the process boundary" --> providers
```

*Layers and dependencies: 5 layers, 3 provider plugins. A core with no cloud SDK; each provider is its own executable.*

Arrows point at what a layer calls. Each plugin links one cloud SDK plus `plugin`, the shared module that defines the records and the wire protocol.

- **engine** owns scheduling, concurrency limits, time-outs, the call of the redactor and outcome classification. Providers only list, and each SDK retries its own throttled requests inside the plugin.
- **store** is an interface with one implementation today. One writer goroutine commits once per scan unit. A scan unit is one collector run in one scope: collector, Sub Account, Region. Everything a unit produces is written in one transaction, so a unit is either all there or absent.
- **plugin host** starts one provider process per scan and multiplexes requests over its stdin and stdout. A crashed plugin costs units that end as `Failed`, never a corrupt database. A plugin that stops answering is killed and restarted, and the units it held fail the same way. The host makes the plugin's pipes itself and starts each plugin in a process group of its own; Transports says why. It also starts a plugin outside a scan where a use case needs one, as `service-provider policy` does to read the descriptor. Install starts no plugin.
- **app** exposes use cases and a progress event stream. Neither front end holds SQL or talks to a plugin. The app calls the plugin host for every use case that needs a plugin outside a scan. Among them are printing a plugin's policy, the checks of `doctor`, and `import focus`. The app installs, upgrades, uninstalls and verifies plugins itself, with what `internal/release/` reads of a release. A scan reaches the host through the engine.

**Installing and verifying a plugin.** A plugin has releases of its own, apart from the core's.

- **Install.** The core downloads the plugin's own release for the platform and verifies it: first the release's signed manifest against a public key embedded in the core, then the archive's SHA-256 against the manifest.
- **Check at each start.** The manifest also lists the SHA-256 of each platform's executable, and the core keeps the manifest and its signature beside the installed plugin. Each time it starts a plugin, the core verifies that signature again and hashes the executable.
- **First-party.** A plugin that passes this check is first-party. Any other plugin is refused, unless the user has turned on the setting that allows unverified plugins; it then runs after a warning that names it.
- **Where a first-party plugin comes from.** Its own repository, icearp/disco-\<key>.
- **Another publisher's plugin.** It is installed by naming its GitHub repository, and it is unverified. Its install is refused before anything is downloaded unless the setting that allows unverified plugins is on. It is also refused when an installed plugin already has its key. The release must have the first-party form, without a signature the core can check: the core reads the key, the version and the contract version from its `manifest.json`, checks the archive's SHA-256 against it, unpacks only the one executable, and records the repository beside the plugin so that the upgrade and `doctor` commands know the source. A release with no manifest is refused. That hash check catches a broken download and nothing more, because the publisher writes the manifest.
- **Downgrade.** An upgrade to a version lower than the installed one is refused unless the user asks for a downgrade, with `--allow-downgrade`, and names the release by `--version` or by `--from`.
- **Contract version.** A plugin that speaks another major version of the contract is refused, with a message that says which side to upgrade.
- **During a scan** nothing is downloaded.

```text
icearp/disco                the core's repository; module github.com/icearp/disco, builds disco
  cmd/disco/                cobra commands
  internal/app/             use cases shared by CLI and TUI
  internal/engine/          unit expansion, scheduling, outcomes
  internal/change/          the change rules: old and new records in, changes out; no SQL
  internal/change/changetest/  the golden scenarios of the change rules
  internal/canon/           stored form, hash form, paths and diffs
  internal/canon/canontest/ for tests: the stored form's golden vectors, a generator of documents, and applying a diff
  internal/host/            plugin start-up and transport selection
  internal/release/         a plugin release: its manifest, the signature, the archive and the download
  internal/release/releasetest/  for tests: releases, keys that sign them, and a stand-in for github.com
  internal/fakeprovider/    the fake provider that the core's tests scan
  internal/endtoend/        tests only: the crash test and the million-resource test, each core and plugin a process
  internal/redact/          the place for secret redaction, which is not built
  internal/store/           Store interface and conformance suite
  internal/store/storetest/ the conformance suite, in a package of its own under internal/store/
  internal/store/sqlite/    the one implementation today
  internal/focus/           FOCUS 1.4 column IDs and the synonym test
  internal/tui/             Bubble Tea front end
  plugin/                   a module of its own, github.com/icearp/disco/plugin, tagged plugin/vX.Y.Z:
                            records, Provider interface, transport seam, JSON Lines transport,
                            typed errors, FOCUS CSV reader; standard library only
  plugin/transporttest/     the transport conformance suite. Candidate (not confirmed)
  go.work                   not committed; see Repositories below

icearp/disco-aws            one repository per plugin; builds disco-aws
  ...                       generated collectors around a thin runtime; part 1 of Provider plugin code structure has the layout
  gen/                      the collector generator; it reads AWS's API definitions
  gen/hints/                declarative hints and the two deny-lists
icearp/disco-azure          builds disco-azure
icearp/disco-gcp            builds disco-gcp
```

**Repositories.** The core and each plugin have a repository of their own.

- **The contract module.** The contract package stays in the core's repository as a Go module of its own, so a plugin depends on `github.com/icearp/disco/plugin` at a tagged version and never on the core. A change to the contract is therefore two steps: tag the contract module, then raise the version each plugin requires. By Go's module rules, a second major version of the contract would change that import path to end in `/v2`.
- **The core's module** sits at the root of its repository. It requires the contract module at a tagged version, as a plugin does, and its `go.mod` has no `replace`. So a change to the contract reaches the core in the same two steps: tag the contract module, then raise the version the core requires. The first tag is `plugin/v0.1.0`.
- **A plugin's repository** holds its own generator, hints and deny-lists. A hint is a declarative exception that the generator reads, used only where no general rule and no published provider metadata gives a fact. The two deny-lists name denied read operations: certain reads of secrets, and reads known to change the account. Part 5 of Provider plugin code structure has the rules. Nothing is shared between providers until a second provider shows what is common, apart from the `plugin` module.
- **No recordings.** Nothing from the sandbox, the account per provider that the live tests scan, is committed. Recorded responses would test little beyond the SDK's own decoding, and would cost a tool to rewrite them, stale files and sandbox data in a public repository. Part 7 of Provider plugin code structure has the tests.
- **No `go.work` file is committed.** A developer who changes both modules makes one locally, and CI makes one when it tests a contract change that is not tagged yet. Go's module reference calls committing it "generally inadvisable" ([Go](https://go.dev/ref/mod#workspaces)). The quote was read second-hand on December 7, 2026.

## Provider contract

A provider is a separate executable that implements one Go interface and serves it over a transport: JSON Lines today. It imports only `plugin`, a standard-library-only module, plus its own SDK.

Notes on the code below:

- Field names mirror column IDs, so `Id` rather than Go's usual `ID`, and `Api` rather than `API`. Silence that lint rule once.
- Candidate (not confirmed): the value of `MaxRecordBytes`, 16 MiB. It waits for measurements of real records; Open questions has the sandbox figures.

```go
package plugin

type Provider interface {
	Descriptor() Descriptor // static; needs no credentials
	Open(ctx context.Context, opts map[string]string) (Session, error)

	// Icons streams the icons the theme marks Embedded. A theme without any yields nothing.
	Icons(ctx context.Context) iter.Seq2[IconData, error]

	// ImportFocus reads one FOCUS export file, CSV or gzip CSV, and streams the resources it bills.
	// It fails with ErrUnsupported unless Descriptor.FocusImport is set. Neither method needs credentials.
	ImportFocus(ctx context.Context, path string) iter.Seq2[BilledResource, error]
}

// Serve runs the chosen transport on stdin and stdout until the core hangs up.
// A plugin's main is one line: func main() { plugin.Serve(aws.New()) }
func Serve(p Provider) error

type Descriptor struct {
	Key                 string      // "aws"; the plugin installs as disco-aws
	ServiceProviderName string      // spelled as the provider's own FOCUS export spells it
	ContractVersion     string      // "1.0": the contract this build speaks; the core requires the same major number
	Options             []Option    // provider flags: profile, tenant, organization
	Collectors          []Collector // the catalog: everything this build can collect
	FocusImport         bool        // the provider publishes a FOCUS export this plugin can read
	Transports          []string    // wire transports this build speaks; "jsonl" is always among them
	Theme               Theme       // colors, shapes, group styles and an optional icon set
	Policies            []string    // the read-only policy a scan needs, as finished documents in the provider's own form
	Coverage            *Coverage   // the catalog against a published list of types; nil where the plugin has no such list
}

// Coverage compares a catalog with a published list of the provider's resource types.
type Coverage struct {
	List    string            // the list's name, with its date or version
	Types   []string          // the resource types of the list
	FoundIn map[string]string // a type the catalog does not name: the catalog's type that has it, as a part or under another name; one of them where several do
	Gaps    map[string]string // why a type is not collected, where that is known
	Hints   int32             // hand-written exceptions the collectors were generated with
	LeftOut []string          // read operations never called, because their answer holds a secret or because they change the account
}

// Option is one provider flag on scan start.
type Option struct {
	Name     string // "profile" becomes --profile
	Help     string
	Identity bool // it selects the identity: repeating the flag runs one scan per value
}

type Collector struct {
	CollectorId   string   // "aws.ec2.instance"
	ApiService    string   // "ec2"
	ServiceName   string   // the service title in the provider's API model
	ResourceTypes []string // types whose completeness this collector vouches for
	Replacement   map[string]string // per type, what shows a replacement: UniqueId | CreatedTime | None
	Level         Level    // the scope it runs once in
	Permissions   []string // read-only actions it calls
	RunsAfter     []string // CollectorIds whose units must finish before this one's; the core orders the units
	Parents       []string // the entries of RunsAfter that this collector lists its resources under

	// Five lists of paths, in the grammar under Canonical form, each starting inside Properties.
	Fields      []string // every path this collector can emit
	Volatile    []string // paths left out of the content hash
	SecretPaths []string // paths that always hold a secret
	Ordered     []string // lists whose order is content; the core sorts every other list for the hash
	References  []string // paths whose value names another resource

	SchemaHash string // fingerprint of the five lists
}

type Level string

const (
	PerSubAccount Level = "PerSubAccount"
	PerRegion     Level = "PerRegion"
)

type Session interface {
	Identity() Identity // who the SDK's default credential chain resolved to
	Partitions(ctx context.Context) ([]Partition, error)
	SubAccounts(ctx context.Context, p Partition) ([]SubAccount, error)
	Regions(ctx context.Context, a SubAccount) ([]Region, error)

	// CheckPermissions asks the provider which permissions of a scan of the whole catalog the identity lacks
	// in one Sub Account. Each permission of such a scan is one that the provider says the identity has, or is
	// in Missing or in Unknown. The error is ErrUnsupported where the provider has no such question.
	CheckPermissions(ctx context.Context, a SubAccount) (PermissionCheck, error)

	Collect(ctx context.Context, u Unit) iter.Seq2[Record, error]
	Close() error
}

// Identity is stored with the scan, as the record of who ran it.
type Identity struct {
	PrincipalId  string            // the lasting principal: for an assumed role, the role and not the session
	SubAccountId string            // where the credentials live; empty if the provider has no such notion
	Attributes   map[string]string // provider detail, such as the tenant
}

type Partition struct {
	PartitionId   string // "aws", "aws-cn", "aws-us-gov"; one fixed value where a provider has no partitions
	PartitionName string
}

type SubAccount struct {
	SubAccountId   string
	SubAccountName string
	SubAccountType string
	PartitionId    string
	BillingAccount BillingAccount // zero when the identity cannot see it
}

type BillingAccount struct {
	BillingAccountId   string
	BillingAccountName string
	BillingAccountType string
}

type Region struct {
	RegionId          string
	RegionName        string
	AvailabilityZones []string
}

// PermissionCheck is what the provider says about the permissions of an identity.
type PermissionCheck struct {
	Missing []string          // permissions the identity does not have
	Unknown map[string]string // permissions with no clear answer, and why
	Limits  []string          // for a reader: what the provider's answer leaves out
}

type Unit struct {
	CollectorId  string
	PartitionId  string
	SubAccountId string
	RegionId     string // empty for collectors that are not regional
}

// Record is a Resource, a Quota or, last in a stream, a Complete.
type Record interface{ record() }

// Complete is the claim that a unit's listing was whole. The plugin's runtime yields it last,
// and only when every list call returned its last page and no response said it was partial.
// A stream that ends without it is not complete.
type Complete struct{}

type Resource struct {
	ResourceId       string // the provider's fully qualified ID (ARN, ARM ID, full resource name), or a derived ID where it issues none
	ResourceName     string
	ResourceType     string // the provider's API-native type name
	SubAccountId     string
	RegionId         string
	AvailabilityZone string
	Tags             map[string]string
	CreatedTime      string          // creation time as the provider reports it; decides a replacement only when UniqueId is empty
	UniqueId         string          // the provider's own immutable ID, when it issues one
	ParentResourceId string          // the parent's ResourceId when the collector lists this resource under a parent; else empty
	ManagedBy        string          // empty for the account's own; "ServiceProvider" for a provider-owned item in use; "OtherAccount" for another customer's
	OwnerAccountId   string          // the owning account, only when it is another account's 12-digit ID; the raw owner stays in Properties
	OwnerAccountName string          // that account's name in the provider's list of known accounts; empty when it has none
	KeepIfReferenced bool            // a provider-owned item no list filter vouches for: the core drops it at the end of a scan unless a stored reference points to it
	Properties       json.RawMessage // the provider's own description, unredacted, lists as returned
	Relationships    []Relationship  // the edges this description carries
	Unread           []Unread        // calls that could not read this resource; nil when all could
}

// A Relationship belongs to the resource version it arrives with.
type Relationship struct {
	RelationshipType string // References only, for now; more descriptive types come later
	PropertyPath     string // the property that holds the reference; a list step is [*], never an index
	TargetResourceId string // fully qualified, or the target's unique ID where the provider gives only that
}

// Unread is a call about one resource that was denied or found nothing. What it would have
// returned is absent from the record, and the hash covers the list.
type Unread struct {
	Operation string // "GetBucketPolicy"
	Code      string // AccessDenied | NotFound
}

type Quota struct {
	QuotaId      string
	QuotaName    string
	ApiService   string
	SubAccountId string
	RegionId     string
	QuotaLimit   float64  // not Limit, which SQL reserves; field names are column IDs
	QuotaUsage   *float64 // nil when the provider does not report usage
	QuotaUnit    string
	Adjustable   bool
}

// BilledResource is one resource a FOCUS export bills. No cost column is read.
type BilledResource struct {
	ResourceId         string // canonical, as a collector would emit it
	SubAccountId       string
	ServiceName        string // the billing name
	ServiceCategory    string
	ServiceSubcategory string
	BillingPeriodStart string // UTC ISO 8601
}

type IconData struct {
	IconId string
	Data   []byte // SVG or PNG; must match the icon's Sha256 in the theme
}

// MaxRecordBytes caps one record on every transport. 16 MiB is a candidate value, not confirmed.
const MaxRecordBytes = 16 << 20

// The closed set of errors. Each travels as the code in its comment, on a stream's end line.
// Anything else travels as Internal, and context.Canceled as Canceled.
var (
	ErrAccessDenied       = errors.New("access denied")                 // AccessDenied
	ErrNotEnabled         = errors.New("service or region not enabled") // NotEnabled
	ErrUnsupported        = errors.New("not supported in this scope")   // Unsupported
	ErrCredentialsExpired = errors.New("credentials expired")           // CredentialsExpired; stops the scan
	ErrThrottled          = errors.New("throttled")                     // Throttled; the SDK's own retries ran out
	ErrUnavailable        = errors.New("provider unavailable")          // Unavailable; a provider or network fault
	ErrRecordTooLarge     = errors.New("record too large")              // RecordTooLarge; over MaxRecordBytes
)
```

On the wire each line is one JSON object. The left column shows who writes it and is not part of the line.

```text
core    {"id":1,"op":"describe"}
plugin  {"id":1,"descriptor":{"Key":"aws","ContractVersion":"1.0"}}
core    {"id":2,"op":"open","options":{"profile":"prod"}}
plugin  {"id":2,"identity":{"PrincipalId":"arn:aws:iam::123456789012:role/audit","SubAccountId":"123456789012"}}
core    {"id":7,"op":"collect","unit":{"CollectorId":"aws.ec2.instance","PartitionId":"aws","SubAccountId":"123456789012","RegionId":"us-east-1"}}
plugin  {"id":7,"resource":{"ResourceId":"arn:aws:ec2:us-east-1:123456789012:instance/i-0abc","ResourceType":"AWS::EC2::Instance"}}
plugin  {"id":7,"end":true,"complete":true,"records":1}
```

- **One interface, any transport.** Provider authors implement `Provider` and call `plugin.Serve`. Tests run the same interface in-process, so the fake provider needs no executable.
- **Named for what it provides.** The shared module is `plugin`. `plugin.Serve` is what the usual Go plugin library calls the same step ([go-plugin](https://pkg.go.dev/github.com/hashicorp/go-plugin)), and the Go blog asks for a name that tells clients what a package contains ([Go blog](https://go.dev/blog/package-names)). The standard library also has a package called `plugin`, which this design never imports.
- **Complete means `end` with `complete`.** A unit's listing counts as complete only when its end line carries the claim. The plugin's runtime makes the claim, and the generator never emits it. It is made only when every list call returned its last page and no response said it was partial. A list call can also answer with the error that a hint names as "there is nothing to list", and one about a parent, or about an item of another list call, that it is gone or has nothing of the kind. The end line also carries the number of records sent, and the core fails the unit when it received a different number. A stream that ends any other way is not complete, and only a complete unit permits a `Deleted` change.
- **A call about one resource never ends the listing.** The list call alone decides which resources exist. When a later call about one resource fails, its error is sorted one of three ways:
  - Not configured: the member is simply absent, as when S3 answers `GetBucketCors` with an error for a bucket that has no CORS rules ([Boto3](https://boto3.readthedocs.io/guide/s3-example-configuring-buckets.html)).
  - Denied, or the resource is gone: what the call would have returned is absent, the call is listed in the record's `Unread`, and the stream goes on. Where a later read of the resource is answered, it is not gone, and the plugin takes the error for a setting that is not configured.
  - Anything else ends the stream.

  The hash covers `Unread`, so a steady denial changes nothing, and losing or gaining access shows once, as `Modified`. A resource deleted between the two calls is listed as unread in this scan and is `Deleted` in the next. The core adds up the unread calls per unit, and `scan units` shows the count.
- **What the claim cannot see.** A provider that leaves resources out of a list without saying so. Azure Resource Graph returns no results for what the identity may not read, and for a list of subscriptions it gives no sign that the result is partial ([Microsoft](https://learn.microsoft.com/azure/governance/resource-graph/overview)). A lost role would read as deletions. Not chosen: holding a large deletion until a second scan confirms it, because a lasting cause passes the second scan too, every real mass deletion would be reported a scan late, and no threshold fits both a small unit and a large one.
- **Edges travel with their resource.** A resource record carries the relationships its description shows, each to the ResourceId of its target. Where the provider gives only the target's unique ID, such as `vpc-…` in EC2, the edge has that ID as it is. The core hashes and stores the edges with that version as they were sent, and finds the resource when it reads: "Edges to a unique ID", under Data model, has the rule.
- **Typed errors become outcomes.** They travel as an `error` code on the `end` line, and the engine turns the code into the unit's outcome. An error after some records arrived is `Partial`, and an unknown one is `Failed`. Scan and change semantics has the table of outcomes.
- **The plugin declares order, the core applies it.** A plugin sends each list as the provider returned it and names, in `Ordered`, the lists whose order is content. The core sorts the rest for the hash, after redaction. Canonical form, under Scan and change semantics, has the rules.
- **Requests are multiplexed by `id`.** One plugin process serves a whole scan, and the engine sets the concurrency.
- **Stdout is protocol only.** Logs and SDK diagnostics go to stderr.
- **Credentials stay native.** The plugin inherits the environment, so the SDK's default chain behaves as it does for the provider's own tools: `config.LoadDefaultConfig` for AWS, `azidentity.NewDefaultAzureCredential` for Azure and Application Default Credentials for Google Cloud. The core stores the resolved identity with each scan and never a credential.
  - On AWS one kind of profile needs help. The SDK for Go refuses a role whose source profile is signed in with `aws login` ([issue 3446](https://github.com/aws/aws-sdk-go-v2/issues/3446), open on December 24, 2026). The SDK does accept a source profile with a command that gives credentials, and where a profile has both it uses the login. So the plugin loads such a profile once more, with a made-up command added to the source profile in a temporary file. The command never runs, and every setting of the profile counts. Not covered: a profile that is its own source profile, where the SDK refuses such a command. The code goes when the SDK is fixed.
  - Candidate (not confirmed): the plugin asks `us-east-1` where the configuration names no Region, and finds the account's Regions with `account:ListRegions`.
- **Secrets cross the pipe, not the disk.** Properties arrive unredacted over a local pipe between two processes of the same user. They reach the disk as they are until redaction is built, as Secret redaction says.
- **FOCUS import is an optional capability.** A plugin sets `FocusImport` only when its provider publishes a FOCUS export. It then parses that export and streams billed ResourceIds, already canonical, over the same wire. A provider with no official export leaves it unset.
- **The catalog comes from the running plugin.** The catalog is the descriptor's list of everything a plugin build can collect. Help, the coverage report and the TUI pickers start the plugin and ask it. disco keeps no copy: starting `disco-aws` and reading its descriptor adds about 8 ms. That is the difference of two medians of 20 runs each, on December 27, 2026 on linux/amd64: `service-provider policy aws` took 26 ms, and `service-provider list`, which only hashes the executable, 18 ms. A copy could be out of date after an upgrade of either.
- **Two parts for `coverage` and `doctor`.** `Descriptor.Coverage` carries the whole list of types and not totals, so the core counts by itself and can name each type that is missing. `CheckPermissions` is a call of a session, because the answer depends on the identity. A plugin built before `plugin/v0.1.2` has neither: its `Coverage` is nil, and it answers the call with `Unsupported`.
- **The theme travels with the catalog.** The descriptor also carries the provider's diagram theme, with an icon manifest if it has icons, and a plugin that embeds them answers one more op, `icons`. Diagram export has the types.
- **Contract version.** The core and each plugin are released separately, so the contract has a version of its own, and the core runs a plugin only when the major number matches. The contract version is two numbers, MAJOR.MINOR. A plugin reports the version it speaks in its first answer. The minor number tells the core which optional parts a plugin has, from disco's own first release on: until then it stays 0.1.

### Transports

The wire is JSON Lines over stdio, and it sits behind a seam so that protobuf over gRPC can be added later as an optional second transport. Adding it would change no provider, no engine code and no default binary.

**Why JSON Lines now.** Measured on December 2, 2026, with plugin and core as separate processes.

| Measure | JSON Lines over stdio | protobuf over gRPC |
| --- | --- | --- |
| Added to a stripped binary that has an HTTPS client | Nothing | 3.5 MB with `grpcnotrace`, 5.7 MB without |
| One million 4 KB records, plugin to core | 45 s, 75 CPU-seconds | 13 s, 22 CPU-seconds |
| The same with the full parse that redaction needs | 73 s, 129 CPU-seconds | 44 s, 78 CPU-seconds |
| One record on the wire | 4.0 KB | 3.5 KB |
| Streaming, cancellation, flow control | This project must build and test them | Built in |
| A slow reader on one stream | Every stream waits: there is one pipe | Only that stream waits |
| Schema | The Go types in `plugin` | A `.proto` file, with generated code for other languages |
| Reading the wire | Any text tool | Needs tooling |
| Needs a socket | No | No: it ran over stdin and stdout at the same speed |

JSON Lines keeps `plugin` standard-library-only and the binaries small, and anyone can read the wire. Most of each record is the provider's own JSON either way, so protobuf saves little space. gRPC's gains are CPU and ready-made streaming. The CPU gap is about 53 seconds per million records. Inferred: that is small beside provider API time. It stays an inference until scans are measured.

The run used 2 shared CPUs, Go 1.24.7, grpc-go v1.80.0 and 8 concurrent streams. JSON used the standard library. gRPC used a hand-written protobuf codec, its best case. HashiCorp's go-plugin, the usual Go plugin stack, runs gRPC over a Unix socket or TCP port that the plugin announces on stdout ([go-plugin](https://github.com/hashicorp/go-plugin/blob/main/docs/internals.md)). That is its convention, not a need of gRPC.

**The seam.** A transport carries the `Provider` interface and nothing else.

```go
// A Transport carries Provider across the plugin's stdin and stdout.
type Transport interface {
	Name() string                                            // "jsonl"
	Serve(p Provider, rw io.ReadWriteCloser) error           // plugin side
	Dial(rw io.ReadWriteCloser) (Provider, io.Closer, error) // core side: a Provider that forwards
}

// JSON Lines registers itself. Another transport registers when it is linked.
func Register(t Transport)
```

- **The interface is the contract.** Every op is a method on `Provider` or `Session`. A transport carries those methods and adds none, so providers and the engine never name a wire. Icons and FOCUS import are two more streaming methods, both on the provider.
- **Two call shapes.** A request with one response, or a request with a stream of records. The core calls and the plugin answers; a plugin never calls the core. Both shapes map one-to-one onto gRPC.
- **Stdin and stdout, always.** Every transport speaks over the plugin's two pipes. So nothing listens, secrets still cross a pipe, and a plugin exits when its stdin closes. Shutdown has one order: the core closes stdin, the plugin exits, and only then does the core stop reading stdout. Closing both ends at once killed the PoC's gRPC plugin with SIGPIPE in one run of eight. Inferred: that PoC is the one of December 2, 2026, described under Adding gRPC later, the only gRPC PoC this doc records.
- **The host owns the pipes.** The host makes the pipes for the plugin's stdout and stderr and gives the plugin their write ends. One goroutine waits for the plugin to exit. After the exit the readers get a short time to drain what the pipes still hold. Then the host closes its ends, and every request still open ends as for a plugin that died. Shutdown takes the same path after stdin is closed. The reason is a plugin that exits and leaves a process it started holding its stdout. Measured on December 13, 2026 with Go 1.27.5 on Linux: the host's read then did not end until that process exited; with pipes that Go's `os/exec` makes and a stderr that Go copies, `Wait` did not return either; and with a pipe that the caller made, `Wait` returned at the plugin's exit ([Go](https://pkg.go.dev/os/exec)). Candidate (not confirmed): the drain time, 2 seconds. Not designed: how long the host waits for a plugin to exit after it has closed the plugin's stdin, before it kills the plugin's group.
- **A process group per plugin.** Each plugin starts in a process group of its own. A kill goes to the whole group, because Go's kill "only kills the Process itself, not any other processes it may have started" ([Go](https://pkg.go.dev/os)), so a helper that a plugin started ends with it. On a second interrupt the core kills every plugin's group and exits without waiting. Measured on December 13, 2026 with Go 1.27.5 on Linux: a kill sent to the group ended a helper that had outlived its plugin; and where the core only exited, a plugin that ignored the closing of its stdin stayed alive, with its helper. Expected, from memory and not measured: an interrupt typed at the terminal reaches the core alone, where without a group of its own a plugin would receive it at the same moment. Not tested: a helper that prompts on the terminal, such as a credential process that asks for an MFA code. From memory, the system stops a process of a background group when it reads the terminal.
- **JSON Lines is mandatory.** `describe` always travels over it, and `Descriptor.Transports` says what else a plugin build speaks. The core picks a transport both sides have and starts the plugin with `DISCO_TRANSPORT` set. A plugin asked for one it lacks exits with an error.
- **One meaning on every transport.** Records arrive in order. A stream ends once, with the complete claim or with an error code from the closed set in `plugin`, and every end line carries the record count. Cancelling ends it at once on the core side, and late records are dropped. When the core stops reading, the plugin blocks. One cap on record size, `MaxRecordBytes`, applies everywhere. Candidate (not confirmed): its value, 16 MiB.
- **What a stream means where the lines above are silent.** Candidate (not confirmed), built in the `plugin` module and checked by the transport conformance suite:
  - The size of a record is the length of its JSON encoding, as Go's `encoding/json` writes it with `<`, `>` and `&` left as they are and with no line end. That is what a JSON Lines line carries as `resource` or `quota`.
  - A provider that yields a record after its complete claim ends that stream with `Internal`, and one that yields an error after it ends the stream with that error. The claim is not sent in either case. Inferred: sent as it is, the claim would let the core read the records after it as deleted.
  - A provider may yield a record or a pointer to one, and the core gets a value either way. A provider that yields no record and no error ends that stream with `Internal`. So does one that yields a record of a type of its own, which Go allows for a type that embeds one of the contract's records.
  - An error of the closed set reaches the core as that error, also when the provider wrapped it. Any other error reaches the core with the code `Internal`. None of the provider's own error values crosses a transport. The function `plugin.ErrorCode` gives the code of an error: it is empty for no error, and `Internal` for a deadline that passed.
  - When the core hangs up, the serving side cancels every stream that is open and waits until the provider has returned from each. Such a stream ends with an error of code `Internal` on the core's side, whether the provider yielded the cancellation or returned with no error. Every later call fails.
  - The in-process transport is a function of the `plugin` module, `InProcess`, and not a `Transport`: it takes a provider and returns it as the core sees a provider through a transport, with no pipe in between. It encodes and decodes each record, so the core's copy shares no memory with the provider's. It passes the answers of the other calls on as they are, and its errors carry the provider's text. Its hang-up does not close a session that the core left open. The conformance suite is the package `plugin/transporttest`, so that a transport in a module of its own can run it.
- **The lines the wire example does not show.** Candidate (not confirmed), built in the `plugin` module:

  ```text
  core    {"id":3,"op":"partitions"}
  plugin  {"id":3,"partitions":[{"PartitionId":"aws"}]}
  core    {"id":4,"op":"subAccounts","partition":{"PartitionId":"aws"}}
  plugin  {"id":4,"subAccounts":[{"SubAccountId":"123456789012","PartitionId":"aws"}]}
  core    {"id":5,"op":"regions","subAccount":{"SubAccountId":"123456789012"}}
  plugin  {"id":5,"end":true,"error":"AccessDenied","records":0}
  core    {"id":6,"op":"checkPermissions","subAccount":{"SubAccountId":"123456789012"}}
  plugin  {"id":6,"permissionCheck":{"Missing":["ec2:DescribeInstances"]}}
  core    {"id":7,"op":"cancel"}
  plugin  {"id":7,"end":true,"error":"Canceled","records":1}
  core    {"id":8,"op":"close"}
  plugin  {"id":8,"end":true,"records":0}
  ```

  - A request with one answer gets one line, which carries the answer: `descriptor`, `identity`, `permissionCheck`, or a list under the op's name. A list with nothing in it travels as an empty list. A request that fails gets an end line with the error code and no answer. `close` has nothing to answer with, so its answer is the end line alone. Every end line carries `records`: the end line of a stream also when it carries an error, and the end line of a request with one answer as 0, which the core does not check. To the core, a line that lacks what its op is answered with is an error of code `Internal`, and never an empty list.
  - `cancel` carries the id of the request to stop and gets no answer of its own. The stopped request ends as it would have, which for a provider that heeds its context is `Canceled`. A cancel for a request that has ended changes nothing, with the one exception at the end of this point. The core writes one when a call's context is cancelled, and when it stops reading a stream before its end. The lines that still come for that request reach nobody. A cancel for an `open` also closes the session that open made, while it opens or after it has answered: the core that cancelled never got that session, so nobody else could close it. The plugin takes that session away before it reads the next request and closes it apart from its reading, and a close that fails goes to the log. The plugin reads its requests without waiting for the provider, so a cancel and a hang-up are read while any call runs.
  - One plugin process holds one session at a time. `open` while a session is open or opening fails with `Internal`, and so does a request that needs a session when none is open. After `close`, `open` may come again. At a hang-up the plugin closes the session the core left open. The plugin closes a session only when the requests that use it have ended, so `close` after a cancelled stream waits for that stream's end line, and a provider never has its session closed under a stream that is still running. The wire names no session, so the plugin could not tell a call on a closed session from a call on one opened since: the core's side fails every call on a session it has closed, a second `Close` included, and writes no line for it.
  - The core makes no call from inside its loop over a stream. Inferred from "A slow reader on one stream: every stream waits": all answers come down one pipe in the plugin's order, so while the core holds a record of a stream and does not read on, that stream's next line blocks the pipe and no other call gets its answer. A call made inside the loop therefore may never return: it returns only if its answer comes before the plugin writes the stream's next line. A `close` there has no context to end it. The same holds for anything the loop waits for that needs another answer, such as a lock that the reader of another stream holds while it waits for its next record. The in-process transport does not behave so, so a test of the core that runs only in-process cannot show a break of this rule.
  - An op the plugin does not know is answered with `Unsupported`.
  - The wire carries the code of an error and not its text. The plugin writes the error itself to the default logger of `log/slog`, which it leaves on stderr. It writes nothing for a request that the core cancelled and that ended with a cancellation.
  - The core reads the end line of a stream in this order: a missing count or a count that differs from the number of records that arrived is `plugin.ErrRecordCount`, whose code is `Internal`, then an error code is that error, then `complete` is the claim. An error code the core does not know reads as `Internal`. A line of a stream with no record the core knows ends the stream with `Internal`. The core tells `plugin.ErrRecordCount` from every other error with `errors.Is`. Inferred: in the table under Unit outcomes, in the section Scan and change semantics, a wrong record count has the row `Failed`, also after records have arrived.
  - A line that breaks the protocol ends the core's reading: one that is not JSON, one for a request that is not open, one over the cap, and output that ends in the middle of a line. Every open call and every later one then fails with `Internal`, and the plugin is for the host to stop. When the plugin's output ends, the open calls fail the same way. A plugin stops with an error when it reads a line that is not JSON or that names no op, and when its input ends in the middle of a line.
  - `plugin.Serve` serves JSON Lines when `DISCO_TRANSPORT` is not set or is empty, and fails with `plugin.ErrUnknownTransport` for a name it was not built with. `plugin.Lookup` gives the core a transport by its name. `plugin.Register` panics for a name that is taken. A plugin's `main` writes the error that `Serve` returns to stderr and exits with code 1. The one-line `main`, as the comment on `Serve` and the table under Provider plugin code structure show it, drops that error and would exit with 0. `Dial` asks the plugin to describe itself before it returns, so that the provider it returns has its descriptor.
- **A cap on a line.** The `plugin` module checks each record against `MaxRecordBytes` before it sends one, and ends that request with `RecordTooLarge`. That check covers record lines only. Candidate (not confirmed): the line cap below holds for every line in both directions, so also for a line that is not a record, such as the `describe` answer, which lists every collector's fields. Not measured: how long that line gets. Over JSON Lines the host accepts a line of up to `MaxRecordBytes` plus an allowance for the envelope, that length included. Candidate (not confirmed): the line end is not counted. A longer line has no `id` the host can read, so it belongs to no request: the host treats the plugin as broken and kills it, and the requests it held end as for a plugin that died. Candidate (not confirmed): the allowance, 1 KiB. The envelope around the record in the wire example above is about 20 bytes.
- **What the host leaves open.** Candidate (not confirmed), built in `internal/host` and listed under Open questions. The Go names, signatures and errors that the points name, and the layout of the tests, say what is built and are no candidates.
  - `host.Start` takes a context, the path of the executable and a writer for the plugin's stderr. It returns when the plugin has described itself. The context bounds the start only. When it ends before `Start` returns, the plugin is killed, and the error is the context's and `host.ErrKilled`. That holds also for a context that ends at the moment the plugin has described itself: `Start` then gives no plugin (`TestAPluginThatDoesNotStart`). Its end after `Start` has returned does nothing to the plugin (`TestTheStartContextEndsWithTheStart`). A plugin that never describes itself keeps `Start` waiting for as long as the context lasts. A plugin whose first line breaks the protocol is killed at once.
  - The plugin inherits the core's whole environment, with `DISCO_TRANSPORT=jsonl` added. Not built: a choice of transport, because the core speaks one.
  - The host makes all three pipes, the one for stdin too. It holds the plugin's stdin open until `Close`.
  - What the plugin writes to stderr goes to the caller's writer as it comes, which is not line by line. One goroutine reads the pipe and another writes, so that a slow writer does not keep the host from seeing the end of the pipe. The host holds at most two reads then, of up to 32 KiB each: one that the writer is taking, and one that waits for it. When the writer fails, the host reads on and drops what it reads, so that the plugin never waits on a full pipe, and `Close` gives the writer's error (`TestAStderrWriterThatFails`). The plugin is not done, and `Close` does not return, before the writer has taken what the host read (`TestThePluginIsDoneWhenItsStderrIsWritten`). So a writer that never returns keeps `Close` waiting without end: neither the exit wait nor the context of `Close` bounds it. The core gives it a writer that redacts each line into the log: What the use cases leave open, under Operations. `disco scan start` is the one command that starts a plugin so far.
  - `Close` takes a context. It closes the plugin's stdin and waits for the exit. A plugin that has not exited after 5 seconds is killed with its group, and `Close` then gives `host.ErrKilled` (`TestAPluginThatDoesNotExitIsKilled`). The 5 seconds are not measured: the decided text above leaves that wait open. The wait is for the exit alone. `Close` can go on for longer, for the drain time and for the stderr writer, and a plugin that exited in time is not killed then, nor is what it left (`TestCloseLeavesWhatAPluginLeftBehind`). The host can see an exit a moment late, so a plugin that exits at the very end of the wait can still be killed with what it left. When the context of `Close` ends first, the host kills the group at once, with what a plugin that has exited left in it, and `Close` still returns only when the plugin is done (`TestCloseGivenUpKillsThePlugin`). `Close` gives nil for a plugin that exited with status 0 and that the host met no fault with. Otherwise its error holds the exit, where the status was not 0, and each fault.
  - A plugin's stderr that the host has not read to its end when the drain time has passed is a fault, `host.ErrStderrCut`, and not a clean end. There are two causes, and the host cannot tell them apart: a process that the plugin started holds the pipe (`TestAPluginThatExitsLeavesAHelper`), or the stderr writer held the reading up for longer than the drain time while the pipe held more than one read takes (`TestAStderrNotReadToItsEndIsCut`). The host closes its end as the decided text says, and what the pipe still held is lost. A slow writer alone is no fault: where the host has read the pipe to its end, `Close` gives no `host.ErrStderrCut`. The same loss holds for stdout: a reader of a unit that is slower than the drain time after the plugin's exit loses what the pipe still held, and the unit ends with an error. The client reports that.
  - The host learns of the exit without collecting it, through `waitid` with `WNOWAIT`, and `Close` collects it with the one call of Go's `Wait`. Why: the kill goes to the group, whose ID is the plugin's process ID. The system keeps that ID while the plugin's exit is not collected, and after that for as long as a process of the group lives. The host cannot tell whether one lives. So until `Close` collects the exit a kill can hit no other program, and `Kill` then ends a process that outlived its plugin (`TestAPluginThatExitsLeavesAHelper`), which is the case the measurement above names. From the collecting on the host sends no kill (`TestKillAfterCloseDoesNothing`). That is a choice for safety and no need: a later kill would still end a process of the group that lives, and would hit another program only where the group had emptied and the system had given its ID away. The cost of not collecting: a plugin that has exited stays in the system's process table until its `Close`. The call comes from `golang.org/x/sys/unix`, which the SQLite driver already brought in and which is now required directly. Its licence, BSD-3-Clause, was read on December 15, 2026. Where `waitid` fails, the host kills the plugin, because it cannot watch it, and `Close` gives the error. No test covers that.
  - A kill of the group that finds no process in it means that the plugin has moved itself out of its group. The host then kills the plugin as the one process it is (`TestAPluginThatLeftItsGroupIsKilled`). What such a plugin started is not reached.
  - A plugin that exits by itself and leaves a process behind: the host closes its ends after the drain time, and that process lives on unless `Kill` is called, or the context of `Close` ends, before `Close` has collected the exit. Not designed: whether `Close` should end what is left of the group.
  - `Done` gives a channel that is closed when the plugin has exited, the host has closed its ends of the plugin's stdout and stderr, and the stderr writer has taken what the host read.
  - Linux only: measured on December 15, 2026 with Go 1.27.5, `internal/host` does not build for macOS, where `golang.org/x/sys/unix` has no `Waitid`, nor for Windows, which has no process groups of this kind and no `syscall.Kill`. The Platforms decision keeps both for after release 0.1.
  - Not built: the kill of a plugin whose line broke the protocol after the start. Its calls fail, and the plugin is ended by `Close`, after the exit wait where it does not exit by itself. The core checks the contract version after the start, in `app.Plugins`. Not built: the restart of a plugin that stops answering.
  - The tests run the test binary itself as the plugin: it serves `internal/fakeprovider` with faults of a process added, such as an exit in the middle of a request. A process that the plugin starts connects to a socket of the test, and the test reads from the connection whether that process still runs. No test calls `time.Sleep`. A check that something has not happened waits a fixed time, between 100 and 500 milliseconds: an event that took longer to arrive would pass it. The socket has a name and no file, which only Linux has.
  - `internal/fakeprovider` has one collector, whose unit gives three resources and the complete claim. Later parts of build step 1 add to it.
- **Types that fit protobuf.** Messages use strings, booleans, doubles, 32-bit integers, bytes, nested messages, lists and string-to-string maps. There are no 64-bit integers and no untyped values. A union is one field of several on an envelope, as `resource` and `quota` are today. `Properties` stays opaque bytes, because protobuf's `Struct` stores every number as a double ([protobuf-go](https://github.com/protocolbuffers/protobuf-go/blob/v1.36.11/types/known/structpb/struct.pb.go)). A test walks the plugin module's types and fails on anything else.
- **Names are forever.** A receiver ignores fields it does not know, and a field name is never reused with a new meaning.
- **Time-outs measure the plugin.** With one pipe, a busy core makes every stream wait. `--unit-timeout` counts time the plugin is silent while the core is reading, not time the core spends catching up.

**Adding gRPC later.** A PoC on December 2, 2026 ran one provider and one set of checks over both transports. Ordering, eight streams at once, cancellation, backpressure and exit on stdin close passed on each. The gRPC side was one file behind a build tag, and the default build linked none of it.

1. Write `disco.proto` to mirror the plugin module's types. A test round-trips the golden JSON fixtures through protobuf.
2. Add the transport as its own module behind a build tag, as a PostgreSQL store would be. Default binaries stay as they are.
3. Map the error codes to gRPC status codes, and raise gRPC's 4 MB receive limit to `MaxRecordBytes` ([grpc-go](https://github.com/grpc/grpc-go/blob/v1.80.0/server.go)).
4. Pass the transport conformance suite, then list `grpc` in `Transports`.

Reasons to do it: third-party plugins that want generated stubs, or measured scans that spend a real share of their time on the wire.

## Collection strategy and coverage

This section says where a scan's data comes from, how each collector is generated, and how coverage is measured. Every resource collector is generated from the provider's SDK and API definitions, around a thin hand-written runtime per plugin. An exception to a general rule is a declarative hint, never code. Depth comes first, on IAM, EC2 and VPC, S3, RDS, Lambda and KMS. Generated collectors then cover the long tail, and coverage is a ratio the tool reports.

Collection runs in numbered stages:

1. **Scope.** Identity, partitions, Sub Accounts, Regions and zones.
2. **Depth.** Per-service list and describe calls. The generator emits each collector, its catalog entry and its metadata from the provider's SDK and API definitions. No resource collector is written by hand. The one exception is the quota collector for Service Quotas: that one API covers every service, so the collector does not grow with coverage. What the definitions leave out comes from other published provider metadata or from a general rule, as the generation table below sets out.
3. **Breadth.** Unused. For AWS, no provider index or uniform resource API is a scan source, and generated collectors cover the long tail, service by service. Scan sources, below, has the rule.

| Service provider | Index or uniform resource API | Quota source | Coverage denominator |
| --- | --- | --- | --- |
| AWS | Resource Explorer and Cloud Control API. Neither is a scan source | Service Quotas | CloudFormation registry types |
| Azure | Resource Graph. Whether the plugin scans from it is settled when the plugin starts | Quota API, per-provider usages | ARM provider metadata |
| Google Cloud | Cloud Asset Inventory. Whether the plugin scans from it is settled when the plugin starts | Cloud Quotas API | Cloud Asset Inventory asset types |

Not verified: the API names in this table are from memory. Confirm each against current provider documentation before committing to it.

**Scan sources.** For the AWS plugin, a scan calls each service's own API directly, and only generation may depend on a few shared APIs. That rules out, as a scan source for AWS, Cloud Control, Resource Explorer and every other aggregating index. Generated collectors cover the AWS long tail instead, in build step 8. So the Breadth stage above is unused, and so is change rule 7, the rule for sources that lag: it required absence in two consecutive complete units before `Deleted`.

The rule is for AWS only, because each provider's plugin may have its own rules. The scan source of each other plugin is settled when that plugin starts, and the Breadth stage and rule 7 stay unused until a plugin needs them. The cost: a plugin that scans from an index would need rule 7 back in the core, which changes the change rules after a release. Not designed: the schema such a plugin would publish for change rule 8.

**Generation is the rule.** Each plugin is generated from its provider's SDK and API definitions, so coverage grows by regenerating and not by writing collectors. The one hand-written part is a thin runtime per plugin: session and identity, discovery of partitions, Sub Accounts and Regions, and the mapping from SDK errors to outcomes. It does not grow with coverage. Where a general rule cannot do the job, the exception is a declarative hint the generator reads, one line of data such as `Bucket = Name` for S3. Hints are reviewed, `coverage` counts them, and none is code. The kinds expected are listed under Expected hints, below the generation table.

For AWS, the generation table says where each fact a collector needs comes from. The two main inputs are AWS's published API models ([AWS](https://aws.amazon.com/blogs/aws/introducing-aws-api-models-and-publicly-available-resources-for-aws-api-definitions)) and its Service Reference files ([AWS](https://docs.aws.amazon.com/service-authorization/latest/reference/service-reference.html)). In the State column, Checked means the source exists and was measured on December 2, 2026. Unproven means the rule is a proposal that the generator spike has to prove. A measurement carries its date.

The generator spike is a throwaway Python prototype in `poc/generator-spike/` of the handoff folder. It writes one plan per resource type, and a plan is the whole of what is known about one type, as data. Its write-up is `docs/research/generator-spike.md`.

Some rows are too long for a table cell. Their rules follow the table, each under the row's name.

| A collector needs | Generated from | State |
| --- | --- | --- |
| Calls, pagination, record shapes | AWS's API models, the ones its SDKs are built from | Checked |
| Which calls read a type | The list and read handler permissions in the type's CloudFormation schema | Measured on December 4, 2026 in the generator spike: the 190 CloudFormation types of the six services give 188 plans. 166 are planned with no miss and none with a miss. 1 is a known gap, because its parent is in a service outside the scan. 20 are contained parts that are not recorded. 1 is the same resource as another type and is not recorded. So 167 plans list a type and have a scope: the 166 and the known gap. 166 run in a scan, because the known gap's parent type is never listed. Measured on December 12, 2026 in the spike's plans file: 188 plans, 167 with a scope and 21 parts. An IAM action also stands for a second version of the operation that it is named after: one that the Service Reference allows with that action, that has no action of its own name, and that needs the same inputs. Measured on December 26, 2026: S3 refuses `GetBucketMetadataTableConfiguration` with the status 405 and names `GetBucketMetadataConfiguration` in its place. That is the one such pair among the plans of the six services |
| Read-only and control-plane filter | Action properties in the Service Reference: `IsWrite`, `IsPermissionManagement`, `IsDataPlane` | Published; some actions are not yet classified |
| Permissions | The Service Reference's mapping from SDK operations to IAM actions. The generated policy also keeps the action of a call that is set aside as the same resource | Published; not yet for every service. Proven for the spike's plans, with one exception. Measured on December 3, 2026: 439 list and read calls ran under the generated policy, and the only refusal was the one built in on purpose. The exception, measured on December 4, 2026: `GetResourcePolicy` on a Lambda function is refused without `lambda:GetPolicy`, an action that is not the call's own name. The Service Reference does not say so; the type's CloudFormation read handler names both actions. Not checked: whether another planned call needs such an action |
| ResourceId | The item's ARN field, when it is named `Arn`, after the type or after what the list call lists. Else the ARN built from the Service Reference format that matches the type. Else a derived ID under the parent; see Resource identity under Data model | Measured on December 4, 2026: 177 distinct ResourceIds in one sandbox run, none shared between two types. Measured on December 26, 2026: of 11 types whose ARN is built from a format, AWS's tagging service gives the same ARN for 9. For a key pair and a placement group it has the ID where the format has the name. EC2 itself returns the name for a placement group |
| Parent and child key | The parent comes from the IAM Service Reference, else from a name rule. The key comes from the type's CloudFormation primary identifier. The rules are below the table | By December 4, 2026, 25 of 27 child types had run against a real resource |
| Describe calls fed by a list call | Required input names matched to list output names, with a declarative hint where the names differ. Further rules, below the table, keep a read on the right resource | Measured on December 4, 2026: no type of the six services is planned with a miss, and 1 is a known gap. Not every plan has run against a real resource |
| Errors of calls about one resource | A name rule: the code contains `NoSuch`, `NotFound` or similar. Context tells not configured from gone: where a later read of the same resource is answered, the resource is there, so the earlier code is about a setting that it does not have, and nothing is noted. Without such an answer the call is listed as unread. So is a call made once for each of several values, where the code can be about one of them. The status 405 means not configured, because HTTP gives it for an operation that the resource does not support. The code `MethodNotAllowed` is left out of that and ends the unit: S3 documents it for an identity of another account, and then it says nothing about the resource. A code that begins with `UnsupportedOperation` means not configured, because a read sends only what its plan takes for that resource, so the call is not for a resource of that kind, as when a KMS key in a custom key store is asked for its rotation status ([AWS](https://docs.aws.amazon.com/kms/latest/developerguide/key-state.html)). A hint where a code misleads. The API models cannot be the source: measured on December 3, 2026, they declare errors for 180 of the 529 read operations, none for EC2 and none for S3's 24 GetBucket calls | Measured on December 3, 2026: the name rule recognises 46 of 49 cases of an identifier that does not exist, and `AccessDeniedException` can mean a configuration is absent. One hint keeps a call from being made where its code misleads: `asked_only_with`. Not measured: which codes go where, and how many hints that takes |
| ResourceType | The CloudFormation type name the plan starts from, so nothing is matched. Two types that are one AWS resource take one name, after the list call's noun | No measurement is recorded for this rule |
| Tags | Shape and name: a member with the shape of tags whose name starts with `tag`. A tag path through a read call wins over one through the list call. The name is part of the rule because the shape alone is wrong for 6 of the 131 plans with a tags path: environment variables and an encryption context have the same shape | Proven on the spike's fixtures in the sandbox account on December 3, 2026: for all 11 types with a tagged fixture, the path held the tags. Measured on December 5, 2026: the name part of the rule changed those 6 plans and no other, and 129 plans have a tags path. Measured in the sandbox that day: an S3 access point's path held its tag, where the path found by shape alone held its endpoint names. Not proven against a real resource: the new path of an IPAM pool, an application status check and an RDS integration |
| Secret paths | The models' `sensitive` trait, with the secret scanner behind it. The model's marks are followed in all places, and no hint adds or clears one | Checked: 55 shapes in the six models. Measured on December 4, 2026: a made-up value in a Lambda function's environment appeared only at paths the model marks sensitive |
| Relationships | Property values that are full ResourceIds, plus members named like a unique ID, as AWS gives them, with a hint where the name says something else | Proven on the fixtures on December 3, 2026: of 16 references between collected fixtures, 14 are a whole value equal to the target's identifier and 2 sit inside a longer value |
| Volatile paths | A name rule: a member with `LastUsed` in its name, as `RoleLastUsed`, says when something was used, and a use is no change. The rest has no published source and takes a `volatile` hint: a value that moves with time, or a number that changes when another resource does. A list of what uses the resource stays in the hash, as the roles that have a policy or the instances on a host, because that is a relation. A number that only repeats such a list needs no hint, as the `AttachmentCount` of a policy: the list logs the change anyway. The live test scans an unchanged account twice, and a change in the second scan shows a value that is missing | Measured on December 26, 2026: the name rule covers five types of IAM. In the live test a second scan of IAM, EC2, S3 and Lambda in one Region of the unchanged sandbox logged nothing. Before the rule, one role showed as modified between two scans in 17 Regions. Ten hints are in use. Seven of them rest on the API models alone, because no scan has seen their values move |
| List order | The core sorts every list for the hash. A list whose order is content is named by an `ordered` hint, which fills the collector's `Ordered` | Measured on December 26, 2026 in the live test: another order of the CORS rules of a bucket and of the layers of a function is logged as `Modified`, and another order of a bucket's tags and of the principals in a trust policy is not |
| Unique ID and creation time | A unique-ID member found by name, else the ID that alone fills the type's ARN format (a candidate, not confirmed), with a hint where both rules fail. Creation-time members found by name and type, with a hint for one that is not stable | Partly proven. Measured on December 3, 2026: 54 of 167 planned types have a creation time. Measured on December 4, 2026: a replacement was seen by unique ID and by creation time, and was not seen for a type that has neither |
| Ownership | The item's owner field compared with the scanned account, hints, and a community list of known AWS accounts. The rules are below the table | Measured on December 4, 2026: restricted to the account's own, the snapshot list returned 0 items in under a second, where it had returned 96,324 in 59 seconds |
| Global or regional scope | The SDK's endpoint data: the Go SDK's `endpoints.json`, at the SDK version that `go.mod` pins. A hint corrects it where it is wrong for a type | Right for IAM. Wrong for S3, measured on December 3, 2026: `ListBuckets` returned the same buckets in both Regions. So buckets are listed for each Region with the BucketRegion filter, by a hint. Checked in the sandbox on December 6, 2026: the filter works when the call is sent to the Region it names, and AWS refuses it otherwise. Measured at 03:24 UTC on December 7, 2026: the us-east-1 scan listed the 2 fixture buckets and the us-west-2 scan listed none |
| FOCUS ServiceName and categories | ServiceName is the service title in the API model until a FOCUS import supplies the billing name. The categories come only from an import | Not measured: how closely the service titles match the billing ServiceName in a real FOCUS export |
| Calls left out | The Service Reference's write and data-plane flags, and two reviewed deny-lists. The rules are below the table | Both deny-lists are empty for the six services. Measured on December 12, 2026: a scan of the sandbox made 207 calls, and CloudTrail logged 227 read-only events for it and no other event |

**Parent and child key.** A child type is listed once per parent resource, so its plan needs the parent type and the fields that tell one child from another.

- **Parent.** Where the IAM Service Reference names planned types for a list call, as the resources the call acts on, only those can be the parent. Otherwise the parent is the type whose listed items supply a list input.
- **Why the Service Reference comes first.** A parent picked by name can be wrong, and the plan still has no miss. The plans for a Lambda web function's endpoints and revisions took the function's name from `AWS::Lambda::Function`, and both list calls answered `ResourceNotFoundException` in the sandbox. Measured on December 5, 2026 in the sandbox: with the Service Reference asked first, both calls answer for a real web function.
- **Key.** The key is the fields of the CloudFormation primary identifier that do not name the parent, checked against the inputs of AWS's delete call. An identifier that the delete call takes and the listed item returns joins the key.

**Describe calls fed by a list call.** A plan with no miss can still read the wrong resource, so these rules apply on top of the name matching.

1. **A type with several resources per parent.** Where a read's required inputs name only the parent, the read also takes each optional input that a field of the item supplies, or failing that the item's ARN in place of the parent's name. Whether an input accepts an ARN is read from its pattern in the API model alone, and a hint covers an input whose pattern does not say so. Measured on December 4, 2026: without this rule 6 of 120 planned reads took nothing from the listed item, and in a sandbox run 3 types got another resource's answer, such as the configuration of `$LATEST` on the record of a numbered Lambda version. With the rule, 4 plans changed and the same run read the right resource for each of the 3 types. Checked the same day: none of the 120 reads names a resource other than its own. 35 take the resource's whole ID, 58 were tested on saved scan records, and 27 were judged only by their input names against the type's ARN format.
2. **A value must fit the input's pattern.** A read is not made when a value it would pass does not fit, as a whole, the pattern the API model gives for that input. Not chosen: a pattern that matches somewhere in the value, because it let through a call that AWS refused for `$LATEST.PUBLISHED`. Measured on December 5, 2026: a sandbox run made no call that AWS refused for validation. The rule stopped the one call that AWS refused on every function. Replayed on 34 saved runs, the rule stops 43 reads that AWS refused and none that AWS answered.
3. **A call comes from the API model of the resource it is about.** API models that share an IAM prefix can share an operation name. A read comes from the model that holds the type's list call, and a child is listed with the call of its parent's model. Without this rule a web function's tags and resource policy were asked for with the `lambda` model's calls, which AWS refused. Measured on December 5, 2026 in the sandbox: both calls answer for a real web function.

**Ownership.** The rule says which listed items the scanned account owns, and which of the others are recorded.

- The item's `OwnerId` is compared with the scanned account.
- A hint restricts the three list calls that return a public catalogue to the account's own resources.
- Where an item has no owner field, a hint per type says that the account part of its ARN names the owner.
- A provider-owned item is recorded only when it is in use, and is then marked `ServiceProvider`.
  - A hinted list filter is taken to mean that the list returns only what is in use. Measured at 23:39 UTC on December 6, 2026: IAM's `OnlyAttached` filter also returns an AWS-managed policy that is used only as a permissions boundary. Measured in the full fixture run of 03:24 UTC on December 7, 2026: 21 AWS-managed policies were kept and marked.
  - Where no list filter says that a provider-owned item is in use, it is kept only when a recorded resource refers to it. A reference counts only as a whole value, so an identifier inside a longer string, such as a policy document, does not keep a provider-owned item. Measured in the same run: of 36 references the fixture template declares, 29 are whole values in the record, 6 sit inside a longer value and 1 is not in the record.
  - The cost: a reference that disco misses drops an item that is in use.
- An item of another customer's account is marked `OtherAccount`.
- An owner that the list of known AWS accounts marks as AWS's own is the provider, and any other 12-digit owner is another account. An owner value that is not an account ID also means the provider; see Resource identity under Data model. The list is kept by volunteers, and the AWS source map says what it holds.
- The owner's ID goes into `OwnerAccountId` when it is another 12-digit account, and the list's name for it into `OwnerAccountName`.

**Calls left out.** These keep a call out of a scan.

- **The Service Reference flags.** They filter out write and data-plane actions.
- **A reviewed deny-list of secret reads**, `gen/hints/deny-secret-reads.json`. It holds two classes of operation only. The first is an operation that mints a new secret on each call: its checksum would differ on every scan, so it carries no signal, and the call leaves a live credential behind. The second is an operation whose answer is a stored secret's value, where another planned call already shows that the secret changed: the scan role would need a grant that redaction does not limit, for no added signal. Every other read is called. Its secret paths are redacted to a marker that holds a short checksum of the secret, so a changed secret shows as a change.
- **A reviewed deny-list of reads that write**, `gen/hints/deny-reads-that-write.json`. It names the read operations known to change the account, which the Service Reference flags miss. An entry may name a service-linked role; the call is then made only when that role already exists.

Both lists are empty for the six services. Part 5 of Provider plugin code structure has the measurement for the list of secret reads. The CloudTrail check in the table is the measurement for the list of reads that write. Its limits: one account and one Region, management events only, and a read that writes only in some state of the account would not show. Not checked: services beyond the six, where the second class of secret reads gets its first entries.

**Expected hints.** There is no limit on the number of hints. A hint is used only when required, which means that no general rule and no published provider metadata gives the fact. The AWS source map records one stated exception to that rule. The table lists the kinds expected.

- In the generator spike, 55 hints of 21 kinds are in use for the 190 CloudFormation types of the six services. The spike's file is `poc/generator-spike/hints.json` in the handoff folder.
- Each hint is tested by removing it and generating again. Measured on December 12, 2026 with the spike's `check_hints.py`: each of the 55 changes the spike's output.
- The generator in `icearp/disco-aws` has 54 of them. The one left out says that `AWS::Lambda::LayerVersionPermission` belongs to its layer version. Measured on December 24, 2026: without it two notes of the spike's output change and no fact of a plan. It also has 19 that the spike did not have: for KMS aliases with no key, for the built-in endpoints of an Aurora cluster, two for S3 Access Grants in a Region where they were never set up, one for the scaling configuration of a Lambda function, one for the unique ID of a security group, nine more `volatile` hints and the four `ordered` hints. Since January 1, 2027 it has one more, for the unique ID of a placement group, and the 36 `holds_id` hints.
- Two more kinds of the spike, `list_call` and `parent`, have no hint in use, and the generator does not have them.
- The last row of the table is a kind named elsewhere in this doc. No hint of it is written yet.
- The generator in Go keeps the spike's names for the kinds.
- The two deny-lists, and the theme hints under Diagram export, are separate sets.

| Kind | What it tells the generator | In use | Example |
| --- | --- | --- | --- |
| `field_for` | A call input or an ARN placeholder goes by another name in the list output. Keyed by service, or by type where one type differs | 15 | S3's `Bucket` is `Name` |
| `iam_resource` | The type's resource name in the IAM Service Reference, where the names do not match. It selects the type's ARN format and tells which calls act on the type | 8 | `AWS::EC2::EIP` uses `elastic-ip` |
| `belongs_to` | The parent of a type that has no ARN, where no rule finds it | 5 | `AWS::EC2::VPCGatewayAttachment` belongs to `AWS::EC2::InternetGateway` |
| `child_key` | The fields that identify a child under its parent, where the API does not return the fields of the CloudFormation primary identifier | 4 | `AWS::EC2::ClientVpnRoute`: `DestinationCidr` and `TargetSubnet` |
| `list_input_value` | A fixed input to the list call. It keeps a public catalogue to the account's own resources, or supplies a filter the call requires. A hint may hold several sets of values, and the list call is then made once per set | 4 | `AWS::EC2::Snapshot`: `OwnerIds` is `self` |
| `resource_id_field` | Which output field holds the ARN, where no naming rule finds it | 2 | `AWS::IAM::VirtualMFADevice`: `SerialNumber` |
| `items_path` | Where the items are in the list output, where they are nested | 1 | `AWS::EC2::Instance`: `Reservations`, then `Instances` |
| `list_call` | Which call lists the type, where the rules leave none or several | Defined, none in use | None |
| `parent` | Which type supplies a list input, where neither the IAM Service Reference nor the name rule finds exactly one | Defined, none in use | None |
| `parent_field` | Which field of a child holds its parent's ID, where it is not named after the parent | 1 | `AWS::EC2::SecurityGroupVpcAssociation`: `GroupId` |
| `unique_id_field` | Which field holds the provider's immutable ID, where no rule finds it | 3 | `AWS::RDS::DBInstance`: `DbiResourceId`; `AWS::EC2::SecurityGroup` and `AWS::EC2::PlacementGroup`: `GroupId` |
| `holds_id` | Whether a member holds the unique ID of a resource, where its name says something else, and the words that can stand in its place. Keyed by API service, structure and member, so that one hint serves every type with the structure | 36 | The `GatewayId` of a route holds one, or the word `local`. The `GroupId` of a Client VPN authorization rule holds none: it is the ID of an Active Directory group |
| `unstable_creation_time` | A creation time that can change, so it is not used to detect a replacement | 1 | `AWS::S3::Bucket` |
| `asked_only_with` | The member that a listed item must have for a read to be asked, where the error for a resource without it says something else | 1 | `lambda:GetFunctionScalingConfig`: `CapacityProviderConfig`. Measured on December 26, 2026: for a version without a capacity provider the answer is `AccessDeniedException`, as for a missing permission |
| `not_saved` | A path in a call's output that is never saved | 2 | `Code.Location` from `lambda:GetFunction`, the time-limited link to the function's code, and `Content.Location` from `lambda:GetLayerVersion`, the layer version's download link |
| `list_input_from_call` | A list input taken from another list call of the same service, for a thing CloudFormation has no type for | 1 | A layer's name from `ListLayers` |
| `same_resource_as` | A type that is the same provider resource as another type, read through another call, and is therefore not recorded. No published metadata says so | 1 | AWS::Lambda::Permission is AWS::Lambda::ResourcePolicy |
| `more_parents` | Parent types of a child beyond those the IAM Service Reference lists for the call. AWS says it only in prose. Not chosen: the input's pattern as the source, because it is unreliable | 1 | AWS::Lambda::ResourcePolicy is also a child of AWS::Lambda::Version and AWS::Lambda::Alias |
| `volatile` | A path left out of the content hash because its value moves with time, or changes when another resource changes. The path starts at the resource, and the generator applies it in the listed item, in the answer of a read and in a structure directly in that answer, and not in a list there | 10 | RevisionId of AWS::Lambda::ResourcePolicy; AvailableIpAddressCount of AWS::EC2::Subnet |
| `item_is_parent` | A listed item that is the parent itself, listed among its own children, and is therefore not recorded as a child. No published metadata says so, and two rules tried in its place were wrong | 1 | The item of AWS::Lambda::Version whose Version is $LATEST is the function |
| `accepts_arn` | An input of a read takes the resource's ARN, where the API model gives the input no pattern that says so | 2 | imageIdentifier of GetMicrovmImage, measured on December 5, 2026. Identifier of GetNetworkConnector, measured with a real network connector at 03:24 UTC on December 7, 2026: the read answered when given the ARN |
| `owner_in_arn` | The listed item has no owner field, and the account part of its own ARN names the owner. It is a hint per type, not a general rule | 1 | AWS::IAM::ManagedPolicy: an AWS-managed policy has aws there |
| `call_region` | A type that is asked once per Sub Account, in one fixed Region whose endpoint answers for it. A child is asked where its parent is asked, by a rule | 1 | AWS::S3::MultiRegionAccessPoint: us-west-2 |
| `only_items_with` | A listed item is a resource of the account only when it carries this field, where no list filter separates the account's items from a public catalogue or from names that AWS reserves. The latter are KMS aliases with no key behind them. Measured on December 26, 2026 in 17 Regions of one account: 182 of 195 aliases. Also left out: the writer and reader endpoints that each Aurora cluster has by itself. Measured on December 26, 2026 on one cluster: they have no ARN, and a custom endpoint has one. Not proven for RDS engine versions: the sandbox has no custom one of its own; see Open questions | 3 | AWS::KMS::Alias: TargetKeyId |
| `list_input_from_scan_unit` | A list input that takes a fact of the scan unit: its Region, Account or Partition | 1 | AWS::S3::Bucket: BucketRegion is the unit's Region |
| `ordered` | A list whose order is content, so the core does not sort it for the hash | 4 | S3's CORS rules, and by inference the routing rules of a website; a Lambda function's layers, and its container's `Command` and `EntryPoint`; by inference the DNS addresses of the two domain controllers of an RDS instance or cluster, where the place says which is the primary |
| `empty_when` | The code of the error with which a list call says that there is nothing to list. It is a hint and no name rule, because a wrong guess would read as "everything was deleted" | 2 | AWS::S3::AccessGrant: AccessGrantsInstanceNotExistsError |
| Error meaning | Which error code of a call about one resource means not configured, denied or gone, where neither the API model nor the name rule says | None written yet, and none needed for what was scanned of IAM, KMS, S3, RDS and Lambda until December 26, 2026. No web function, Lambda runtime or capacity provider was among it. EC2 needed none for 29 types with a resource, scanned on the same day | None |

**What the API models carry.** AWS's models for the six services ([GitHub](https://github.com/aws/api-models-aws)) hold 1,527 operations, of which 529 are named List, Describe, Get, Search, BatchGet or Lookup. 278 of those need no input. These three figures are those of the models' commit of December 2, 2026, measured on December 3, 2026 with `smithy_stats.py` in the handoff folder. For the other 251, matching each required input name against the outputs of calls already reachable links 159 and fails for 92, measured by the same script on the same day. S3 accounts for 45 of the failures: its list call returns the bucket as `Name` and every other call asks for `Bucket`. A shared name does not prove a shared meaning, so 159 is an upper bound. Only Lambda's models mark IAM actions or resource identifiers. Read-only operations are marked in Lambda's models and, for 8 operations, in RDS's; measured on December 11, 2026 on the Go SDK's copy of the models at the tag release-2026-12-09. For everything else those facts have to come from the Service Reference.

**What the CloudFormation schemas carry.** A public mirror of 1,830 CloudFormation resource schemas ([terraform-provider-awscc](https://github.com/hashicorp/terraform-provider-awscc), snapshot of November 24, 2026) shows a primary identifier in every one and a list handler in 1,751, of which 442 declare extra input for the list call. The schema format also carries each handler's permissions, the tag property and the read-only properties ([AWS](https://docs.aws.amazon.com/cloudformation-cli/latest/userguide/resource-type-schema.html)). Only 28 schemas carry relationship annotations, too few to build on. The CDK service-spec database reads the same annotations and adds a relationship file of its own: measured on December 3, 2026, it holds relationships on 362 types and 867 type-to-type links. The AWS source map, at the end of this section, lists it as a cross-check for the Relationships rule.

Azure and Google Cloud get the same table when their plugins start. From memory, not checked: their SDKs are also generated from published definitions, Azure's REST API specifications and Google's API definitions. Part 8 of Provider plugin code structure says where each provider publishes its definitions.

The rest of this section is how coverage is reported and checked.

- **Coverage is a command.** `coverage` reports resource types with an authoritative collector over types in the denominator, per provider, beside the outcomes of the last scan. A type that is stored as a part of another resource, or under another name, counts as covered and is shown apart. The command also counts the declarative hints in use and the calls the two deny-lists leave out. A scheduled job diffs upstream API models, regenerates the collectors and reports the new types.
- **Billing is a second oracle, where the provider has one.** A plugin whose provider publishes a FOCUS export can import it. `import focus` hands the file to that plugin, which returns only the billed ResourceIds with their service and Sub Account. `coverage --billed` then lists billed resources the inventory lacks. No cost figures are stored.
- **Billed IDs need canonical form.** An export and an API can spell the same resource differently, so the plugin canonicalizes billed IDs as it reads them.
- **Indexes lag.** No index is a scan source for AWS, so change rule 7 is unused. Every version records the collector that produced it.
- **Relationships** belong to versions. The plugin emits each resource's edges with it: any property value that is a full ResourceId, and values at the reference paths the generator derives, as AWS gives them. "Reference paths", in part 3 of Provider plugin code structure, has the rule that finds the paths. Measured on December 30, 2026 in two sandbox Regions, before the paths were built: 62 pairs of resources had an edge, and 122 more had a short ID in a property and no edge. The core stores them with that version and never rewrites them. Not built: the live sandbox scan proposes further reference paths by matching values against known IDs. The extraction rules are proven on the generator spike's fixtures; the generation table has the figures.

### AWS source map

No single source lists every AWS service and resource type (searched for on December 3, 2026), so the generator joins several. This section records what each public source holds and what disco uses it for, and it sets the rules for the list of known AWS accounts.

Figures in the table were measured on December 3, 2026 unless a row gives another date. In the Use column, "Candidate (not confirmed)" marks a proposed use that is not decided, and "Cross-check" marks a source that the generator's output is scored against.

| Source | Holds | Use |
| --- | --- | --- |
| [AWS API models](https://github.com/aws/api-models-aws) | Services, operations, pagination and record shapes: 455 services and 20,761 operations. Resource shapes in 139 services (824 shapes); 436 carry an ARN template and 161 are marked as CloudFormation resources | Main input |
| [IAM Service Reference](https://docs.aws.amazon.com/service-authorization/latest/reference/service-reference.html) | Actions with their write and data-plane flags, resource types with ARN formats, and the IAM actions behind each SDK operation. The live files hold 472 services, 23,704 actions and 2,492 resource types; 76 services define none and 364 carry the operation mapping | Main input |
| [CloudFormation registry schemas](https://docs.aws.amazon.com/cloudformation-cli/latest/userguide/resource-type-schema.html), read through Cloud Control | Type names, primary identifiers, list and read handlers with their permissions, and tag properties. 1,830 schemas in a public mirror; 1,751 have a list handler and 442 of those need extra input. The live registry in us-east-1 lists 2,176 types: 1,651 fully mutable, 183 immutable and 342 non-provisionable. The first two total 1,834, four more than the mirror | Coverage denominator. Not a scan source: a scan of AWS calls each service's own API directly |
| [Known AWS accounts](https://github.com/fwdcloudsec/known_aws_accounts), a list kept by volunteers | Who owns an AWS account: 539 account IDs in 250 entries at commit `0fb0065`, the generator spike's pin since December 11, 2026. Each entry has a name and most have a source URL. 13 entries with 213 IDs are marked as AWS's own, and 248 entries are not switched off. Apache-2.0 | Input for one fact: whether the account that owns an item is AWS's own, and the owner's name. See "The list of known AWS accounts" below |
| [Resource Explorer](https://docs.aws.amazon.com/resource-explorer/latest/userguide/supported-resource-types.html) | A search index over an account's resources. `ListSupportedResourceTypes` returns its types, named by ARN shape: 701 types in 185 services. 672 match an IAM resource type, 541 by name and 662 by ARN format | Not used. Not a scan source: a scan of AWS calls each service's own API directly |
| [CDK service-spec database](https://github.com/cdklabs/awscdk-service-spec) | The registry schemas merged with ARN templates, relationships, metrics and events. 1,975 types, with an ARN template on 1,100 and a relationship on 362 | Cross-check only, for ARN formats and for the Relationships rule. See "The CDK database against the hints" below |
| [Capabilities by Region](https://aws.amazon.com/blogs/storage/building-automated-aws-regional-availability-checks-with-amazon-s3) | Availability per Region for 1,145 products and features, 19,881 API operations in 435 SDK services and 2,204 CloudFormation types, as S3 datasets refreshed daily. 37 Regions, none in China. All 435 service names equal a botocore service ID. No ARNs. Reading them needs AWS credentials | Not used: a unit runs in each enabled Region, and the answer says where the service is missing |
| [SSM public parameters](https://docs.aws.amazon.com/systems-manager/latest/userguide/parameter-store-public-parameters-global-infrastructure.html) | Regions, zones and endpoints, and the Regions each service runs in: 408 services, 39 Regions with two in China, and 9,418 service-Region pairs. 53 of the service names match no SDK service. No resources | Not used, for the same reason |
| [AWS CLI v2 completion models](https://github.com/aws/aws-cli) | A list call and an identifier path for 1,425 resources in 344 services. Built by name matching that its own source calls best-effort | Cross-check for the rule that feeds describe calls from list calls |
| [Cloud Custodian](https://github.com/cloud-custodian/cloud-custodian) | 426 resource types kept by hand: a list call for 404, a CloudFormation type for 273 and an ARN type for 257 | Cross-check: an answer key for the generator spike |
| [iam-dataset](https://github.com/iann0036/iam-dataset) and [iam-data](https://www.npmjs.com/package/@cloud-copilot/iam-data) | Community copies of the IAM reference. Their December 2 releases hold 465 services and 2,441 resource types, 7 and 51 fewer than the live files. iam-dataset adds 19,514 mappings from SDK methods to IAM actions | Cross-check for the Service Reference |
| [Terraform AWS provider names file](https://github.com/hashicorp/terraform-provider-aws/blob/main/names/data/names_data.hcl) | 382 services under their SDK, ARN, CLI and endpoint names | Cross-check for service names |
| [AWS Config](https://github.com/awslabs/aws-config-resource-schema) | 533 recordable types in its API model, 513 of them CloudFormation type names, and property schemas for 472 | Not used: it lacks 1,461 CloudFormation types |
| [CloudFormation IaC generator](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/generate-IaC.html) | A scan of one account and Region that also lists related resources. It covers only Cloud Control's types, stops at 100,000 resources and leaves out what the caller cannot read, without failing | Not used: no type beyond Cloud Control's |
| [botocore](https://github.com/boto/botocore) | The API models in an older format: 455 services and 20,730 operations, with no resource, ARN, IAM or CloudFormation data. Its endpoint file has no entry for 136 of the services in the `aws` partition | Not used: the API models hold more |
| [boto3 resource models](https://github.com/boto/boto3) | 80 resources in 9 services, last extended in July 2017 | Not used |
| [aws-arn](https://github.com/gabrielsoltz/aws-arn) | 488 ARN formats in 156 services, each tied to a CloudFormation type and a Terraform type. GPL-3.0; last commit March 1, 2026 | Not used: GPL-3.0 beside disco's MIT, and nine months old |

**The gap is the join.** AWS names resources two ways, and the ResourceType rule has to cross between them: by ARN shape in the IAM reference and Resource Explorer, by type name in CloudFormation, Cloud Control and Config. The CDK database's ARN templates are the largest bridge found in AWS's own sources: 1,073 of the 1,100 equal an ARN format in the IAM reference once variable names are normalised, and they reach 1,089 of its 2,441 resource types. That leaves 1,352 IAM resource types and 902 CloudFormation types with no published link. Not checked against the live files: these join figures use the December 2 community copy of the IAM reference.

**Where the bridge comes from.** The CDK build copies the ARN templates from an S3 bucket on weekdays, with AWS credentials, and its repository is the only public copy found. Its relationship file arrived on October 16, 2025 and was last updated on February 2, 2026.

**Live checks.** The table's figures for the [Service Reference files](https://servicereference.us-east-1.amazonaws.com/) come from a download on December 3, 2026, and those for the SSM parameters, the Capabilities datasets, Resource Explorer's type list and the CloudFormation registry from reads in us-east-1 the same day. Capabilities adds to the SSM parameters and to the SDK endpoint table of botocore 1.44.18: 60 of its 435 SDK services are in neither, and in 295 of its 9,456 service-Region pairs some operations are unavailable. It has no China or ISO Region, so both sources stay candidates. Not tested: which is right where Capabilities, the SSM parameters and the endpoint table disagree on a service and Region. 274 pairs are in Capabilities only and 411 in SSM only.

**The CDK database against the hints.** A hint is one line of declarative data for a fact that no general rule and no published metadata gives the generator. The CDK database is a cross-check only, and the hints whose value it holds stay. That is a stated exception to the rule that a hint is used only when no published metadata gives the fact. The reasons: each hint is one line, only CDK's own build publishes the ARN templates, and one template of 56 differs from the Service Reference.

Measured on December 7, 2026, offline (`scripts/cdk_vs_hints.py` in the handoff folder), on version 0.1.239 of the npm package [`@aws-cdk/aws-service-spec`](https://www.npmjs.com/package/@aws-cdk/aws-service-spec), the version pinned on December 3, 2026, against the 54 hints of the generator spike. The spike is a throwaway Python prototype in `poc/generator-spike/` of the handoff folder, written up in `docs/research/generator-spike.md`.

- The database holds the value of 8 of the 54 hints: 7 of the 8 `iam_resource` hints and 1 of the 5 `belongs_to` hints.
- It answers none of the 15 `field_for` hints, because it names the parts of an ARN as the IAM Service Reference does.
- It answers none of the 25 hints about an API call or its answer, because it holds no API data.
- The other 6 hints name a parent type or an IAM resource that it does not give.
- It does not fill the one known gap, a type whose parent is in a service outside the scan.
- Of the 58 ResourceIds the spike builds from an ARN format of the Service Reference, the database's template has the same ARN for 55, has no template for 2, and differs for 1: for `AWS::EC2::Snapshot` it puts the account in the ARN where the Service Reference leaves it empty. Not tested: which of the two is right.
- It has a template for none of the 21 types the spike found no ARN for.
- Not measured: whether a general rule built on the database would be right for the types that need no hint, beyond the ARN comparison above.

**The list of known AWS accounts.** The AWS plugin takes one fact from this list: whether the account that owns an item is AWS's own, and what the owner is called. The fact sets `ManagedBy`, the column with three values: empty, `ServiceProvider` and `OtherAccount`, the last for an item that another customer's account owns.

What the list holds:

- At commit `0fb0065`, the spike's pin since December 11, 2026: 539 account IDs in 250 entries, 537 of them in the 248 entries that are read. 13 entries with 213 IDs carry the list's mark for an account of AWS itself.
- Measured on December 9, 2026, offline, on [`accounts.yaml`](https://github.com/fwdcloudsec/known_aws_accounts/blob/226d4f276a8269436ae2b53b5276c99063ea9ff3/accounts.yaml) at the commit of November 10, 2026, which was the head of the repository on the day of the measurement and is the pin before that one: no ID is under two names. The marked entries are accounts a customer must name in a policy, such as those of CloudTrail, GuardDuty, Redshift and load balancer logs. None of the 13 marked entries of that commit names one of the six services of the spike (IAM, EC2 and VPC, S3, RDS, Lambda and KMS). 2 entries are switched off, which the list's readme calls deprecated.
- The mark was not clean at that commit. The entry "Praetorian Chariot" carried it and cited that vendor's own documentation, and the entry "AWS Log Delivery Service" did not carry it and is one of the two switched off. The list also lacked the account that owns AWS's public FPGA images. Two faults were fixed upstream on December 10, 2026: [pull request 94](https://github.com/fwdcloudsec/known_aws_accounts/pull/94) removes the vendor's mark ([issue 92](https://github.com/fwdcloudsec/known_aws_accounts/issues/92)), and [pull request 95](https://github.com/fwdcloudsec/known_aws_accounts/pull/95) adds the FPGA image account ([issue 93](https://github.com/fwdcloudsec/known_aws_accounts/issues/93)), with [AWS's FPGA development kit](https://github.com/aws/aws-fpga/blob/e023d3b325a1c2215f30a16d7865322daa820929/hdk/docs/AWS_CLI_FPGA_Commands.md) as the source.
- In the fixture run of 03:24 UTC on December 7, 2026, six account IDs other than the scanned account appear: four on network interfaces, as the requester or as the owner of an address or an instance, and two inside role trust policies. The list holds none of the six. Inferred, not verified: the four on network interfaces are accounts AWS runs; they sit on the interfaces of a transit gateway attachment and of a Client VPN endpoint, and on one plain interface. One web search for each of the four IDs on December 9, 2026 found no page that names it. None of the six is the owner of a recorded item, so no record's mark changes.

The rules for the mark and the owner's name:

- **The mark.** Every entry that is not switched off is read. An owner the list marks as AWS's own gives `ServiceProvider`, for every type. A vendor's account from the list stays `OtherAccount`.
- **The list is the only source of the mark.** The field `OwnerAlias` that EC2 returns on some items does not change it. Measured on December 9, 2026: AWS reports the alias `amazon` on a snapshot whose owner the list names Canonical. So an item owned by an AWS account that the list lacks is `OtherAccount` with no name until the list holds that account, as AWS's 40 public FPGA images were before pull request 95.
- **Two owner fields.** The record gets two fields and the store two columns. `OwnerAccountId` holds the owning account only when it is another account's 12-digit ID; it is empty for the account's own items and for an owner that is not an account ID, such as `AWS`. `OwnerAccountName` holds the list's name for that account.
- **The looked-up name shows everywhere.** Every command, the TUI and every export fill `OwnerAccountName` by one lookup, made when the resource is shown: the `SubAccountName` of the owning account when disco has scanned it, even when the list has a name; else the list's name; else empty. An owner that is neither listed nor scanned shows its ID and no name. Accepted cost: two exports of one stored scan can differ when an account was scanned or renamed in between.
- **A newer list is not a change.** When a newer list changes the mark or the name of an unchanged resource, the next scan updates the row in place and records no change.
- **Packaging.** The plugin carries the list as one table for the provider, embedded beside the per-service plans. The pin moves at each plugin release, and the diff of the table is not reviewed. The list is taken as it is: disco carries no corrections.
- **The contract version does not move for the two owner fields.** It stays 0.1 until disco's own first release.
- **The scanned account's name.** On AWS, `SubAccountName` is the name the Account Management API returns for the scanned account (`account:GetAccountInformation`), one call per scan. When the call is refused the name stays empty, the plugin logs the refusal with its error code as a warning, and the scan goes on. Measured on December 9, 2026 in two accounts: that call returned a name in both, `iam list-account-aliases` returned an alias in one, and `organizations describe-account` was refused in both. Read on December 10, 2026: version 193 of AWS's `ReadOnlyAccess` policy, edited on December 9, 2026, lists the action ([AWS](https://docs.aws.amazon.com/aws-managed-policy/latest/reference/ReadOnlyAccess.html)).

What the rules cost, inferred: an account AWS runs that the list lacks is marked `OtherAccount` and no hint can correct it; a wrong mark in the list becomes a wrong `ServiceProvider`; and with no review of the diff, a wrong entry is found only by the list's maintainers or by a reader. Also inferred: when the owner of an item really changes, the owner's value in `Properties` changes with it, so the change is recorded as `Modified` in the usual way.

**Reading by ID what another record names.** Where a hint keeps a list call to the account's own items, an item that another record names is read by its ID. All measurements below are of December 9, 2026 unless dated.

- **Why.** Counted offline: 38 planned types name an owner. The list calls of two, snapshots and FPGA images, could return a publisher's items, and a hint restricts both to the account's own. Inferred for the other 36: another account owns an item only when it shares the item with the scanned account. So under the plans without this rule, no item could be owned by a listed account. A real case is the snapshot of a public machine image that a volume was restored from: the image accounts of Canonical, Red Hat and AWS Marketplace are in the list, and the owner of such a snapshot is the publisher's account (measured).
- **A general rule, with no hint.** The API model shows that the list call takes a list of the type's IDs, and a record names an item when it holds the ID as the whole value of a property with the ID field's own name. The rule fits two types, snapshots and FPGA images.
- **Not chosen: listing everything and keeping what is related.** It stays the rule for small lists. Measured on December 3 and 4, 2026 in one Region: the snapshot list returned 96,324 items in 59 seconds.
- **Not chosen: a filter on the ID.** A filter on the snapshot ID returned the one snapshot and tolerated a made-up ID, in 0.8 seconds, but a filter's name is not in the API model, so it would need a hint.
- **One ID per call.** A call that held a readable ID and a made-up one failed whole, with `InvalidSnapshotID.Malformed`. A deleted snapshot's ID fails a whole call that also holds a readable ID. The spike's runner does not ask for an empty `SnapshotId`, and has a test for that.
- **Not found is not an error.** The scan stays complete, the record that names the ID keeps it, and no record is stored for the item. The scan does not say how many such IDs there were: the record has each one. A denied or throttled read stays an error. The reason: EC2 gives one code, `InvalidSnapshot.NotFound`, for a deleted snapshot and for a snapshot the caller may not see, so disco cannot tell the two apart. All 31 snapshots tried that public Marketplace images name answered that code.
- **Not found is sorted like any other read's error.** The runtime's one error-sorting function decides it, by the code's name, with a hint for each exception. There is no list of codes per operation.
- **`InvalidSnapshotID.Malformed` stays an error.** An ID that AWS issued always passes, so the code cannot come from an ID that a record names. Measured with 749 read-only calls: EC2 checks more than the shape of a snapshot ID. Only 8 and 17 characters pass, a 17-character ID must start with 0, and about half of those pass (158 of 317 tried); the answer was the same in two Regions. Not known: what the check computes.
- **A read by ID that nothing can trigger is kept and reported.** The generator lists such a plan as idle and does not stop. That is the plan for FPGA images: no EC2 plan returns a record that names one.

**What the spike observed.** The spike follows the rules above and tests the read by ID on made-up records. It also does the lookup of a scanned account's name, which belongs to the core in the product: its runner saves the account's name with each scan, and a small reader shows the owner's name for each record. Following the list for the mark and the name changed no generated plan, and neither did the move of the pin. Measured against AWS on December 9, 2026, in us-east-1 of the sandbox account:

- **A publisher's snapshot.** With one volume made from the snapshot of Canonical's newest public Ubuntu 24.04 image, a scan of the volume and snapshot plans listed the volume, listed no snapshot of the account's own, found the one snapshot the volume names, and read it by ID in 0.8 seconds. The record is marked `OtherAccount`, `OwnerAccountId` is the snapshot's owner, and `OwnerAccountName` is Canonical. The scan made five EC2 calls, all read-only and all answered.
- **A snapshot of an account marked as AWS's own.** It came back marked `ServiceProvider` with the list's name for the owner, EKS ECR Repositories. Asked for all 213 accounts the list marks as AWS's own, EC2 showed 2,039 snapshots, all of that one account, and no FPGA image.
- **A public FPGA image, on a made-up record.** With a made-up record that names a real public image, the read by ID returned the image, marked `OtherAccount` with no name under the pin of that day. Under the pin of December 11, 2026 the saved record comes out as `ServiceProvider` with the list's name, AWS FPGA public images. That is the owner rule applied offline to the saved record, not a new scan.
- **Items shared by another customer's account.** A second test account shared a new snapshot and a new, empty prefix list with the sandbox. The snapshot, named by a sandbox volume, was read by ID and marked `OtherAccount`, with the second account as `OwnerAccountId` and an empty `OwnerAccountName`. The prefix list came back from the plain list call and was dropped while nothing in the sandbox used it; once a security group rule named it, it was kept and marked the same way. So both ways an item of another customer's account can reach a record have been seen live.
- **The scanned account's name as the owner's name.** The second account was scanned with no plan, which made two calls about the account itself and read no resource. With it scanned, the stored records of the shared snapshot and the shared prefix list show its own name as the owner's; without it they show none.
- **Tested on made-up records only:** a scanned account's name winning over a name in the list, because no account used in the tests is in the list.

**Not checked.** The 201 registry types absent from the CDK database were not named. The resource tables in Steampipe, CloudQuery and aws-nuke were not examined.

## Provider plugin code structure

This section describes how the code of one provider plugin is organised: its repository layout, its generator, the line between generated and hand-written code, its tests, and what plugins may share. Paths and examples are those of the AWS plugin, `icearp/disco-aws`.

**The parts of this section.**

1. Part 1: the module and package layout of one plugin.
2. Part 2: the generator's stages: pinned inputs, the plan as the form in between, and the Go code it emits.
3. Part 3: the interface between generated collectors and the runtime: paging, sorting errors, building IDs, finding edges, the unread list.
4. Part 4: generated files: what is committed, how a regeneration is reviewed, and what the diff of a model update looks like.
5. Part 5: hints and deny-lists: the file format, and the test that every hint changes a plan.
6. Part 6: parents and children: the order in which their scan units run, and what a child may claim as complete.
7. Part 7: a plugin's tests: golden plans, golden code, tests on made-up data and a live sandbox scan.
8. Part 8: what the Azure and Google Cloud plugins share with the AWS one. Each plugin has a repository of its own, so shared code other than the `plugin` module has no home yet.

**Terms.** `plugin` is the shared Go module that defines the records and the wire protocol. The catalog is everything a plugin's build can collect (`Descriptor.Collectors`), and a collector is one entry of it. A scan unit (`plugin.Unit`) is one collector in one partition, one Sub Account and, for a regional collector, one Region. The complete claim (`plugin.Complete`) says that a unit's listing was whole. A hint is one line of data that the generator reads where no general rule and no published provider metadata gives a fact. The two deny-lists name the calls that are left out: secret reads, and reads that change the account.

**What the rest of this doc fixes about a plugin's code.** Each rule is stated in the section named beside it.

| Rule | Stated in |
| --- | --- |
| A plugin is one Go module in a repository of its own, such as `icearp/disco-aws`, and builds one executable, `disco-aws` | System shape |
| It imports only `plugin` and its provider's SDK, and its `main` is one line: `plugin.Serve(aws.New())` | Provider contract |
| Every resource collector, its catalog entry and its metadata are generated. No resource collector is written by hand. The one exception is the quota collector for Service Quotas (rule 4 at the end of part 3) | Decisions; Collection strategy and coverage |
| The hand-written runtime holds the session and identity, the discovery of partitions, Sub Accounts and Regions, and the mapping from SDK errors to outcomes. It does not grow with coverage | Collection strategy and coverage |
| The runtime makes the complete claim. Generated code never does | Provider contract |
| A plugin's generator is in `gen/` of its repository, and its hints and two deny-lists are in `gen/hints/`. No sandbox responses are recorded or committed | System shape |
| An exception to a general rule is a declarative hint, never code | Decisions |
| A plugin keeps only the SDK operations it calls, so nothing in it may switch off the linker's pruning | Binary size |
| Generator output is tested as golden files per snapshot of the provider's API definitions. A plugin is tested against a live scan of the sandbox, after each change to the plugin and before each release | Testing |

**Design decisions the parts build on.**

- **Generated Go code and plans at run time, split by kind.** The generator emits a call stub, one Go function per SDK operation in use, so the linker still sees every SDK call. The plans ship as data, and a hand-written plan engine in the plugin's runtime runs them.
- **From an SDK response to `Properties`.** Generated writers, one per response shape, write the answer under the API model's member names. Nothing uses reflection at run time.
- **The shape of `Properties`.** The listed item's members are on top. Each read's answer sits under a member named after its operation, for example `Properties.GetBucketPolicy.Policy`. Nothing is merged or renamed.
- **Where the plan lives.** The plan format and its engine are per provider for now, in the AWS plugin's repository. Azure and Google Cloud may show what is common, and nothing is shared before then.
- **Packages.** One Go package of generated code per API service.
- **Children in a scan.** A child type is its own scan unit. It runs after the units of its parent types, and it is `Complete` only if every parent unit was `Complete`.
- **The derived ID's code.** A derived ID is the ResourceId that disco builds under a parent where the provider issues none. Its encoder lives in `plugin`, so the core and every plugin build the same string. Product code has no decoder, because `ParentResourceId` and `Properties` already hold the parts. Tests have one.
- **The generator's language.** Go. The generator spike, a throwaway Python prototype in `poc/generator-spike/` of the handoff folder, is the reference for the rules. The hint kinds may be renamed in the Go rewrite.

**What the generator spike shows.** The spike writes one plan per resource type. Measured on December 5, 2026: 188 plans for the 190 CloudFormation types of the six AWS services in scope (IAM, EC2 and VPC, S3, RDS, Lambda and KMS). A plan is data, and the spike runs it through the AWS command line. So the spike proves the rules and no code structure. Each part of a plan is something a plugin's code has to do.

| Part of a plan | What a plugin's code does with it |
| --- | --- |
| The list call, its fixed inputs and where its items are | Lists the type once per scan unit, or once per parent resource, and follows every page |
| The reads, each with inputs bound to the listed item, to a parent or to the ResourceId | Makes one call per resource, lists a denied one as unread, and leaves out a call whose value cannot fit |
| The ResourceId rule: a field, an ARN format or a derived ID | Builds the ResourceId and, for a child, the ParentResourceId |
| The parent types and the key fields | Runs a child after its parents and hands it their listed items |
| The paths of the tags, the unique ID, the creation time and the owner | Fills `Tags`, `UniqueId`, `CreatedTime`, `ManagedBy`, `OwnerAccountId` and `OwnerAccountName` |
| The sensitive, volatile and never-saved paths | Fills the catalog's `SecretPaths` and `Volatile`, and drops what is never saved |
| The IAM action of each call, and the scope | Fills the catalog's `Permissions` and `Level` |

### Part 1: the module and package layout of one plugin

This part gives the layout of a plugin's repository and its import rules. The names of single files may still change when the code is written.

```text
icearp/disco-aws              one Go module, github.com/icearp/disco-aws; builds disco-aws
  main.go                     func main() { plugin.Serve(aws.New()) }
  aws/                        hand-written runtime: the Provider and its Session
    provider.go               New, Descriptor, Open, Icons, ImportFocus
    session.go                identity, partitions, Sub Accounts, Regions, SDK clients, Collect
    errors.go                 SDK errors to the contract's error codes and to Unread
  internal/plan/              hand-written: the plan format as Go types, and its decoder
  internal/engine/            hand-written: runs one plan for one scan unit
  internal/services/          generated; never edited by hand
    services.go               the list of service packages, and the catalog
    ec2/                      one package per API service
      calls.go                one stub per SDK operation in use
      shapes.go               one writer per response shape
      plans.json              this service's plans, embedded in the executable
      register.go             the table from operation name to stub
    iam/ kms/ lambda/ ...     the same four files each
  gen/                        the generator, in Go
    inputs.lock               each input with its version and SHA-256
    hints/                    the hints and the two deny-lists
    testdata/                 golden plans; see part 7
```

- **One module holds the plugin and its generator.** The generator writes plans with the Go types of `internal/plan`, and the engine reads them with the same types, so the two cannot drift. The executable links only what `main` imports, so no generator code reaches `disco-aws`. The generator may import third-party libraries. Cost: what the generator depends on is listed in the plugin's `go.mod` and passes the same vulnerability and licence checks.
- **Three kinds of code, apart by folder.** Hand-written runtime in `aws/`, `internal/plan/` and `internal/engine/`. Generated code in `internal/services/`. The generator in `gen/`. Part 4 says how CI proves that nobody edited a generated file.
- **Who imports what.** `aws/` imports `plugin`, the SDK, the engine and `internal/services`. The engine imports `plugin` and `internal/plan`, and no SDK package. A generated service package imports the SDK's package for its service and the engine's types. `gen/` imports `internal/plan`. Nothing imports `gen/`.
- **Pruning.** The linker drops code that nothing calls, which is how a plugin keeps only the SDK operations it calls. Nothing linked into the executable may import `text/template` or switch off that pruning; Binary size has the rule. That binds `aws/`, the engine and the generated code. It does not bind `gen/`, which is never linked in.
- **Package names.** The runtime's package is `aws`, because the plugin's `main` calls `aws.New()`. The SDK has a package of that name too, and the runtime imports the SDK's one under another name. Each generated package takes the name of the SDK's package for its service, such as `lambdacore`, and imports that one under an alias. A plan names a service in the same way.
- **How many service packages.** Measured on December 7, 2026 in the spike's plans: the 167 plans that list a type call 262 operations in 10 API services, because the six namespaces span several APIs. The ten are `ec2`, `iam`, `kms`, `lambda`, `lambdacore`, `lambdamicrovms`, `lambdaweb`, `rds`, `s3` and `s3control`. Three plans call two API services each, so a plan belongs to the package of its list call and may name a stub of another package.
- **Plans as files.** One `plans.json` per service, embedded with `go:embed` and decoded when the service is first used. Measured on December 7, 2026: the spike's 188 plans are 251 KB as one indented file. Not chosen: plans as Go literals. The compiler would check them, but the generator's golden files and the shipped plans would then be two forms of one thing. The accepted cost: a malformed plan is found by a test when it is decoded, and not by the compiler.
- **Inputs with a version upstream.** The API models and the SDK. `inputs.lock` names each with that version and its SHA-256, and the generator fetches it when it runs.
- **Inputs with no version upstream.** The IAM Service Reference files and the CloudFormation schemas. No copy of them is committed. `inputs.lock` records each file's URL, fetch date and SHA-256, and the copies live in a private store that CI reads. Until that store exists the copies are on the maintainer's computer, and part 4 says what CI then leaves out. The committed plans are facts derived from them.
  - The reason: AWS's terms neither clearly allow nor clearly forbid copies in a public repository. Read second-hand on December 12, 2026. Neither the page of the Service Reference ([AWS](https://docs.aws.amazon.com/service-authorization/latest/reference/service-reference.html)) nor the page of the CloudFormation schemas ([AWS](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/resource-type-schemas.html)) states a licence for the files. The AWS Site Terms, last updated June 4, 2025, say that site content "may not be reproduced, duplicated, copied, sold, resold" and name "any commercial purpose without express written consent or license of AWS" ([AWS](https://aws.amazon.com/terms/)). The AWS Intellectual Property License, last updated October 27, 2025, allows copying AWS Content "solely in connection with your permitted use of the Services" ([AWS](https://aws.amazon.com/legal/aws-ip-license-terms/)). Not read: the AWS Customer Agreement, which defines AWS Content.
  - The accepted costs: someone without access to the store can run the generator on today's files only, and sees a difference. A pull request from a fork cannot run the regeneration check.
  - Not designed: the store.
- **No list of resource types is an input.** The schemas with a read or a list handler name the types. Measured on December 24, 2026: those are the 1,834 types that the CloudFormation registry lists as provisionable, 190 of them of the six services.
- **The endpoint file is one more input.** The generator reads the Go SDK's endpoints.json at the SDK version that `go.mod` pins, because it is where a service is marked global or regional. Rule 5 at the end of part 3 has the measurement.
- **Nothing from the sandbox is committed.** The repository holds no recorded sandbox responses. A live sandbox scan tests the plugin instead; part 7 has the reason.
- **Models that match the SDK.** A stub names Go identifiers of the SDK, so the generator must read the models that SDK release was built from. The generator therefore takes the models from the SDK version that `go.mod` pins. Measured on December 10, 2026: the Go SDK's repository holds the Smithy models, the API models the SDK is built from, in codegen/sdk-codegen/aws-models/. There are 457 files at the tag release-2026-12-09, and all ten API services of the spike's plans are among them, S3 Control as s3-control.json. Inferred from the order of the commits: a module's release tag points at a commit that follows the model update and the regeneration, so the model at that commit is the one the module was built from. The spike reads botocore's copy of the models instead. Measured on December 3, 2026: the two hold the same operations for the six services, except four legacy S3 operations that only botocore keeps.

### Part 2: the generator's stages

```mermaid
flowchart TB
  models["API models<br/>calls, pages, shapes"]
  reference["Service Reference<br/>actions, ARN formats"]
  cfn["CloudFormation<br/>types, handlers, keys"]
  hints["Hints, deny-lists<br/>what no file says"]
  endpoints["endpoints.json of the Go SDK<br/>global or regional"]
  plan["Stage: plan<br/>the generation rules give one plan per resource type"]
  plans["Plans, as data<br/>the golden files of the generator tests"]
  emit["Stage: emit<br/>Go code for the calls the plans name, and the catalog"]
  plansjson["plans.json<br/>embedded, per service"]
  calls["calls.go<br/>a stub per operation"]
  shapes["shapes.go<br/>a writer per shape"]
  register["register.go<br/>operation name to stub, per service"]
  services["services.go<br/>the catalog"]
  exe["disco-aws<br/>built with the hand-written runtime"]
  models --> plan
  reference --> plan
  cfn --> plan
  hints --> plan
  endpoints --> plan
  plan --> plans
  plans --> emit
  models -- "response shapes" --> emit
  emit --> plansjson
  emit --> calls
  emit --> shapes
  emit --> register
  emit --> services
  plansjson --> exe
  calls --> exe
  shapes --> exe
  register --> exe
  services --> exe
```

*Generator stages: 5 inputs, 2 stages, 5 kinds of generated file. Plans sit between the published AWS files and the generated Go code. Not shown: the lock file that pins the inputs, and the generator's report.*

The generator runs in two stages, plan and emit, with the plans between them as data. The diagram shows its inputs, the two stages and the kinds of generated file. The file names in the diagram are Candidate (not confirmed). A run has four steps.

1. **Verify the inputs.** The generator reads `inputs.lock` and stops when a file's hash differs. A model update therefore always shows as a change to the lock.
2. **Plan.** It applies the rules of the generation table (under Collection strategy and coverage) and the hints, and writes one plan per resource type. A known gap and a contained part are written into the plan with the reason. The generator stops with an error in four cases: a hint is used by no plan, a hint does not apply, a type is planned with a miss, or a type of a planned service has no plan, no other type that has it and no known gap. The fourth is a Candidate (not confirmed), and keeps a new type at AWS from being passed over in silence. The spike's `generate.py` stops in the first two cases and only reports the third. One case does not stop it. Some plans read by ID a resource that another record names, as a snapshot that a volume names. Such a plan that no planned type can trigger is kept and listed as idle. In the spike the hints give 188 plans; part 5 has the count of hints.
3. **Emit.** From the plans and the API models it writes, per API service, the plans file, one stub per operation that a plan calls, one writer per shape those operations return, and one reader per input shape that a plan fills. It also writes the catalog: one `plugin.Collector` per recorded plan.
4. **Format.** Every Go file passes through `go/format`. The same inputs give the same bytes: keys are sorted and no file carries the date of the run. The name of the list of resource types has the date of that input. The build that follows is the check that every SDK identifier a stub names exists.

**The plan.** A plan is the whole of what is known about one resource type, as data.

| Part of a plan | Holds |
| --- | --- |
| List | The operation, where its items are, and one binding per input |
| Reads | Each operation about one resource, with one binding per input, its IAM action, and the paths never saved. The read named after the type comes last, unless another takes a value from it: it is answered for every resource that is there, so it shows that what an earlier read did not find is a setting that is not configured |
| ResourceId | One rule of three: a member of the item, an ARN format with a binding per part, or a derived ID under a parent with its key fields |
| Facts | The paths of the tags, the unique ID and the creation time; where the owner is; the volatile paths; the scope and the call Region |
| Standing | Recorded, a contained part, the same resource as another type, or a known gap |

Only a recorded plan yields records. A contained part is not recorded as a resource of its own. A type that is the same provider resource as another type is not recorded either. The spike has one known gap: a type whose parent is in a service outside the scan.

A binding says where an input's value comes from. The spike's plans use eleven kinds, counted on December 7, 2026:

- a field of the listed item;
- a field of a parent's item;
- the resource's ID;
- the scanned account;
- an earlier read's answer;
- a fixed value;
- one of several parent types;
- each value of an enumeration (for a read, only the values named like an answer member that the listed item lacks);
- each set of a hint;
- another list call;
- a fact of the scan unit.

**The catalog comes from the plans.** For each recorded plan the generator fills a `plugin.Collector`.

| Field | Filled from |
| --- | --- |
| `CollectorId` | `aws`, the API service and the type's own name in lower case, as in `aws.ec2.flowlog` |
| `Permissions` | The IAM actions of the plan's calls |
| `RunsAfter` and `Parents` | The collectors of the plan's parent types, in both. The collectors whose records can name what the plan reads by ID, in `RunsAfter` alone. Part 6 has the rule |
| `References` | The plan's reference paths |
| `Level` | The plan's scope |
| `Replacement` | Whether the plan has a unique ID, a creation time or neither |
| `Volatile` and `SecretPaths` | The plan's paths |
| `Fields` | The paths of the item's shape, and of each read's answer under its operation's name |

Candidate (not confirmed), as built: `Fields` stops where a shape comes again inside itself. A path of the catalog stops at a map, because the grammar of a stored path has no step for the values of one. The members of an answer that are about its pages are in no record and not in `Fields`.

**Rules that the spike did not have.** Candidate (not confirmed), as built in `icearp/disco-aws`:

- **Tags that only the listed item has.** AWS's list calls for IAM users and virtual MFA devices return no tags, although the model gives the item a member for them. Where a read about the one resource returns the tags, they come from it. Else they come from the type's own call, named `List`, the type or the end of its name, and `Tags`. Several such calls, and one whose required inputs the resource does not fill, stop the generator.
- **A read with optional inputs only** is planned where it is named after the type and an optional input takes the resource's name, as `GetUser` does. Without that input AWS answers for the caller.
- **Policy documents.** A text member whose name ends in `Policy`, `policy` or `Document` holds JSON, in some answers percent-encoded, and is stored as JSON. Text that does not decode stays text.
- **The size of a page.** Where the API model has a limit for the size of a page, the plugin asks for 100 items, or for the limit where that is lower. Measured on December 26, 2026: without a size EC2 answers `DescribeVpcBlockPublicAccessExclusions` with `MissingParameter`, and with the model's own limit of 1,000 it refuses 13 other list calls, which take at most 100, 200 or 255. All of them took 100. Cost: more calls for a type with many resources than pages of 1,000 would need.
- **Paging with no paging data.** Measured on December 24, 2026: 16 operations that the plans of the six services call answer in pages, and the model does not say so. There the names of the members say it. An answer that is marked as cut short and has no token of a next page ends the unit with an error.
- **A policy names many resources.** An ARN with a wildcard, a variable or a space in it gives no edge.

**Why two stages.** A plan can be read, compared and tested without building Go code. The test that every hint changes a plan needs only the plan stage. A change in AWS's models shows first as a change in the plans, which is where a reviewer can judge it.

### Part 3: the interface between generated collectors and the runtime

This part says where the line runs between the generated stubs and writers and the hand-written plan engine. The rule: generated code knows the SDK and knows nothing about resources. The engine knows resources and knows nothing about the SDK. The two meet in a value tree, the form in which a stub hands an API answer to the engine.

```go
package engine

// Value is one API answer as a tree: map[string]Value, []Value, string, bool,
// int64, float64 or nil. Members carry the API model's names.
type Value = any

// Call is a generated stub for one SDK operation. It makes one request and
// returns one page. next is empty on the last page.
type Call func(ctx context.Context, in map[string]Value, token string) (out Value, next string, err error)

// Outcome is how the error of a call about one resource is sorted.
type Outcome int

const (
	NotConfigured Outcome = iota // the member is absent; nothing is noted
	Denied                       // listed in Unread as AccessDenied
	Gone                         // listed in Unread as NotFound, unless a later read is answered
	Fatal                        // ends the stream with one of the contract's errors
)

// Env is what the runtime hands the engine for one scan unit.
type Env struct {
	Unit     plugin.Unit
	Calls    func(service, operation string) Call // stubs bound to this unit's Region
	Classify func(operation string, err error) (Outcome, error)
	Parents  func(resourceType string) (items []Value, complete bool) // what an earlier unit listed
}

// Run lists one resource type in one scan unit and yields its records.
// It yields plugin.Complete last, and only when every list call returned its last page, but for
// an error that says that there is nothing to list, and for a parent, or an item of
// another list call, that is gone or has nothing of the kind.
func Run(ctx context.Context, p *plan.Plan, env Env) iter.Seq2[plugin.Record, error]
```

| Job | Generated code | Hand-written runtime |
| --- | --- | --- |
| One API request | The stub fills the SDK's typed input from named values, calls the client, and returns the answer as a value tree with the token of the next page | None |
| Paging | The stub says whether a page follows, from the paging data in the API model | The engine asks until the last page |
| Finding the items | None | The engine walks the plan's items path, and leaves out the items a hint excludes |
| ResourceId and ParentResourceId | None | The engine, by the plan's rule. A derived ID is built by the encoder in `plugin` |
| Reads of one resource | The stubs | The engine binds each input, and puts each answer under a member named after its operation |
| Sorting an error | None | One function in `aws/errors.go`, for every call |
| `Unread` | None | The engine adds the call and its code, and goes on |
| Tags, `UniqueId`, `CreatedTime`, `ManagedBy`, `OwnerAccountId`, `OwnerAccountName` | None | The engine reads the plan's paths, and looks the owner's account up in the provider's table of known accounts |
| Relationships | None | The engine walks the finished tree |
| Paths never saved | None | The engine removes them before the record is built |
| The complete claim | Never | The engine, by the rules under Paging and Children |

- **A stub sets only the inputs a plan fills.** The generator knows them all, so a stub has one typed assignment per input and nothing is set by reflection. A value of the wrong kind is a generator fault, and the unit ends with `Internal`.
- **Writers build a tree, not text.** The engine reads fields of an answer before it is encoded: for the ResourceId, the tags, the next call's inputs and the edges. So a writer returns a value tree, and the engine encodes `Properties` once.
- **A nil member is left out, and an empty list stays an empty list.** So an AWS record never holds a null. Tested on December 12, 2026 with `poc/go-sdk-probe` in the handoff folder, a throwaway Go program that runs on made-up answers, with version 1.49.1 of the AWS SDK for Go. In each of the five protocols the six services use, an empty list arrives as an empty list and an absent one as nil. One list was tried per protocol, in KMS, Lambda, EC2, IAM and S3. In the two JSON protocols a member that is null arrives as nil, like an absent one, for text and for a list, and empty text arrives as set.
- **Values that JSON has no type for.** A timestamp becomes a string in RFC 3339 form, in UTC. A blob becomes base64 text. A 64-bit integer stays a number.
- **Errors.** A stub returns the SDK's error untouched. For a list call every error is fatal, and `Classify` turns it into one of the contract's errors, but for a list call about one parent, or about one item of another list call: see Children, below. The reason is the same for both: the one can be gone since it was listed, or be refused to the identity, and that says nothing about the others. A hint can name the code with which a service says that there is nothing to list. For a call about one resource, `Classify` sorts the error three ways, as the contract sets out: not configured, denied or gone, and anything else, which ends the stream. Denied and gone are kept apart for the code in `Unread`. Not measured: which error codes go where. Open questions has the task. The generation table's name rule takes a code that contains `NoSuch`, `NotFound` or similar to mean that the identifier does not exist, and one that begins with `UnsupportedOperation`, or that is `InvalidAction`, to mean not configured. For a list call the last two mean that the Region lacks what the call lists, and `Classify` gives `plugin.ErrUnsupported`. Measured on December 26, 2026 on EC2 in 17 Regions: `UnsupportedOperation` for four types, as carrier gateways, and `InvalidAction` for the three of Verified Access. An answer with the status 403 and no code is a refusal. Measured on December 3, 2026: it recognised 46 of 49 cases of an identifier that does not exist.
- **Relationships.** The engine emits a `References` edge for every string in the tree that is a full ResourceId. It also emits one for every value at a reference path of the plan, as AWS gives it, except as "Reference paths" below says: a short ID such as `subnet-…` stays short, and the core finds the resource with that unique ID. It is not filled into an ARN, because the ARN needs the account of the target, and AWS mostly does not give that beside the ID. With the scanned account in it, the ARN of a subnet that another account shares would name nothing. Every edge is `References` for now. Types that say more, or that imply a direction, are added later. Until then no AWS edge has the type `AttachedTo` or `Contains`. Measured on December 10, 2026: the best rule without hints sorted 57 of 71 hand-labelled references correctly, so a rule alone does not give those types.
- **Reference paths.** The generator finds them by the names of members. Decided: a hint of the kind `holds_id` corrects the rule. The rule itself is a candidate (not confirmed), as built in `icearp/disco-aws`:
  - A member that holds text, or a list of text, is a reference where its name ends in the name of a planned type with `Id` or `ID` after it, or `Ids` for a list, at the start of a word, as `TargetSubnetId` does. The longest such type name counts, and it has to have a unique ID.
  - It is one also where its name is that of the member which holds the unique ID of a type of the same service, as `GroupId` for a security group. A word can stand before such a name only where the name has several words itself, as in `SourceTransitGatewayAttachmentId`.
  - A type that is listed once in an account is referred to only from such a type, and a type with a Region only from one with a Region, because the core looks in the Region of the source alone.
  - An ID beside the `Arn` of the same resource is left out, because the ARN has an edge already.
  - A text is split at its commas, because a Spot Fleet gives several subnets in one. A part with a slash is no unique ID: it is the alias of a KMS key.
  - A hint can also name words that get no edge, because they lead to no resource: `local` for the gateway of a route, `amazon` for AWS's own address pool, and the made-up volume IDs of copied snapshots.
  - Known limit: a grant of S3 Access Grants has no edge to the default location. That location has the ID `default`, and so has the S3 Access Grants instance. The core would show the instance where the location is not in the inventory.
  - The generator's report lists names of members that can hold an ID and are no reference in at least one place, so that a reader of a regeneration sees what has no edge.
  - Measured on January 1, 2027: 409 paths on 112 types of the six services. On the properties of 147 resources stored from two sandbox Regions on December 30, 2026, each of the 135 IDs at these paths named exactly one resource of the same Region.
- **A new kind in a union.** A member of a union that the SDK does not know is stored under its name with the value null, because the SDK gives no more.
- **An answer that is one item.** Where the whole answer of a call is the item and holds no value at any depth, there is no resource. Measured on December 26, 2026: S3 answers so for a Multi-Region Access Point that has no policy.
- **Children.** When a unit ends, the session keeps the fields of its items that child plans bind, and each item's ResourceId, until the scan ends. A child unit reads them through `Parents`. A child makes no complete claim unless every parent unit was complete. When a parent unit was not complete, the child still lists under the parents it was given. Two kinds of error about one parent do not stop the others. A parent that is gone, or that has nothing of the kind, has no children. Where the identity may not list the children of one, those of the others are recorded, and the unit then ends with that error, so it is not complete. Any other error ends the unit at once, because it can be one of the whole service. The same holds for an item whose parent no unit listed. Why: one function or bucket with a policy of its own would otherwise hide the children of every other.
- **One unit, one goroutine.** The core sets how many units run at once. Inside a unit the engine makes its calls one after another, for now, and yields a record as soon as its reads are done. Memory then holds one page, plus what is kept for children. Not measured: how slow one call at a time is for a type with many reads per resource, such as an S3 bucket. "Concurrency in a large account" under Open questions has it.

**Rules beyond the engine.** The rules below settle points that the interface above does not cover: in the catalog, the core, the runtime and the generator. Other parts of this section refer to them by number.

1. **The catalog names what runs first, and the core orders the units.** A child unit runs after the units of its parent types, and the core expands units from the catalog. So each catalog entry lists the collectors whose units must finish first, and the core orders the units. When a user scans only a child type, the core adds its parents. The same field orders a read by ID of what another record names: it runs after the units that can name it. The field's name in the contract is `RunsAfter`.
2. **The core applies the in-use rule.** A provider-owned item is recorded only when it is in use. Where no list filter says that it is, it is kept only when a recorded resource refers to it. That is known only when the other units have finished, and the contract gives a plugin no step at the end of a scan. So the plugin marks such a record as kept only if referenced, and at the end of the scan the core drops each marked record that no stored reference points to. The mark's name in the contract is `KeepIfReferenced`.
   - A reference comes from the current version of a resource of another type. It is an edge to the item's ResourceId or, in the same Region, to its unique ID, the item as the resource's parent, or the item's unique ID as a whole text in the properties of a resource of the same Region: EC2 names a prefix list `pl-…`, with no ARN. A marked item that only other marked items refer to stays while one of those is in use, so two that refer only to each other both go.
   - Several Sub Accounts can use one item, as a shared subnet or a prefix list of AWS, and each sends it with the same ResourceId. The inventory has one row for it, and a reference in any of the Sub Accounts keeps the item. Once the owner's Sub Account has the row, the record of another Sub Account is left out, marked or not, so the owner's row does not change at each scan. The unit still counts the record and its unread calls. An item that no scanned Sub Account owns, as one of AWS, has its row in the Sub Account that sent it last.
   - Known limits, all with more than one Sub Account. Where two scans run at the same time, one can drop an item before the other has stored what refers to it. The item is then missing until the next scan of the other Sub Account. Where a Sub Account that has the row stops sending an item, and another one still sends it, the scan can log `Deleted` and then `Created`.
   - A stored resource counts also when this scan did not read it, as in a scan of one service. A scan that is stopped drops nothing, because not all of its references have come, so until the next scan ends the store can hold an item that is not in use.
   - Cost: a unit that fails or is denied can hide a reference, and the scan drops all the same. An item that is new and that only this unit names is then missing until a scan in which the unit is complete. An item that an earlier scan kept stays, because the unit's earlier records stay too. The alternative, to drop nothing in such a scan, would fill the inventory with every item that AWS offers, because one denied unit is common.
   - An item that is new in the scan goes with its change, as if it had never arrived. One that an earlier scan kept is `Deleted`, in a period from when its last reference was last seen. It still exists at the provider: the account no longer uses it.
   - Candidate (not confirmed): a unit's record count is what the provider sent, dropped items included, and the counts of changes leave them out.
   - Measured on December 26, 2026 in two Regions of the sandbox: of the 32 prefix lists that AWS owns, the one that a gateway endpoint's route names was kept and 31 were dropped, and a second scan logged no change. Measured on the same day, on made-up records: with 300 marked items and 20,000 resources of about 2 KB in one Region, the drop takes 1.0 second. With 300 such items that an earlier scan kept, beside 5,000 resources that all changed, it takes 0.12 seconds.
3. **`ResourceName` and `AvailabilityZone` are filled by two general rules.** Both are fields of `plugin.Resource`, and the generation table has no rule for either. The spike applies both rules.
   - **`ResourceName`** is the listed item's member `Name`, else the member named after the type with `Name` added, else the member named after the list call's noun with `Name` added, else the value of the `Name` tag, else empty. The rule has no step for members that end in `Identifier`; such a step would name 7 RDS types.
   - Measured on December 12, 2026 on the 167 plans of the spike that list a type: 29 plans name from a member, 106 from the tag and 32 from nothing. Measured on December 10, 2026: 83 of the 106 are EC2 types.
   - **`AvailabilityZone`** follows FOCUS 1.5, where the column is one text value and must be null when a charge is not specific to a zone. The engine collects the values of the item's text members, and lists of text, whose names end in `AvailabilityZone` or `AvailabilityZones` and that are not inside a list of items. Exactly one distinct value fills the field. None or several leave it empty, and the zones stay readable in `Properties`.
   - Measured on December 10, 2026: 24 of the 167 types hold zone data. 13 hold one text member outside a list, 6 hold a list of zones outside a list of items, and 5 hold only zones inside lists of items. Measured on December 12, 2026: 19 plans have a zone member the rule reads. Not checked: what RDS means by `SnapshotAvailabilityZone`, which the rule also reads.
   - Measured on December 12, 2026 on the spike's saved sandbox records (`measure_name_zone_records.py` in the handoff folder), each resource counted once. Names: 365 of 368 resources of the 19 types named from a member got a name. 9 of 385 resources of the 34 types named from the tag got one, because few sandbox resources carry a `Name` tag. 191 resources of 30 types have no source. Zones: 7 types with a zone member returned a resource. Network interfaces, subnets, volumes and DB instances got one zone on every resource (60 in all). Snapshots and the two Client VPN types got none on any (67 in all). No resource had several zones.
4. **Quotas come from one hand-written collector.** The details below, but for the collector itself, are Candidate (not confirmed). No plan yields a `plugin.Quota`, and Service Quotas is the source of quotas. So the runtime has one hand-written collector for it. It is the single exception to the rule that no resource collector is written by hand, because that one API covers every service and so does not grow with coverage.
   - **Which quotas.** Those of the services that the generated collectors cover, by a list in the collector. Measured on December 26, 2026: Service Quotas lists 328 services, and the nine codes that belong to the six services have 2,080 quotas in us-east-1. A test fails for a generated service that is not in the list.
   - **The account's own quotas.** AWS lists a quota of the whole account, as IAM's, in us-east-1 only. A second collector, which runs once for the account, reads those, and they have no Region. Not checked: which Region lists them outside the partition `aws`. There that unit is `Unsupported`.
   - **Usage.** Service Quotas has no usage. A quota can name a CloudWatch metric, and where that metric's statistic is `Maximum` its last value is the usage. Measured on December 26, 2026 in us-east-1: of the 2,066 quotas of eight of those codes, 78 name such a metric, and 8 of the 78 had a value. A metric with the statistic `Sum` counts calls and not what the account has, so it gives no usage. AWS counts each 5 minutes and stops after the last resource of a kind is gone, so the collector looks back 15 minutes, and a usage can be null where it is zero.
   - **Cost.** The collector asks with `GetMetricStatistics`, one call for each such metric, because the first million calls in a month are free. `GetMetricData` takes 500 metrics in a call and is always charged ([CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/), read on December 26, 2026).
   - **How the plugin says it.** A collector with no resource type is one of quotas, so the contract needs no new field. Its unit vouches for all quotas of its Sub Account and Region. Two such collectors of one Level would take away each other's quotas, so the core refuses a catalog that has them. It also refuses a quota from a collector that has resource types, because that collector's claim is not for quotas: the unit ends as it does for any record that the core refuses.
   - **Quotas that are left out.** `ListServiceQuotas` leaves out a quota whose value for the account AWS does not have. Measured on December 26, 2026 in us-east-1, against `ListAWSDefaultServiceQuotas`: 31 quotas of eight codes are missing, 16 of them of S3, 8 of EBS, 5 of EC2 and one each of VPC and Lambda. The collector leaves them out too, because the default need not be the account's limit.
   - What ends the unit with an error, because the quotas that are missing would read as gone: a quota that AWS lists without a value, a list that breaks off after its first page, and a unit for which AWS lists no quota of any service. Where AWS does not have a service in a Region, the unit goes on.
5. **Global or regional comes from the Go SDK's endpoint file.** The generator reads whether a service is global or regional from the Go SDK's endpoints.json, at the SDK version that `go.mod` pins. The spike reads it from botocore's endpoint file.
   - Measured on December 10, 2026 at the tag release-2026-12-09: the file marks IAM with isRegionalized false and the partition endpoint aws-global, and it gives the spike's answer for all six services.
   - Not chosen: the Smithy models, because they have no such field. Guessing it from their endpoint rules was right for the 10 models in scope and wrong for 7 of 28 models by one reading of the rules and 8 by another, among them Shield, WAF, Health and Network Manager.
   - Still needed: the hint that sends Multi-Region Access Point calls to us-west-2, which no source states.
   - Not checked: whether the SDK plans to drop the file, which is in an older format.
   - Inferred: the file is keyed by endpoint prefix, and one of the ten models, lambda-microvms, declares none, so its signing name would be the key.

### Part 4: generated files

This part says which generated files are committed, how CI proves that they are untouched, and how an update of AWS's API models is reviewed. A plan is the data the generator writes for one resource type: how the type is listed, read and identified. The generator spike is a throwaway Python prototype of the generator, in `poc/generator-spike/` of the handoff folder.

- **Everything generated is committed.** That is the four files of each service package (`calls.go`, `shapes.go`, `plans.json` and `register.go`), `services.go` and the generator's report. A build from a tag then needs no generator run and no network, and a reviewer sees every change as a diff. Cost: large diffs. Measured on December 7, 2026: the spike's plans are 251 KB. Not measured: the size of the generated Go code.
- **A header marks each generated Go file.** The first line is `// Code generated by disco-aws/gen. DO NOT EDIT.`, the form Go's tools recognise ([Go](https://go.dev/s/generatedcode)).
- **CI proves that nobody edited a generated file.** On every pull request it runs the generator from the committed `inputs.lock`, the file that names each input with its version and SHA-256, and fails when any file differs. The same run proves that generation gives the same bytes twice. Costs:
  - CI must fetch the versioned inputs, or keep them in a cache keyed by their hashes.
  - CI must read the inputs that have no version upstream from the private store (part 1). A pull request from a fork cannot do that.

  Until the store exists, CI runs neither this check nor the test that every hint changes a plan. `make generated` runs both on the maintainer's computer, before each commit that touches the generator, its hints or its inputs.
  - Measured on December 11, 2026: one plan run of the Python spike takes 0.9 seconds on the six AWS services in scope (IAM, EC2 and VPC, S3, RDS, Lambda and KMS). Measured on December 26, 2026 on the same six services: a run of the Go generator takes 0.3 seconds.
- **One command regenerates:** `go run ./gen`.
- **The report.** The generator writes `gen/report.json`, sorted and with no date, so that its diff is the summary of a regeneration. It lists the types planned, each known gap and contained part with its reason, each hint in use, each call the two deny-lists leave out, each plan that is idle, every IAM action called, and each type's ResourceId rule. The `coverage` command takes its counts of the hints in use and of the calls the deny-lists leave out from `Descriptor.Coverage`, which the generator writes from the same facts as this report.
- **A model update is one pull request, read in three layers.**
  1. `inputs.lock` and `go.mod`: which SDK version, and which input files changed.
  2. `report.json` and the `plans.json` files: what the change means for types, calls and IDs. This is where a reviewer judges it, because a plan can be read and compared without building Go code (part 2).
  3. The Go files, which follow from the plans and which the build checks.
- **What a reviewer must not miss.** The report puts these three first.
  - A new IAM action, because users must grant it.
  - A changed list in `Volatile`, `SecretPaths` or `Ordered`, because it changes `SchemaHash`, the fingerprint a catalog entry carries of its lists of paths.
  - A changed ResourceId rule for a type that already ships, because every stored resource of that type would show as deleted and created again.

  Not decided: whether a changed ResourceId rule stops the generator until someone accepts it by name. That is settled when it first happens. Candidate (not confirmed): the generator stops. Not measured: how often AWS changes an identifier in a model.
- **Who opens the pull request.** A scheduled job. Once a week it raises the SDK version, runs the generator, opens one pull request and reports the new types. Anyone can run it by hand sooner. Cost: a new type or a fix arrives up to a week late. Measured on December 11, 2026, from the release tags of [the Go SDK's repository](https://github.com/aws/aws-sdk-go-v2/tags): a release on 17 days of October 2026 and on 20 days of November 2026, about one per working day.
- **When the generator stops.** It stops on a miss, on an idle hint, on a hint that no longer applies, or on a type that nothing accounts for, which is a Candidate (not confirmed), and there is then no output to review. The job opens an issue that carries the generator's error, and later runs update that issue.

### Part 5: hints and deny-lists

This part gives the format of the hint file and of the two deny-lists, the rules on secret values, and the test that keeps every hint needed. A hint is a declarative exception to a general rule of the generator. A deny-list names operations that generated plugins do not call.

**The hint file**

- **One file of hints.** `gen/hints/hints.json` is a list, sorted by kind and target. Each entry has:
  - a `kind`;
  - a `target`: a resource type, an operation or an input;
  - a `value`;
  - a `why` of one sentence;
  - a `source`: the URL or the measurement that shows the fact.

  JSON has no comments, so `why` and `source` are fields, and both are required. The spike's file differs: it is one object per kind and gives a reason only for some kinds.
- **The kinds are a closed set, in code.** Each kind is a Go type in `gen/` with a check of its own: the target must exist in the inputs, and the value must have the kind's form. An unknown kind, or a hint that does not apply, stops the generator. Measured on December 12, 2026: the spike has 55 hints of 21 kinds in use, and the hint test finds none idle. Measured on December 11, 2026: two more kinds are defined and unused.
- **Adding a hint.** The pull request holds the entry, with its `why` and `source`, and the plan diff it causes. A hint is used only where no general rule and no published provider metadata gives the fact. So the `why` says which rule or metadata was looked at first.
- **Names.** The kinds have the names of the spike's file.

**The test that every hint changes a plan**

A hint is used only when required, and this test enforces it. It removes each hint in turn, runs the plan stage and compares the plans.

- A hint whose removal changes nothing fails the test.
- A hint whose removal stops the generator counts as needed, because another hint depends on it.

The test runs on every pull request, once CI can read the inputs (part 4). The spike's version is `check_hints.py`. Cost: one run of the plan stage per hint. Measured on December 11, 2026: one run of the Python spike takes 0.9 seconds. Measured on December 12, 2026, when the spike held 56 hints, one more than it kept at the end of that day: the whole test took 54 seconds. Measured on December 26, 2026: the test takes 2.7 seconds in Go, for 54 hints.

**The two deny-lists**

- **Two files of denied calls.** `gen/hints/deny-secret-reads.json` and `gen/hints/deny-reads-that-write.json`. Each entry has an `operation`, a `why` and a `source`. An entry of the second file may name a service-linked role; the call is then made only when that role already exists.
- **The deny-list of secret reads holds two classes only.**
  1. An operation that mints a new secret on each call. Its checksum would differ on every scan, so it carries no signal, and the call leaves a live credential behind.
  2. An operation whose answer is a stored secret's value, where another planned call already shows that the secret changed. The scan role would need a grant that redaction does not limit, for no added signal.

  Every other read is called. Once redaction is built, its secret paths are redacted to the marker with the checksum, which replaces the value and holds a short checksum of it, so a changed secret shows as a change.
- **The file is empty for the six services.** Measured on December 12, 2026 with `measure_deny_candidates.py` in the handoff folder: 164 of the 1,669 operations have an answer that may hold a secret. The IAM Service Reference, AWS's published files of IAM actions with their write and data-plane flags, keeps out 98 as writes and 2 as data plane. 14 have no IAM action of their name, and 2 were on the spike's deny-list at the time. 48 remain, and the API model marks the secret paths in 33 of them.
- **Two reads are planned under this rule.**
  - `ec2:DescribeInstanceAttribute` for an instance. `UserData` is stored as returned and scanned like any other value; see "Secret paths follow the model's marks" below.
  - `lambda:GetLayerVersion` for a layer version. Its download link is not saved, as for `lambda:GetFunction`.

  No rule plans `ec2:GetPasswordData` or `lambda:GetLayerVersionByArn`, because no CloudFormation handler names them. Not tested against a real resource: the sandbox has no instance and no layer.
- **A denied call that no plan would make is reported, and is not an error.** A deny entry guards against a plan that a later model may bring, so an idle one is harmless. The report lists it and the entry is kept.

**Secret paths follow the model's marks**

- **The rule, for when redaction is built.** A path that the provider's API model marks sensitive is redacted whole. The model's marks are followed in all places. No hint adds a mark and no hint clears one, so there is no hint kind for either.
- **EC2 user data.** The model marks user data in some answers and not in others, and the rule is applied as it stands:
  - It is redacted whole in the answers where the model marks it: `DescribeLaunchTemplateVersions`, `GetLaunchTemplateData`, `DescribeSpotFleetRequests` and `DescribeSpotInstanceRequests`.
  - It is stored as returned, which is base64 text, and scanned like any other value in `DescribeInstanceAttribute`, where the model does not mark it. The reason: well-designed user data never holds a secret.

  A consequence: the same script is hidden on a launch template and readable on the instance it launched.
- **Measured** on December 12, 2026 in the EC2 model of botocore 1.44.18: the text shape `SensitiveUserData` carries the mark, as do 22 of the model's 4,613 shapes.
- **Not verified, from memory:** the mark is Smithy's sensitive trait, which is about keeping a value out of logs.
- **Decided, and no candidate:** the secret scanner does not decode base64 text. That is the default of Betterleaks, a decode depth of 0. So a secret in an instance's user data stays unredacted then too.
- **Measured** on December 21, 2026 with Betterleaks v1.10.1 (`poc/betterleaks-probe/base64-and-time/` in the handoff folder, on made-up values): a GitHub token inside base64 user data gave no finding at decode depth 0, and one finding at depth 1 and at depth 2.
- AWS says "User data must be base64-encoded" and limits it to 16 KB in raw form ([AWS](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-add-user-data.html), read second-hand on December 12, 2026).

**A read made once per value of an input**

Some reads take an input with a fixed set of values and are made once per value. Such a read keeps only the values named like an answer member that the listed item lacks. This is a general rule and needs no hint.

- The generator prints the values it drops, so a reviewer sees them, and stops when it would keep none.
- Measured on December 12, 2026: three plans have such a read. The rule keeps 4 of 16 values for an instance and every value for a volume (2) and a VPC (3).
- Without the rule, the instance read is made once per value of its `Attribute` input, which is 16 calls per instance. The 4 values kept are those whose answer `DescribeInstances` does not already hold: `userData`, `disableApiTermination`, `disableApiStop` and `instanceInitiatedShutdownBehavior`.

### Part 6: parents and children

This part says in what order the units of parent and child types run, and what a child unit does when a parent unit failed, is gone or is one of several. A scan unit is one collector run in one scope: a collector, a Sub Account and a Region. A collector is the catalog entry of one recorded plan.

The base rules, stated in other sections:

- A child type is a scan unit of its own.
- The catalog names what runs first, and the core orders the units.
- A child unit is `Complete` only if every parent unit was.
- When a parent unit was not complete, the child lists under the parents it was given.
- When a user scans only a child type, the core adds its parents.

The rules of this part:

- **What `RunsAfter` holds.** `RunsAfter` is the field of a catalog entry that lists the collectors whose units must finish first.
  - For a child plan: the collectors of its parent types. The generator derives them from the plans.
  - For a plan that reads by ID what other records name: the collectors of the types whose records can name it. That is every type whose listed item, or the answer of one of its reads, can hold a text member with the ID field's own name. It needs no hint.
  - `Parents` holds those of them that are parents, so an entry that only names what the plan reads by ID is in `RunsAfter` alone. The rule for `NotRun`, below, asks the parents only. A unit is `Complete` only if every unit it runs after was, parent or not: a record that an incomplete unit did not name would otherwise read as deleted. Not designed: a unit that names and is `Complete`, with a record of which one read was refused. The ID that this read would have named is not read, and its record then reads as deleted.
  - Not chosen: running a read by ID after every other unit in its scope, because `RunsAfter` cannot say that.
  - Accepted risk: an ID that sits where the model does not describe it, as inside a free-form document, is not followed.
  - Measured from the API models on December 12, 2026 with `measure_can_name.py` in the handoff folder under poc/generator-spike/: of the 167 plans with a scope, 3 can hold a snapshot's ID, those of the volume, the EC2 fleet and the Spot fleet, and none can hold an FPGA image's ID.
  - The spike has the rule: generate.py lists those types in each plan and reports the plan for FPGA images as idle, and run.py searches only the records of the listed types. `check_named_by.py` and `check_runner_rules.py` test it, and the second fails when the rule is switched off.
- **Which unit waits for which.** A unit waits for every unit of its `RunsAfter` collectors in the same Sub Account and the same scope. The generator stops on a child whose parent has another scope, as when one is regional and the other global. The rule for such a pair is designed when a real one exists. Measured on December 11, 2026 on the spike's plans with `measure_parents.py` in the handoff folder, under poc/generator-spike/: 32 plans take an input from a parent's item. One of them is recorded as part of its parent and is not a unit. For the other 31, a child and its parent are both regional in 37 pairs and both global in 1, and none is mixed. So no plan needs a rule for a mixed pair today.
- **Order and cycles.** The core starts a unit when the units it waits for have ended, within its limit on units at once. The generator stops on a cycle, and the core refuses a catalog that has one. Measured on December 11, 2026: the spike's plans have no cycle, and the longest chain is a child of a child.
- **A parent unit that listed nothing because it failed.** The child unit has no parents to list under. It would make no call and yield no record and no complete claim, so nothing of its type is read as deleted.
  - The core does not start such a unit. It records the outcome NotRun, with the parent unit as the reason. If the parent's retry succeeds, the child runs.
  - With several parent types, NotRun applies when no parent unit gave the child a parent and at least one of them was not complete. A parent unit that is complete and empty gives an empty child, which is complete if every unit in its `RunsAfter` was.
  - The scan's summary counts NotRun units beside the units of every other outcome. The unit's row names the parent unit that caused it, in `Error`, and `disco scan units` shows it. The outcome rates show NotRun as a rate of its own. scan --fail-on accepts it as a name.
  - Cost: one more outcome in the contract, the store and the screens.
  - Not chosen: giving the child its parent's outcome, or Failed, which the outcome table gives a stream with no claim and no error.
- **A parent that is gone.** A complete parent unit no longer returns it, so the child unit does not list under it. If the child unit is complete, the children of that parent are recorded as deleted in the same scan.
- **Several parent types.** A child waits for all of them. Measured on the spike's plans: two plans have more than one parent type.
- **Parents added for a child-only scan are stored like any other unit.** A unit that ran is recorded, and the summary shows these as units the scan added. Not chosen: listing the parents and throwing the records away, because that would hide work the scan did. Cost: a scan of one child type also changes the stored state of its parents.
- **Memory.** The session keeps, for each parent item, its ResourceId and the fields that child plans bind, until the scan ends (part 3). Not measured: how much that is for a large account.

### Part 7: a plugin's tests

This part lists the tests of a plugin, what each proves and when each runs. Three things are set under Testing: the generator's output is compared with golden files per snapshot of the API definitions; a sandbox account is scanned live after each change to the plugin and before each release; and the live scan makes one resource that the scanning role may list but not describe.

| Test | What it runs | What it proves |
| --- | --- | --- |
| Rule tests | The plan stage on small made-up models in `gen/testdata/`, one case per generation rule and per hint kind, against golden plans | Each rule, apart from AWS's models, so a model update cannot change the expected result |
| Regeneration check | The whole generator on the committed inputs (part 4) | The committed plans and code are what the generator writes. They are the golden files for the real models |
| Hint test | Part 5 | Every hint is needed |
| Engine tests | The hand-written engine on made-up plans and made-up calls, with no SDK | Paging, the items path, the ResourceId rules, the kinds of binding, the unread list, the sorting of errors, the complete claim, the paths never saved |
| Writer tests | A generated test fills every member of each SDK answer type and checks what the generated code makes of it. Not tried | The stubs and the writers, on every pull request, with no sandbox data |
| Live sandbox scan | The built plugin against the sandbox account, run by hand after each change to the plugin and before each release. `make sandbox` of `icearp/disco-aws` runs it: it makes resources, scans twice, changes them, scans again and compares the logged changes with a list. The usage of a quota that moved is left out of the comparison. It fails when a collector has no unit. It scans every service of the plugin, and makes resources in IAM, EC2, S3 and Lambda only. Of every other type, such as those of RDS and KMS, it proves that the call that lists it works under the printed policy. It proves the calls that read a resource, or that list what is under a parent, only where the account has such a resource or parent anyway. Nothing it returns is committed | The SDK's decoding, the stubs, the writers, the engine and the transport together, on real answers. CI does not run it, so a pull request's checks do not show such a break |
| The denied resource | Part of the live sandbox scan | A denied read is listed as unread and the unit goes on. A denied read of any other resource fails the test |
| Size | The built executable against a budget | Nothing switched off the linker's pruning (see Binary size) |

- **What runs when.**
  - On every pull request: every test of the table but the live sandbox scan. Until CI can read the inputs (part 4), the regeneration check and the hint test do not run there.
  - By hand, after each change to the plugin and before each release: the live sandbox scan, with the denied resource.
  - After release 0.1, also on a schedule: a live sandbox scan. It would find what changes on AWS's side while the plugin stays the same, such as a call that needs a new permission. It waits for three reasons. Before 0.1 nobody depends on the plugin. The job needs lasting access to the sandbox account. And the live scan makes IAM roles, a right that a job should not have, while a job that only reads finds a sandbox that is nearly empty between runs. Not decided: how the job gets resources to scan. Cost of waiting: a change on AWS's side is found when somebody next runs the live scan.
  - On a schedule: the model update of part 4.

  This part does not change the done-when checks of the build order.
- **No recordings.** Nothing from the sandbox is committed, and no recorded response is replayed in CI.
  - What recordings alone would test is small: the SDK's own decoding of real answers, which is AWS's code, and real quirks, which the spike already pins as made-up test cases with a dated note.
  - Their cost would be a tool to rewrite them, stale files, a weekly pull request and sandbox data in a public repository. Measured on December 12, 2026 on the spike's 5,598 saved sandbox records, counting only: 179 values hold an email address, in IAM user names, ARNs and policy text, and no access key ID and no signed URL was found. AWS says of account IDs that "they are not considered secret, sensitive, or confidential information" ([AWS](https://docs.aws.amazon.com/accounts/latest/reference/manage-acct-identifiers.html); read second-hand on December 12, 2026).
  - Accepted cost: a break that only real answers show is found when the live sandbox scan is next run. A break in how a resource is read shows only for a type that the account then has a resource of.
  - Each quirk a live scan finds becomes a made-up test case.
- Measured on December 27, 2026 on a development machine, three runs: the live sandbox scan of every service of the plugin in one Region takes 150 to 156 seconds, of which 45 are waits for IAM. Not measured: how long it takes as a job.

### Part 8: what the Azure and Google Cloud plugins share

Nothing is shared between providers until a second provider shows what is common. The one exception is the `plugin` module, which also holds the derived ID's encoder. This part proposes no shared code. It lists what is likely to be common, and what in the AWS plugin keeps sharing possible. The table is a guess: no second plugin exists.

| Likely common | Likely the provider's own |
| --- | --- |
| The engine's loop: paging, the items path, bindings, the unread list, the complete claim, the tree that becomes `Properties`, an edge for every whole ResourceId | The ResourceId rules, the sorting of error codes, the table of known accounts |
| The hint files: their format, the closed set of kinds as a mechanism, the test that every hint is needed | The kinds themselves and every entry |
| The generator's frame: the lock file and its check, the report, the regeneration check | The reader of the provider's API definitions and every generation rule |
| The test harness: tests on made-up data, and the live sandbox scan | The sandbox and its fixtures |

- **What keeps sharing possible.** The engine imports no SDK (part 1), and the interface between stubs and engine names nothing of AWS (part 3). A plan keeps its AWS-only parts in named places: the ResourceId rule, the scope and the call Region.
- **Where shared code would live is not decided.** It waits until a second provider exists. The choices then: a second module in the core's repository beside `plugin`; a repository of its own; or no sharing, each plugin keeping its copy.
- **What the two providers publish.** Read second-hand on December 12, 2026.
  - Azure Resource Manager has one call that gets all the resources in a subscription. Its page does not say whether an item carries the full properties of its type ([Microsoft](https://learn.microsoft.com/en-us/rest/api/resources/resources/list)).
  - An Azure resource ID holds the subscription, the resource group, the provider's namespace, the type and the name. A child's ID adds its own type and name after its parent's ([Microsoft](https://learn.microsoft.com/en-us/azure/azure-resource-manager/templates/template-functions-resource#resourceid)).
  - Microsoft keeps Azure's REST API specifications in one public repository, which calls itself their canonical source ([GitHub](https://github.com/Azure/azure-rest-api-specs)).
  - Google publishes a Discovery document for each API, "a machine-readable description of a particular API" ([Google](https://developers.google.com/discovery/v1/getting_started)).

  Inferred: both providers publish what a generator would read. Not known until one is tried: how many rules and hints each generator needs, and so how much of the left column is really common.
- **Each provider's plugin sets its own scan rules.** The rule that a scan calls each service's own API is for AWS only. So an Azure plugin may scan from Azure's one call for all resources, if that call returns what a scan needs. That is decided when the plugin starts.
- **The derived ID.** Its grammar is to be tested on a provider other than AWS. It is listed under Open questions.

## Binary size

Installed size is the core plus only the plugins the user installs. The core links no cloud SDK, and each plugin should pay only for the SDK operations it calls. This section lists the levers that keep the binaries small, with the cost or check of each.

| Lever | Effect | Cost or check |
| --- | --- | --- |
| Core without SDKs | Core size stays flat as providers and services are added | A wire protocol to maintain |
| Plugins on demand | Disk holds only the providers the user scans | An install step with checksum verification |
| Linker pruning kept alive | Unused exported methods are dropped, so a plugin keeps the SDK operations it calls and not the rest of each client | No `text/template` or `html/template` in any binary's own code, and nothing else that makes the linker keep unused methods. CI runs `whydeadcode` on each one. Not built: that check |
| cobra 1.9 or later, default help | The core stays prunable | Never call `SetUsageTemplate`, `SetHelpTemplate` or `SetVersionTemplate` |
| `grpcnotrace` build tag | Keeps pruning alive in any plugin whose SDK uses gRPC | gRPC's trace pages are unavailable |
| `-ldflags "-s -w"` and `-trimpath` | Drops the symbol table and debug data | Debuggers lose symbols; panics still print stack traces |
| Size budget in CI | A change that pushes a binary past its budget fails the build | Budget is a measured size plus 10%, raised only on purpose |

- **Why pruning is the main lever.** Go's linker disables most dead-code elimination once it finds a reachable call to `reflect.Value.MethodByName` or `reflect.Value.Method` ([whydeadcode](https://github.com/aarzilli/whydeadcode)). Template execution reaches one. cobra changed its defaults for that reason in v1.9.0; its author measured about 10% in realistic programs and 38% in an extreme case ([cobra #1956](https://github.com/spf13/cobra/pull/1956)).
- **gRPC.** `golang.org/x/net/trace` is gRPC's only path to `MethodByName`, and the `grpcnotrace` tag removes it. Protobuf has supported pruning since v1.32.0 with Go 1.22 ([grpc-go #6954](https://github.com/grpc/grpc-go/pull/6954)).
- **gRPC, measured.** On December 2, 2026, linking grpc-go v1.80.0 added 5.7 MB to a stripped binary that already had an HTTPS client, and 3.5 MB under `grpcnotrace`. That is why a gRPC transport would sit behind a build tag; see Transports.
- **The effect on a plugin.** Measured on December 26, 2026 with the six services and quotas: `disco-aws` is 25,821,344 bytes, and 33,235,104 with a package added that uses `text/template`, which switches pruning off. That is 29% more. A provider plugin links very large generated clients and calls a fraction of their operations.
- **Depth costs size.** Depth means collecting a service through its own list and describe calls. Every list and describe operation a depth collector uses stays linked, and generated collectors call every permitted read operation. Inferred: this is the main size risk. If the AWS plugin outgrows its budget, split it into a base plugin and optional depth packs; the host can merge catalogs from several executables for one service provider.
- **Accepted costs.**
  - Not measured: the pure-Go SQLite driver is probably larger than the C library behind cgo.
  - The size budget of `disco-aws` is 28,398,972 bytes: 25,817,248, measured on December 26, 2026 with the six services and quotas for linux/amd64, plus 10%. `make size` in its repository checks it, as part of `make check`.
  - What a scanner would cost, measured with Betterleaks v1.10.1 on December 23, 2026 with Go 1.27.5 for linux/amd64, `CGO_ENABLED=0`, `-trimpath` and `-ldflags "-s -w"`: `cmd/disco` is 9,130,144 bytes without it, built in a Git repository, whose commit Go writes into the file. With it, it was 23,883,936 bytes, and linked 59 modules in place of 13, the core's own among them.
  - Pruning is on in the core without it. Measured the same day with `go tool nm`: `cmd/disco` holds no `reflect.Value.Method` and no `reflect.Value.MethodByName`. A command with Betterleaks linked held both on December 21, 2026, because its `report` package imports `text/template`. So a scanner that switches pruning off costs more than its own size, and that counts when one is chosen.
  - The core's size budget is 14,255,894 bytes: 12,959,904 bytes, measured on December 27, 2026 with `make size` once the core could download a plugin, plus 10%. The core was 10,084,512 bytes the same day without the download. `make size` builds `cmd/disco` with those flags, prints its size and fails over the budget. Built, and not decided: it builds for linux/amd64 on every machine, and `make check` runs it too, not CI alone. A scanner such as Betterleaks does not fit in it, so linking one means raising the budget on purpose. A limit: an executable for another system has another size, and is not checked.
- **Not used.** Executable packers such as UPX. They trade disk for start-up time. Not verified: they also cause antivirus false positives.

## Data model

One SQLite file holds identity rows, versions with scan-bounded validity and a change log, behind a `Store` interface that another database system can implement later. Current state is a view over the versions, so "now" and "as of scan 41" are the same query with a different bound.

Column names follow FOCUS, a billing specification: where it defines a term, the schema uses its column ID. A Sub Account is an AWS member account, an Azure subscription or a Google Cloud project.

| Table | Holds |
| --- | --- |
| `ServiceProvider` | one row per installed provider: `ServiceProviderName`, `ServiceProviderKey` |
| `ServiceProviderPartition` | AWS partitions and Azure clouds: `PartitionId` |
| `BillingAccount` | `BillingAccountId`, `BillingAccountName`, `BillingAccountType` |
| `SubAccount` | `SubAccountId`, `SubAccountName`, `SubAccountType`, its `BillingAccountId` and `PartitionId` |
| `Region` | `RegionId`, `RegionName`, `PartitionId`; zones in `RegionAvailabilityZone` |
| `Service` | `ServiceName`, `ServiceCategory`, `ServiceSubcategory` |
| `ResourceTypeMap` | `ResourceType` mapped to `ServiceName`, `ApiService` and its authoritative `CollectorId` |
| `Resource` | identity: one row per resource incarnation ever seen, and one per quota, with the type `Quota` |
| `ResourceVersion` | name, zone, tags, properties, unread calls and hash, valid from one scan to another |
| `Relationship` | one row per edge of a resource version: type, property path and target ResourceId |
| `Scan` | identity used, options, core and plugin versions, the SHA-256 of the redaction rules, `ScanStart`, `ScanEnd` |
| `ScanUnit` | collector, Sub Account, Region, outcome, attempts, record count, unread count, error, start and end times |
| `Change` | one row per detected change |
| `BilledResource` | ResourceIds seen in an imported FOCUS export, with `ServiceName`, `SubAccountId` and the billing period; no cost columns |
| CollectorSchema | each collector version's fields, volatile paths, secret paths, ordered lists and reference rules, keyed by fingerprint |
| ScanLock | the Sub Accounts a running scan holds, with a heartbeat |

```sql
CREATE TABLE Resource (
  ResourceKey         INTEGER PRIMARY KEY,
  ServiceProviderName TEXT NOT NULL,
  HostProviderName    TEXT,
  SubAccountId        TEXT NOT NULL,
  RegionId            TEXT,               -- null for global resources
  ServiceName         TEXT NOT NULL,      -- API model title until a FOCUS import supplies the billing name
  ResourceType        TEXT NOT NULL,      -- API-native type name
  ResourceId          TEXT NOT NULL,
  ParentResourceId    TEXT,               -- set when the collector lists the resource under a parent
  UniqueId            TEXT,               -- the provider's own immutable ID, when it issues one
  ManagedBy           TEXT,               -- null for the account's own; ServiceProvider | OtherAccount
  OwnerAccountId      TEXT,               -- the owning account, only when it is another account's 12-digit ID
  OwnerAccountName    TEXT,               -- the list's name for that account; a scanned account's SubAccountName is shown in its place
  KeepIfReferenced    INTEGER NOT NULL,   -- 1 where the row stays only while another resource refers to it
  CreatedTime         TEXT,               -- creation time as the provider reports it
  PreviousResourceKey INTEGER REFERENCES Resource,  -- the row this one was renamed from
  FirstSeenScanId     INTEGER NOT NULL REFERENCES Scan,
  LastSeenScanId      INTEGER NOT NULL REFERENCES Scan,
  DeletedScanId       INTEGER REFERENCES Scan     -- null while it exists
) STRICT;

-- At most one live row per ResourceId; a replacement closes the old row.
CREATE UNIQUE INDEX Resource_Live
  ON Resource (ServiceProviderName, ResourceId)
  WHERE DeletedScanId IS NULL;

CREATE TABLE ResourceVersion (
  ResourceKey        INTEGER NOT NULL REFERENCES Resource,
  VersionNumber      INTEGER NOT NULL,
  ResourceName       TEXT,
  AvailabilityZone   TEXT,
  Tags               TEXT,               -- JSON object
  Properties         TEXT NOT NULL,      -- canonical JSON, as the scan's redactor left it
  Unread             TEXT,               -- JSON list of the calls that could not read it; null when none
  ContentHash        BLOB NOT NULL,      -- over the document as stored, and its edges
  CollectorSchemaKey INTEGER NOT NULL REFERENCES CollectorSchema,
  ValidFromScanId    INTEGER NOT NULL REFERENCES Scan,
  ValidToScanId      INTEGER REFERENCES Scan,      -- null = current
  PRIMARY KEY (ResourceKey, VersionNumber)
) STRICT;

-- An edge belongs to one version of its source and is never updated.
CREATE TABLE Relationship (
  ResourceKey      INTEGER NOT NULL,
  VersionNumber    INTEGER NOT NULL,
  RelationshipType TEXT NOT NULL,      -- References only, for now
  PropertyPath     TEXT NOT NULL,      -- the property that holds the reference
  TargetResourceId TEXT NOT NULL,      -- as the plugin sent it: a ResourceId, or a unique ID alone; resolved as of a scan
  PRIMARY KEY (ResourceKey, VersionNumber, PropertyPath, TargetResourceId),
  FOREIGN KEY (ResourceKey, VersionNumber) REFERENCES ResourceVersion
) STRICT;

CREATE INDEX Relationship_Target ON Relationship (TargetResourceId);

CREATE TABLE Change (
  ChangeId          INTEGER PRIMARY KEY,
  ScanId            INTEGER NOT NULL REFERENCES Scan,
  ChangePeriodStart TEXT,           -- when the earlier state was last seen; null for Discovered
  ChangePeriodEnd   TEXT NOT NULL,  -- when the new state was found
  ChangeType        TEXT NOT NULL,  -- Discovered | Created | Modified | Deleted | Replaced | Renamed | Moved | Rebaselined
  ResourceKey       INTEGER REFERENCES Resource,
  ResourceId        TEXT,
  PreviousResourceId TEXT,          -- the ResourceId before a Renamed or Moved change; null otherwise
  Diff              TEXT            -- JSON: a list of {Path, Before, After} entries; set for Modified
) STRICT;
```

**Storage and backends**

- **Storage interface.** The engine and the app call a `Store` interface in domain terms: begin a scan, stage a unit's records, complete a unit, query. SQL exists only inside `store/sqlite`. The change rules are pure Go in `internal/change`, with no SQL and no scheduling. The engine calls them when a unit finishes, over batched reads from the store, and hands the changes to the store, which writes them in the unit's one transaction. A second backend therefore reimplements persistence and not the change rules.
- **Conformance suite.** The golden change tests run against the interface, as well as against `internal/change` alone. Any backend must pass them unchanged.
- **A second DBMS later.** A PostgreSQL store would sit behind a build tag, which keeps it out of the default binary. Expect two costs: JSON queries and migrations are written per backend, and PostgreSQL folds unquoted identifiers to lower case, so the Pascal-case column IDs survive only if quoted. No ORM either way, because hand-written SQL keeps the dependency graph small.
- **Driver.** `modernc.org/sqlite` is pure Go with no cgo and registers as `sqlite` with `database/sql` ([pkg.go.dev](https://pkg.go.dev/modernc.org/sqlite)). A cross-build needs no C compiler (inferred). Not checked: that the driver supports the three later platforms in the Platforms decision. Not checked: the driver's default sync level on Linux, and its issue tracker. `go.mod` pins v1.64.0. Candidate (not confirmed): the choice of that version. Measured on December 15, 2026 with `sqlite_version()` (`poc/store-host-probes/step1/tempfile` in the handoff folder, a throwaway Go program): it bundles SQLite 3.54.1.
- **Migrations.** Embedded SQL files keyed on `PRAGMA user_version`, forward only. Only `db migrate` runs them. Other commands refuse an older file and say so. An older core refuses a newer file. A change to `user_version` must roll back with its transaction: the next bullet has the measurement, on an older driver version. Measured again on December 15, 2026 on the pinned v1.64.0 (`poc/store-host-probes/step1/driver` in the handoff folder, a throwaway Go program): it rolled back.
- **How `db migrate` runs.** It uses two connections of its own, outside the pools, with foreign-key enforcement off. In order: the first takes SQLite's write lock, which shuts out every other writer; it stops with a message if a scan lock with a fresh heartbeat exists; the second makes the safe copy; every pending file runs in the first connection's one transaction; `PRAGMA foreign_key_check` runs, and a row it reports rolls everything back; then the commit. The file ends either fully migrated or untouched. The cost is one long transaction, in which the write-ahead log grows with the whole migration. Not measured: that size.
  - Measured on December 13, 2026 on `modernc.org/sqlite` v1.56.0, which bundles SQLite 3.53.3: that order ran to its commit, with a table rebuilt by create, copy, drop and rename while a child row pointed to it. A second writer was refused while the lock was held. `VACUUM INTO` failed inside the migrating connection's own transaction, and from the second connection it gave a copy without the uncommitted rows. A change to `user_version` rolled back with its transaction.
  - Why enforcement is off. Measured the same day on that driver: with enforcement on and under `PRAGMA defer_foreign_keys`, the same rebuild failed at its commit with `SQLITE_CONSTRAINT_FOREIGNKEY`, although `foreign_key_check` reported no row. Measured with Python's SQLite 3.46.1: without that pragma the `DROP TABLE` itself failed with the same code. `DROP TABLE` "performs an implicit DELETE", which "may invoke foreign key actions or constraint violations" ([SQLite](https://www.sqlite.org/foreignkeys.html)). From memory: SQLite changes few things about a column in place, so most column changes need such a rebuild.
  - The copy's mode. Inferred from Sensitivity, below: the copy describes the same estate, so it needs mode 0600 from the moment it exists. Measured with Python's SQLite 3.46.1 under umask 002: `VACUUM INTO` gave the copy of a mode-0600 file the mode 0644, and it kept mode 0600 on an empty file that was made first. Not decided: whether the copy is made with `VACUUM INTO` or with SQLite's backup API.
  - What the scan-lock check is for, and its limits. Inferred, not tested: a scan that an older core started before the migration would otherwise write into the new schema after it. Not covered: a command that holds no scan lock, such as `db prune` or `db redact`, and a process that read the schema version before the migration and writes after it. Open questions lists this.

**What the store leaves open.** Candidate (not confirmed), each point built in `internal/store`, or in `internal/focus` where it says so, and listed under Open questions. The Go names, signatures and errors that the points name, and the layout of the tests, say what is built and are no candidates. Decided, and no candidate, though a point below says it again: that the caller of a store makes the stored form and no store does, as the check of build step 1 has it; and that no oldest SQLite is promised to read the file. The probes named here are in `poc/store-host-probes/step1/` of the handoff folder. They are throwaway Go programs, run on December 15, 2026 on `modernc.org/sqlite` v1.64.0, except `oldsqlite`, which is the steps typed into the `sqlite3` shell of SQLite 3.46.1 that day.

- **The interface so far.** `store.Store` begins a scan, opens the staging of a unit, and reads back: the row of a scan, the rows of all scans, the changes of a scan, their count by type, the outcome rows of a scan, the scans with a unit that did not read all, the resource that exists under a ResourceId, the rows of `CurrentResource` and of `ChangeLog` that a filter lets through, and of one resource the rows that have or had its ID, those that renames join with them, its state as of a scan, its relationships and its history. A staging takes records one by one and ends with `Complete` or `Discard`. `Complete` takes how the unit ended and the change rules, `change.Apply`, and runs them inside the unit's one transaction. So the engine calls the rules by handing them to the store, and a store holds no rule but the row replacement of rule 9. An end that fails stores nothing of the unit. The errors are typed: `ErrNotDisco`, `ErrOlderFile` and `ErrNewerFile` for a file that is refused, `ErrEnded`, `ErrNoResourceId` and `ErrOtherSubAccount` for a staging, `ErrBusy` for a write or an `Open` that another process kept from going on by a lock, `*LockedError`, `ErrSuperseded` and `ErrNoLock` for the scan locks, `ErrNoScan` and `ErrScanState` for the scan row, `*DamagedError` for a check that found damage, and `ErrClosed` after `Close`.
- **The scan row.** `Scan` holds what a scan began with: its service provider, the `PrincipalId` it runs under, the plugin's version and the SHA-256 of its executable, the SHA-256 of the redaction rules, its options and its start. That SHA-256 is empty for a scan that redacted nothing, which is every scan until redaction is built. Not built: the rest of the identity that the contract says is stored with the scan, its `SubAccountId` and its `Attributes`. It also holds a state, a heartbeat and an end. `store.Store` has three calls for it.
  - `BeginScan` takes those facts and records a scan that runs, `Running`, whose first heartbeat is its start. The options are text that the command writes; the store keeps it and does not read it.
  - `Lock` and `Heartbeat` set the heartbeat of the scan's row with that of its locks, and the row then says that the scan runs and has no end, whatever it said before. A `Heartbeat` that finds no lock changes nothing.
  - `EndScan` records the end, as `Ended` for a scan that ran to its end or as `Interrupted`, whatever the row said before: the last call counts. A scan cannot end as `Running` or in a state the store does not know: `EndScan` gives `store.ErrScanState`.
  - A scan whose process died is one that says it runs and whose heartbeat is stale, by the rule of a scan lock: more than `store.StaleAfter` old, to the second. `BeginScan` marks each such scan `Interrupted` before it does its own work, with its last heartbeat as its end. It is "the next command" of Scans that were cut short, under Operations. A call that only reads marks nothing, because it has no write to do it in, so `ReadScan` and `Scans` give such a scan as `Running` with its stale heartbeat. A command that shows a scan shows it as `BeginScan` would mark it, `Interrupted` and with its last heartbeat as its end, and leaves the row as it is (`Scan.AsOf`). So it also works while another process writes.
  - `ReadScan` gives the row, and `store.ErrNoScan` is the error of `EndScan` for a scan the store does not hold.
  - Not built: the core's version, which the table under Tables lists for `Scan`.
- **The check.** `Store.Check` is what `db check` under Operations runs: SQLite's `integrity_check` and its `foreign_key_check`, both, on a connection of the read pool. It gives a `*store.DamagedError` when either reports a problem. Its findings are what `integrity_check` gave, in SQLite's words, and for each pair of tables how many references from the one to the other name no row. A check that SQLite stops because the file is malformed, or is no database any more, has found damage too: the lines it gave until then count, and so does the text of that error. That text names tables, indexes, pages, row numbers and functions of SQLite. So it is text for the log, and the command writes a message of its own, with the way out. Read on December 15, 2026 in the message formats of the SQLite that driver v1.64.0 bundles, and not measured on a damaged file with resources in it: the lines hold names and types, and nothing of a resource. A check that could not run for another reason gives the error of that, which is no `*store.DamagedError`: a caller that gave up, or a schema whose references SQLite cannot check. Not covered: damage that `Open` meets first, such as a file cut short, is refused there with an error that is no `*store.DamagedError`, so the check never sees that file. Not built: the command `db check` and its message, and `db backup`, which would make a copy to restore.
- **Not built.** `db migrate`, `db prune`, and the tables of providers, accounts, Regions and services.
- **The conformance suite.** It plays the golden scenarios of the change rules through a store. It stores the output of each of the 16 golden vectors of the stored form that have one, and reads the same text back. A later scan empties each of those resources, so that its diff holds the vector's values, and the store must give each entry back byte for byte. A store does not make the stored form: `store.Record` says that its properties arrive in canonical form, and the SQLite store keeps the text it is handed and checks nothing. So the inputs of the vectors, among them `-0` and those the canonical form refuses, are tested in `internal/canon` alone. Not built: the code that puts a plugin's record in stored form before it is staged, which is the engine's; the suite's own ledger stages the properties of a scenario as its file has them. It runs the generated diff test: 300 generated resources are sent in one scan and again in the next, most of them changed. Each diff the store gives back, applied to the hash form of the old document, must give the hash form of the new one, and a resource that did not change must log nothing. The test hands a store the generated properties as Go's `json.Marshal` writes them. The same test runs against `internal/change` with the inventory in memory. The vectors, the generator and the code that applies a diff are in `internal/canon/canontest`, which the tests of `internal/canon` use too. It adds tests of what the rules cannot see: change periods, a unit that is all there or absent, outcome rows, two service providers with the same ResourceIds, two collectors in one scope, units in flight at the same time, a caller that gives up, and what the store reads back. It is in `internal/store/storetest`, so that `internal/store` itself imports no test package.
- **Where a unit's records wait.** In a temporary table of the write connection, keyed by unit and ResourceId, until the unit ends. Memory then stays flat however many records a unit sends, nothing of an unfinished unit is in the database file, and the table is gone with the process, so a killed scan leaves no staged record. Measured (probe `driver`): a write to a temporary table went through on one connection while another held the file's write lock. Measured (probe `tempfile`, with `TMPDIR` not set): SQLite kept the table in a file in `/var/tmp` that had mode 0600 and whose name was already removed, and 20,000 rows of 2,000 bytes took 93 MB there. The records in that file are as sensitive as the database. Decided: they go into the database's folder. Candidate (not confirmed): how, which is that the core sets `SQLITE_TMPDIR` to that folder before the process opens its first database, and leaves the variable alone where the user has set it. A test reads the open files of a scan that runs, in `/proc`.
- **How the writer goroutine is used.** Every use of the write connection is a job for the writer goroutine: staging one record is a job, and the end of a unit is a job. So no record of one unit is staged inside the transaction of another, which would lose it when that transaction rolls back. The costs: one hand-over between goroutines for each record, and a wait. The writer goroutine runs one job at a time, so while one unit ends, no other unit can stage a record. That lasts as long as the end of the unit, which One unit, measured gives below, and as long as the wait for the write lock before it, which is the busy wait at most.
- **One unit, measured.** Probe `walsize`, on the code of this step, run twice with the same sizes: a unit of 100,000 records with one small property each was staged in 1.8 seconds and ended in 3.9 seconds, and left a write-ahead log of 32.8 MB beside a database of 32.6 MB. A unit of 1,201 such records left a log of 0.5 MB. Inferred from the 39 microseconds per record: a unit of a million such records holds the write lock for about 39 seconds, which is longer than the proposed busy wait of 30 seconds.
- **A caller that gives up.** The unit's transaction is begun without the caller's context, and the statements inside it get that context. Read in the source of Go 1.27.5 (`Tx.awaitDone` in `database/sql`): a transaction that has a context is rolled back from another goroutine when the context ends, and the statement that follows on the connection could run before that rollback. No test catches that race. `TestAWriteWhoseCallerGivesUpInsideIt` catches a transaction that is begun with the caller's context by what follows from it with no race: the caller gives up inside the transaction, after its last statement, and the store still commits what the transaction wrote. Read in the source of Go 1.27.5 (`Tx.Commit` in `database/sql`): a transaction whose context has ended is not committed, and the error is that of the context, or `sql.ErrTxDone` where the rollback from the other goroutine came first. Measured on December 20, 2026: with the caller's context given to the begin, the test failed in each of 20 runs.
- **A close beside a write.** `Close` returns when the write that is running has ended, also a write that waits for a busy database, and that write ends as it would have with no `Close` (`TestCloseWaitsForAWriteThatWaits`). Inferred from the code, not measured: beside a write that waits, `Close` can take the 30 seconds of that wait and then the time of the write itself, and less where the write's caller gives up.
- **A busy database.** A write that finds SQLite's write lock taken tries again until 30 seconds have passed, and then fails with `store.ErrBusy`, and nothing of it is stored (`TestABusyDatabase`). Each try waits 100 milliseconds inside SQLite, which is the busy wait of the write connection, and between two tries the store sees whether the caller has given up (`TestACallerEndsTheWaitForABusyDatabase`). Why the store counts the 30 seconds itself: measured with probe `busywait`, a begin that has the caller's context ends its wait inside SQLite when the context ends, but the store begins without that context, for the reason above, and so the context cannot end a long wait inside SQLite. The store reads SQLite's code, `SQLITE_BUSY` with any extension, and never the error's text. Not built: what the engine does with that error, which the design decides: the unit ends `Failed` and is tried again once. A begin that fails for another reason is not tried again (`TestOnlyABusyDatabaseIsWaitedFor`). `Open` gives the same error for a file with no schema that another process keeps locked (`TestOpenBesideAWriter`), also where that process only reads, and where it has locked the file against readers: the error says that the database was kept locked, not that it was written to. `TestAWriteWaitsForABusyDatabase` frees the lock when the store asks its caller's context for an error, which the store does after a try that was refused. Its limit: a store that learned another way whether its caller has given up would fail the test though it waits. A begin gives the plain code `SQLITE_BUSY`. Measured on December 20, 2026 on `modernc.org/sqlite` v1.64.0, by `TestABusyCodeWithAnExtension`: a write in a transaction that read the file before another connection wrote to it gives the code 517, `SQLITE_BUSY_SNAPSHOT`, and the store's tries take it as busy. The test's limit: it meets that one extension, so a store that took only the plain code and 517 as busy would pass it. Not measured: whether any call of the store meets a code with an extension.
- **Scan locks.** The table `ScanLock` has one row per Sub Account that a scan holds: `ServiceProviderName` and `SubAccountId`, which are its key, `ScanId` and `Heartbeat`. One Sub Account ID under two service providers is two Sub Accounts. `store.Store` has four calls for them. `Lock`, `Locked` and `Heartbeat` take the time from their caller, so that no test needs a clock.
  - `Lock` takes the locks of a scan in one transaction, all of them or none. Where another scan holds one, it gives a `*store.LockedError`, which names the Sub Account, the scan that holds it and that scan's heartbeat. The command turns that into exit code 4, or waits under `--wait`. `Locked` gives the same error and takes no lock, which is how a scan waits. A `Lock` for a scan that was never begun gives SQLite's own foreign-key error.
  - A scan has one heartbeat: `Heartbeat` sets it on every lock the scan holds, and so does `Lock`, also on the locks it does not name. `Unlock` gives a scan's locks up, and gives no error to a scan that holds none.
  - A heartbeat is stale when it is more than 5 minutes old, `store.StaleAfter`. Not measured. Why not shorter: a heartbeat is a write, so it is a job for the one writer goroutine, and waits behind every job that is ahead of it. Each end of a unit ahead of it can wait up to the 30 seconds of a busy database and then takes its own time. Inferred from probe `walsize`: a unit of a million records holds the write lock for about 39 seconds. So a few large units in flight can hold a heartbeat back for longer than 5 minutes, and a scan that runs would then be taken for dead. Candidate (not confirmed), under What the engine leaves open: a scan sends a heartbeat each minute. Not designed: how a heartbeat gets ahead of the ends of units.
  - A scan that asks for a lock with a stale heartbeat takes it over, and the scan that held it loses every lock it holds, not only that one. A scan that was only slow finds out in two ways. `Heartbeat` gives `store.ErrNoLock` while the scan holds no lock, which is until it takes one again. And each unit it ends for a Sub Account it lost gives `store.ErrNoLock`. Example: a laptop that slept.
  - A scan gets no lock of a Sub Account that a later scan has written a unit of: `Lock` gives `store.ErrSuperseded`, and names that reason before a holder, because waiting for the holder would not help. Why: ScanIds go up with time, and what the store keeps of a resource is ordered by them, so a unit of an earlier scan stored after a later scan's would put older data on top with an older ScanId. This is what keeps a scan that lost its lock from taking it back and then ending a unit that was in flight all the while (`ALockTakenBack` in the conformance suite). A later scan that took the lock and ended no unit shuts nobody out. A unit that ended `Failed` counts like any other: it has an outcome row, and the check does not read what a unit stored. A scan's own units never shut it out, so it takes a lock it gave up again (`ALockTakenAgain`). The index `ScanUnit_SubAccount` serves the lookup, and no test reads its query plan.
  - A unit is stored only while its scan holds the lock of the unit's Sub Account. `Complete` reads the lock inside the unit's transaction and gives `store.ErrNoLock` without it, and nothing of the unit is stored. Why: a scan that lost its lock while a unit was in flight would otherwise write that unit beside the scan that took the lock over. The design's own sentence asks a scan to take the lock. That the store refuses a unit without it is the candidate. So every test that writes a unit takes a lock first.
  - What the lock does not cover: a unit that sends a record with its own Sub Account and a ResourceId that was last seen under another Sub Account moves that row, whoever holds the lock of the other Sub Account. Not designed, but for an item that the other Sub Account owns, whose row stays: rule 2 of "Rules beyond the engine" has the reason. A record whose Sub Account is not its unit's is refused by the store, which Scan locks decides; that it is refused when it is staged, with `store.ErrOtherSubAccount`, is the candidate.
  - Heartbeats are kept to the second, rounded down, like every time in the store. The time of the scan that asks is rounded down too, so no lock is taken over before its heartbeat is 5 minutes old. It can be up to a second later.
  - `ScanLock` has no index on `ScanId`: it holds a row per Sub Account of the scans that run, and each call reads it whole or by its key.
  - Not built: what `db migrate` does with a fresh heartbeat. A lock that is held under the same ScanId is refreshed with no check, so two processes under one ScanId would both write. No command gives a second process the ScanId of a scan: `BeginScan` gives each scan its own.
- **A ResourceId staged twice.** The later record takes the place of the earlier one, and nothing is logged about it. The record count counts both.
- **The order of a unit's records.** The rules get a unit's records in the order of their ResourceIds, byte by byte. What a scan logs then does not depend on the order in which the plugin sent them. The SQLite store reads them, and the resources a unit did not send, 500 at a time.
- **A unit that is not `Complete`.** The store treats the staged records of every unit alike, whatever its outcome: each is added, kept, revised or replaced. Only a `Complete` unit has its missing resources read as gone. Where nothing of a unit may be stored, the engine discards the staging.
- **The change period.** The end is the end of the unit's run. For `Modified`, `Rebaselined`, `Replaced` and `Deleted`, the start is the start of the same unit's run in the scan that last saw the resource. For `Created` it is the start of the unit's run in the last earlier scan in which it was `Complete`, which is when the resource was last seen absent. Where a unit was tried more than once in that scan, the start is that of its first try. Where another unit saw the resource last, or the unit has no outcome row in that scan, the start is the start of that scan. The store keeps neither which try nor which unit saw a resource, and each of these starts is never later than the sighting, so the change is inside the period. The period is then longer than it need be. A `Renamed` or `Moved` change has the start of the last sighting under the old ResourceId, and so has a `Modified` change logged beside it. The start is null for `Discovered` alone. Times are stored in UTC, to the second.
- **What a record that is kept refreshes.** The whole text of `Properties`, which differs from the stored text only in what the content hash leaves out: the volatile members and the order of the lists that are not ordered. Also the columns of the `Resource` row that are not content: Sub Account, Region, type, parent, unique ID, creation time, `ManagedBy` and the owner account's ID and name. A record that is revised refreshes the same columns. So a change in one of those columns alone logs nothing, unless it shows a replacement. `ServiceName` is written with the row and no scan overwrites it, because a FOCUS import replaces it with the billed name.
- **A record with no properties.** It is stored with `{}` as its `Properties`, which is what the stored form writes for a document without properties.
- **Tables and columns.** `Scan` has `ScanId`, `ServiceProviderName`, `PrincipalId`, `PluginVersion`, `PluginSHA256`, `RulesSHA256`, `Options`, `State`, `ScanStart`, `Heartbeat` and `ScanEnd`. `ScanUnit` has one row per unit and scan. A unit that is tried again keeps its row, which counts the attempts and holds the start of the first attempt, and the outcome, the record count, the unread count, the error and the end of the last one. A later scan finds a unit's last complete run by the outcome. Not designed: an attempt after a complete one in the same scan, which the engine never makes; the row would then lose the complete outcome. The indexes `ScanUnit_Unit`, `ScanUnit_Complete`, `Resource_LiveScope`, `Resource_UniqueId` and `Change_ScanResource` serve the reads of the change rules, and `Resource_LiveId` and `Resource_LiveUniqueId` find the target of an edge for `CurrentRelationship`. A `CollectorSchema` row is found by service provider, collector and fingerprint. It holds the fields, the volatile paths, the secret paths, the ordered lists and the reference paths.
- **The four views.** They are in the schema, with the columns of The stable surface in its order (`TestViewColumns`).
  - A column whose table is not built is null in every row: `PartitionId`, `BillingAccountId`, `SubAccountName`, `RegionName`, `ServiceCategory`, `ServiceSubcategory` and `ApiService`. `HostProviderName` is the host that the resource's row names, and else the `ServiceProviderName`, as FOCUS mapping says it is unless the host is another. Nothing writes a host yet, so a test sets one by hand. `OwnerAccountName` is the list's name: with no table of Sub Accounts, the name of a scanned account cannot take its place.
  - `CollectorId` in `CurrentResource` is the collector that sent the current version, read from the version's collector schema. The table `ResourceTypeMap`, which would name the collector that vouches for the type, is not built.
  - `FirstSeenTime` and `LastSeenTime` are the starts of the scans that `FirstSeenScanId` and `LastSeenScanId` name.
  - A resource that exists is one with a current version. The row of a resource that went has none, because its last version ends in the scan that closes the row.
  - In `CurrentRelationship` a target is the resource that exists under the target's ResourceId, of whichever service provider, or else the one with that unique ID, as "Edges to a unique ID" has it. A ResourceId is unique only inside one service provider, so two providers can each have a resource under it. The view then takes the one of the edge's own provider, and else the provider whose name sorts first, so that an edge stays one row. The view makes these lookups apart. Measured on December 15, 2026 with the `sqlite3` shell of SQLite 3.46.1 (probe `oldsqlite`): that version refuses a view whose subquery names a column of the outer query in its `ORDER BY`, with "no such column", and it reads all four views as they are now. The driver's SQLite 3.54.1 accepts both forms, so no test of this repository meets that refusal. Decided, and no candidate: no oldest SQLite is promised to read the file. The tests read the views with the pinned driver only, and what 3.46.1 reads is that one measurement. Why: no feature that is built needs an oldest version. One is named when a feature needs it. The second lookup uses a new index, `Resource_LiveId`, on the ResourceId of the resources that exist, and that for a unique ID uses `Resource_LiveUniqueId`; `TestCurrentRelationshipFindsItsTargetsByIndex` reads SQLite's query plan and fails where a lookup searches no index. The lookups ask for a row that is not closed, where the rest of the view asks for a current version: the two agree because the store closes a row and its last version together. The same lookup would cost no index if the columns of `Resource_Live` were in the other order, which the table definitions above do not have.
  - Candidate (not confirmed), this point and the next: a quota is a row of `Resource` with the type `Quota`, and its limit, usage, unit and service are the properties of its version. So the change rules, the scan locks and the end of a unit serve both, and no second pair of tables has to be kept in step. `CurrentResource` leaves the quotas out and `CurrentQuota` shows only them. In `ChangeLog` a quota has no `ResourceType` and no `ResourceId`, its name stands in `ResourceName`, and the paths of its `Diff` start at the quota, as `QuotaLimit`.
  - The only change that is logged of a quota is `Modified`. A quota comes or goes when the provider changes its list or when a plugin covers one more service, and neither is a change in the account. Six services have about 2,000 quotas in each Region, so their changes would bury those of the resources.
  - `ResourceName` in `ChangeLog` is the name of the resource's last version that began in the change's scan or before it. So a `Deleted` row keeps the resource's last name, and an older `Modified` row does not take the name of a later scan. Known limit: `Change` does not say which version a change made. Where one scan gives a resource two versions, as when a unit is tried again and the resource changed between the tries, the rows of both changes show the later name.
  - `SubAccountId`, `RegionId`, `ServiceName` and `ResourceType` in `ChangeLog` are those of the resource row the change was logged for.
  - The schema version stays 1, because no release exists.
- **The synonym test.** `focus.Synonym` in `internal/focus` knows the seven names of FOCUS mapping and gives the FOCUS column ID to use for each: `SubAccountId` for `AccountId`, `SubscriptionId` and `ProjectId`, `ServiceProviderName` for `ProviderName`, `RegionId` for `Location`, `AvailabilityZone` for `Zone` and `Tags` for `Labels`. It does not compare letter case, because SQLite does not in a column name. `TestNoColumnIsASynonym` in `internal/focus` opens a new SQLite database, reads every column of every table and view in the file, and fails on one of those names. The temporary table of staged records is in no file, so `TestNoStagedColumnIsASynonym` in the SQLite store reads its columns. Neither reads Go field names or JSON output. Of the FOCUS 1.4 column IDs the package holds those five, as constants, and no other, because nothing reads another yet.
- **Stores that open one new file together.** Each of them opens: one writes the schema, and the others wait for it. Two measures make that so. The file is examined inside one read transaction, so the three things read are of one state of the file. And each step of `Open` that a lock can stop runs in the same kind of tries as a write is begun, with a pause that fills the 100 milliseconds of a try: examining the file, opening the write connection, and beginning to write the schema. Each wait is counted by itself and they add up: an `Open` of a new file can wait 30 seconds at each of the three. Measured on December 15, 2026 with probe `newfile`, before these measures: of 720 calls of `Open`, 12 at a time on one new file, between 8 and 15 failed. Some read a file as not disco's own, or as older, because another store wrote the schema between two of the reads. The others got SQLite's own `SQLITE_BUSY` as the write connection opened, where it puts the file into the write-ahead mode while another connection has the file locked. SQLite answers sooner there than the connection's busy wait. Measured the same day: without the tries, `Open` in the case `FirstJournalMode` of `TestOpenBesideAWriter` failed after 3.0 to 3.2 milliseconds under the race detector and after 0.39 to 0.41 without it, in five runs each, with a busy wait of 100. Not read in SQLite's source: why. That test has four cases of a file that stays locked, one for each step and one of a process that only reads, and `Open` gives `store.ErrBusy` in each. `TestAStoreOpensWhileAnotherWritesTheSchema` opens a second store at each place in turn where the first one's `Open` asks whether its caller has given up, on a file that does not exist yet and on an empty one in the write-ahead mode. `TestALockedFileIsTriedAtIntervals` covers the pause. It counts how often the store asks whether its caller has given up, in one second on a locked file: measured under the race detector, 69 times with the pause and 1,859 without it, and the test allows 200. Its limit: on a machine slow enough to try fewer than about 30 times in a second without the pause, it would pass without one.
- **How a file is recognised.** SQLite's `application_id` is `0x64697363`, the text "disc", and `user_version` is 1. Every file is examined first, on a connection that SQLite opens read-only (`mode=ro`). An empty file gets the schema from `Open`, and `OpenExisting`, for a command that reads, gives `store.ErrNothingThere` for one. Empty is a file of no bytes, and also a SQLite file with no table, no `application_id` and no `user_version` (`TestOpenAFileWithNoTables`). Inferred: an `Open` that is killed before it writes the schema leaves such a file, because the write connection sets the journal mode first, and that alone gives a new file its header. A file that SQLite itself refuses, such as a text file, gives `ErrNotDisco` as another program's database does. `TestOpenRefuses` in `internal/store/sqlite` shows that a refused file, and a write-ahead log that was beside it, stay as they were, byte for byte. Measured (probe `readonly`): with `query_only` in place of the read-only open, closing the connection folded such a log into the file; and the read-only open of a write-ahead-log database that had been closed left an empty log and a shared-memory file beside it.
- **Opening beside a scan.** Only a file that is empty in that sense is written to when it is opened. A database that has its schema is opened without the write lock, so that a reader opens it while a scan of another process holds that lock (`TestWriteLockAtBegin`).
- **The mode of the file.** A new file is made with mode 0600 before SQLite opens it. `TestOpenKeepsTheFilePrivate` shows that SQLite gives the `-wal` and `-shm` files beside it mode 0600 too.
- **The schema version in a transaction.** `TestASchemaVersionRollsBackWithItsTransaction` holds the pinned driver to the rule under Migrations: a change to `user_version` inside a write transaction of the store is gone when the transaction rolls back, and is there when it commits. The test reads the version on the write connection, and again on a new connection after the store is closed. It was seen to fail with a test hook that always commits and with one that never commits. No other driver version was run.
- **Settings that a test reads back.** `TestSettings` reads them on the write connection, on two connections of the read pool at once, and on a connection as `Open` makes it to examine a file. The write connection has the journal mode `wal`, the sync level `NORMAL`, foreign keys on and a busy wait of 100 milliseconds, which is one try of a write. Each read connection has `query_only` on, foreign keys on and a busy wait of 30 seconds, and a write through the read pool fails with `SQLITE_READONLY`. The connection that examines a file has foreign keys on and the busy wait of one try, 100 milliseconds, and a write on it fails with `SQLITE_READONLY` too. The write pool has a limit of 1 and the read pool of 4. `TestWriteLockAtBegin` shows that a transaction of the write connection holds the write lock before its first statement: a second writer with no busy wait gets `SQLITE_BUSY` at once.
- **Not set.** `checkpoint_fullfsync`, because step 1 builds for Linux only.

**Views and queries**

- **Views are the contract.** `CurrentResource`, `CurrentRelationship`, `CurrentQuota` and `ChangeLog` are documented and keep their columns within a major version, from 1.0 on. Tables may change in any release. JSON output uses the same names and carries the same promise. The stable surface, at the end of this section, lists the columns.
- **CurrentResource** flattens identity, current version, Sub Account, Region and Service into one row whose column names are the FOCUS IDs. `export` writes it, and it joins to FOCUS billing data on `ResourceId`.
- **As-of.** State at scan S is every version with `ValidFromScanId <= S` and `ValidToScanId` null or greater than S. A version's edges share its validity, and each edge resolves to whichever resource holds the target ResourceId, or the unique ID, at S, or to nothing.

**Versions, edges and identity rows**

- **Edges to a unique ID.** An edge holds its target as the plugin sent it: a ResourceId, or the unique ID alone where the provider gives no more. What reads edges resolves the target by one rule: the resource with that ResourceId, that of the source's own service provider first; else the one resource with that unique ID in the source's service provider and Region. It then shows the ResourceId and the type of that resource.
  - Where no resource has the unique ID there, the ID is shown as it is, with no type. So an ID of a resource in another Region, as of a peered VPC, stays short, and so does one of a resource that no scan found.
  - Candidate (not confirmed), and listed under Open questions as part of what the store leaves open: where several resources have the unique ID, it is shown as it is too; the resource with the ResourceId, also one of another service provider, comes before one with the unique ID; a quota is never the target; a resource in no Region is found from one in no Region alone; and the index `Resource_LiveUniqueId`.
  - Nothing is stored again when the target is found later, is renamed or goes. A `Diff` shows the ID as it was sent.
  - Measured on December 31, 2026 in two sandbox Regions: of 107 short IDs in the properties whose names end as the ID of a type does, such as `VpcId`, 105 named exactly one resource of the same Region. The other 2 were the made-up volume ID of a copied snapshot, `vol-ffffffff`. None named several.
- **Edges belong to versions.** A relationship row is written with its source version and never updated. A new edge set means a new version, so the difference between two versions lists edges added and removed beside property changes. Incoming edges are found through the index on `TargetResourceId`. Every edge has the type `References` for now. Types that say more, or that imply a direction, are added later.
- **Parents.** The parent of a resource that its collector lists under a parent is stored in `ParentResourceId`, whether the ResourceId is a derived ID or the provider's own, and the core never parses a ResourceId to find it. Measured on December 12, 2026 in the plans of the generator spike: 9 child types of the six services have a provider ID of their own, 7 from a member and 2 from an ARN format, among them Lambda aliases and versions; the spike records a parent only inside a derived ID, so it records none for these 9. Where a provider's own ID encodes hierarchy that the collector does not list under, as an Azure ARM resource ID does, the plugin emits a relationship for it, and the core does not parse the ID. Like every relationship, it has the type `References` for now.
- **Collector schemas.** Each version points at the schema of the collector that produced it: its fields, volatile paths, secret paths, ordered lists and reference rules. Change rule 8 (Rebaselined), under Scan and change semantics, compares two versions only on the fields both schemas share.
- **Volatile members are refreshed in place.** A resource's volatile members stay out of the hash. Each scan overwrites them in the current version's stored copy, with no new version and no change.
- **Quota usage is content.** A quota whose `QuotaUsage` moved logs `Modified`. The cost is a change on most scans for a quota in active use.
- **A rename writes a new row.** A renamed or moved resource gets a new `Resource` row, linked to the old one by `PreviousResourceKey`. The old row is closed the way a replaced one is, by its `DeletedScanId`. For a rename the change log gets one `Renamed` row and no `Deleted` or `Created` row, and that row keeps reading as one resource through `PreviousResourceId`. Change rule 9, under Scan and change semantics, has the rule.
- **Embedded documents are decoded.** Where the API model or a hint names a member that holds JSON inside a string, such as an IAM or resource policy, the plugin decodes it, so that a diff has paths. A hint is a declarative exception that the plugin's generator reads; Resource identity says when one is used.
- **ID hygiene.** Providers canonicalize ResourceId before emitting. Azure resource IDs are case-insensitive and its APIs disagree on casing, which otherwise shows up as phantom changes.
- **Billed resources.** `import focus` hands the file to the provider's plugin, which reads CSV or gzip CSV, keeps only the identifying columns and returns canonical ResourceIds. A plugin must also accept older column names such as `ProviderName`, because AWS documents its export table as FOCUS 1.2 ([AWS](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-focus-1-2-aws.md)). An import also replaces `ServiceName` with the billed name for the resources it lists.

**Size, concurrency and care of the file**

- **Scale.** The target is about 1 million resources. At a few kilobytes of JSON each, that is a multi-gigabyte file before history. Measured on December 12, 2026 (`measure_saved_runs.py` in the handoff folder) on the 5,598 records saved by the sandbox scans of the generator spike, a throwaway Python prototype in `poc/generator-spike/` of the handoff folder, each as compact JSON of the listed item and the reads, before redaction: the median is 973 bytes, the mean 3,369 and the 99th percentile 103,487. Not measured: an account that is not a sandbox. Superseded versions dominate growth, so `db prune` matters. There is no scan-time target yet: the first real scans set a budget, and a CI benchmark on the fake provider then guards the core's throughput. Query indexes, including one for tag filters, follow the same measurements.
- **Retention.** `db prune` drops superseded versions older than a cut-off, with their edges, and keeps the change log.
- **Concurrency.** WAL mode. Each process has one writer goroutine with a write pool of one connection, and a read pool that is opened with SQLite's `query_only` setting and has a fixed limit. Both pools enforce foreign keys. The TUI can browse while a scan writes. Several scans may write one file when their Sub Accounts differ: SQLite serializes the commits, and each commit is one scan unit. A scan unit is one collector run in one scope: collector, Sub Account, Region. On the write pool, every transaction takes the write lock when it begins. A unit that finds the lock taken waits up to a fixed time, then ends `Failed`, with the reason that the database was busy, and is tried again as Operations says. Candidates (not confirmed): a read pool limit of 4 and a wait of 30 seconds.
- **Scan locks.** A scan takes a lock row for each Sub Account it will write and refreshes a heartbeat. A second scan of a locked Sub Account exits with code 4, or waits under `--wait`. A lock whose heartbeat has stopped is taken over. The store refuses a record whose Sub Account is not its unit's: the store checks the lock of the unit's Sub Account alone when the unit ends, so such a record would be written under a lock that nothing checked. The store refuses it for any caller, and not only for the engine.
- **Sensitivity.** The file describes the whole estate. Create it with mode 0600 and treat it as sensitive: until redaction is built it holds secrets, and with secrets redacted it still maps the estate. disco does not encrypt it: the protection is mode 0600 plus the machine's disk encryption.

### Resource identity

This section says what a `ResourceId` is, how a resource with no provider ID gets one, and how parents, replacements, renames and ownership are recorded. The measurements come from the generator spike, a throwaway Python prototype in `poc/generator-spike/` of the handoff folder. It writes one plan per resource type for six AWS services: IAM, EC2 and VPC, S3, RDS, Lambda and KMS. The write-ups are `docs/research/generator-spike.md` and `docs/research/resource-id-options.md`. Not tested: any provider other than AWS.

A hint is a declarative exception that the plugin's generator reads, used only where no general rule and no published provider metadata gives the fact.

- **One format.** `ResourceId` is one string for every resource. It is the provider's own fully qualified ID where one exists. For AWS that is the ARN the API returns, else the ARN built from the IAM Service Reference format that matches the type. Where no ID exists, it is a derived ID.
- **Derived ID.** A derived ID encodes the parent's ResourceId, the ResourceType and a key, behind a reserved prefix so that it cannot pass for a provider ID. `ParentResourceId` holds the parent, so nothing parses the string to find it. The grammar is `disco:<ResourceType>[;<field>=<value>...]@<ParentResourceId>`. In the type, the field names and the values, the characters `%`, `;`, `=` and `@` are percent-encoded, as `%25`, `%3B`, `%3D` and `%40`. The parent's ResourceId comes last and is copied unchanged: everything after the first `@` of the string is the parent. A key part can be empty, as in a Client VPN authorization rule for all groups. Measured on December 4, 2026: 177 distinct ResourceIds in one sandbox run, none shared between two types, and each derived ID decodes back to its parts. Known cost: a derived ID is not assigned by the provider, which departs from the FOCUS definition of the column ([FOCUS](https://focus.finops.org/docs/specification/v1-4/columns/cost-and-usage/resource-id)).
- **Parts and children.** A type with no ID of its own is a part of its parent. A part is contained when every call its CloudFormation handlers name is one a recorded type already makes. A contained part is not recorded, and its parent's record is not changed to hold it. A part with a call of its own, such as `GetBucketPolicy` for `AWS::S3::BucketPolicy`, is recorded as a child resource with a derived ID. Measured on December 4, 2026: 20 contained parts and 27 child types among 188 plans, and 25 of the 27 child types have run against a real resource.
- **Parent of several types.** A child may name several parent types, because some provider calls attach a thing to a resource of any of several kinds. Each child resource still has exactly one parent resource, and `ParentResourceId` holds it. Only the parent's type varies. The parent types are the planned types of the resources the call acts on, as the IAM Service Reference names them. Such a child is planned only with one resource per parent and an empty key. There are two AWS cases among the 190 types of the six services: `AWS::EC2::TransitGatewayAttachmentNatConfiguration`, under a transit gateway attachment of any of four types, and `AWS::Lambda::ResourcePolicy`, under a function, a runtime or a web function.
- **Child key.** The key is the fields of the type's CloudFormation primary identifier that do not name the parent, with a hint where the API does not return them. It is checked against the inputs of AWS's delete call. An identifier that the delete call takes and the listed item returns joins the key, and is empty where AWS leaves it out.
- **One record per AWS resource.** Two CloudFormation types that are one AWS resource are scanned once and recorded under one ResourceType named after the list call's noun: `AWS::EC2::SecurityGroupRule` and `AWS::EC2::TransitGatewayMulticastGroup`. These two names are not CloudFormation type names.
- **Lambda resource policies.** A Lambda function's resource policy is recorded once, as `AWS::Lambda::ResourcePolicy`. `AWS::Lambda::Permission` is the same policy read through another call, and it is not recorded. A version and an alias each have a policy of their own, and each is recorded as a child of that version or alias. Measured on December 4, 2026: both calls returned equal policy documents and the same `RevisionId`, on one function, on a function with two statements, on a version and on an alias. A run that day under the scan role recorded three policies for one function: the function's, its version's and its alias's.
- **Lambda versions.** Two items of `ListVersionsByFunction` need a rule.
  - The item whose `Version` is `$LATEST.PUBLISHED` is recorded as an `AWS::Lambda::Version`. A function on a capacity provider has one, and AWS calls it "a new version type" and "a published version" ([AWS](https://docs.aws.amazon.com/lambda/latest/dg/lambda-managed-instances-version-publishing.html)). Measured on December 5, 2026 in the sandbox: it has its own ARN, its own scaling configuration and its own resource policy, and it keeps the published configuration when the function changes. So it is neither the function nor version 1 a second time. Known cost: CloudFormation cannot manage it as a version. It has no resource of that type for it, and the type's schema does not allow the dot in the identifier.
  - The item whose `Version` is `$LATEST` is not recorded as a version, because it is the function itself. Measured on December 5, 2026: it equals the function's own listed item in every field but the ARN, AWS refuses provisioned concurrency for it as not a published version, and AWS refuses to attach a policy to it. One hint leaves it out. The hint's kind is `item_is_parent`, and that name may change when the generator is rewritten in Go.
- **Unique ID and creation time.** `UniqueId` is the provider's own immutable ID, where it issues one. It can be a part of the ResourceId, as the ID of a VPC is, and other resources then name the resource by it. `CreatedTime` is the creation time the provider reports. A replacement is decided by the unique ID, and by the creation time only where there is no unique ID. A hint marks a creation time that is not stable. The plugin states per type whether a replacement can be detected, in `Collector.Replacement`: `UniqueId`, `CreatedTime` or `None`. Measured on December 3, 2026: 54 of 167 planned types have a creation time, and about 14 types with a reusable name have neither. Measured on December 4, 2026: asked from us-west-2, a us-east-1 bucket's `CreationDate` moved to the second its first policy was added, so the bucket's creation time is marked not stable.
- **Reused names.** A resource created again under a reused name is a new resource. It is logged as `Replaced`, and each child follows its parent. Measured on December 4, 2026: an IAM role created again was `Replaced` by its unique ID, and an IAM OIDC provider by its creation time. An RDS parameter group created again showed as unchanged, and its plan says beforehand that a replacement of that type cannot be seen.
- **Renamed and Moved.** Change rule 9, under Scan and change semantics, has the rule and its measurements.
- **Ownership.** `ManagedBy` says who owns a recorded resource. It has three values: empty for the account's own, `ServiceProvider` and `OtherAccount`.
  - A list call that returns a public catalogue is restricted by a hint to the account's own resources. The six services have three such calls. Measured on December 4, 2026: the snapshot list returned 0 items in under a second where it had returned 96,324 in 59 seconds.
  - Any other item the account does not own is recorded only when it is in use, meaning something in the account refers to it or it acts in the account. An item that is only a possible value for another resource's property is not recorded.
  - Where no list filter says that an item is in use, an item the account does not own is kept only when a record of another type holds its ResourceId or unique ID as a whole value. Measured at 03:24 UTC on December 7, 2026 in the generator spike: of the 16 AWS-owned prefix lists in us-east-1, the one that a fixture route names was kept and 15 were dropped. In us-west-2, where nothing names one, all 16 were dropped. Measured on December 4, 2026, before the spike applied this rule: all 16 were kept and marked `ServiceProvider`.
  - A recorded item is marked `ServiceProvider`, or `OtherAccount` when another customer's account owns it. The owner tells them apart. A value that is not an account ID means the provider. Another 12-digit account means another customer, unless the community list of known AWS accounts marks that account as AWS's own. A vendor's account from the list stays `OtherAccount`. The AWS source map says what the list holds and how it is used.
  - `OwnerAccountId` holds the owner's ID when it is another 12-digit account, and `OwnerAccountName` holds the list's name for it. Where that account is one disco has scanned, a reader sees its `SubAccountName` instead.
  - A mark or a name that changes for an unchanged resource is updated in place and is not a recorded change.
- **Account-level settings.** A setting with no ARN and no parent is a child of the account, keyed by Region. The account's own ResourceId is its root ARN, arn:aws:iam::\<account>:root.
- **Known gap.** A type whose parent is in a service outside the scan is not collected until that service is in scope.

### The stable surface

The stable surface is the four views and the JSON output. This section lists their columns and says what the names mean. The promise starts at 1.0. From then on the four views and the JSON output keep their names and meanings within a major version. Before 1.0, any 0.x release may change them, and its release notes say how. Tables stay internal throughout. The column lists below are the baseline for 0.x: build step 1 builds them, and they may still move before 1.0.

| View | One row per | Columns |
| --- | --- | --- |
| `CurrentResource` | Resource that exists | `ServiceProviderName`, `HostProviderName`, `PartitionId`, `BillingAccountId`, `SubAccountId`, `SubAccountName`, `RegionId`, `RegionName`, `AvailabilityZone`, `ServiceName`, `ServiceCategory`, `ServiceSubcategory`, `ApiService`, `ResourceType`, `ResourceId`, `ParentResourceId`, `UniqueId`, `ManagedBy`, `OwnerAccountId`, `OwnerAccountName`, `ResourceName`, `Tags`, `Properties`, `Unread`, `CreatedTime`, `VersionNumber`, `CollectorId`, `FirstSeenScanId`, `FirstSeenTime`, `LastSeenScanId`, `LastSeenTime` |
| `CurrentRelationship` | Edge of a current version, so a resource with n edges has n rows | `ServiceProviderName`, `SubAccountId`, `RegionId`, `ResourceId`, `ResourceType`, `RelationshipType`, `PropertyPath`, `TargetResourceId`, `TargetResourceType` |
| `CurrentQuota` | Quota | `ServiceProviderName`, `SubAccountId`, `RegionId`, `ApiService`, `QuotaId`, `QuotaName`, `QuotaLimit`, `QuotaUsage`, `QuotaUnit`, `Adjustable`, `LastSeenScanId`, `LastSeenTime` |
| `ChangeLog` | Change | `ChangeId`, `ScanId`, `ChangePeriodStart`, `ChangePeriodEnd`, `ChangeType`, `EntityType`, `ServiceProviderName`, `SubAccountId`, `RegionId`, `ServiceName`, `ResourceType`, `ResourceId`, `PreviousResourceId`, `ResourceName`, `QuotaId`, `Diff` |

- **Types.** Times are UTC ISO 8601 text. `Tags`, `Properties`, `Unread` and `Diff` are JSON text. An absent value is null.
- **`TargetResourceType`** is null when the target is not in the inventory.
- **The change period.** A change happened between `ChangePeriodStart`, when the earlier state was last seen, and `ChangePeriodEnd`, when the new state was found. Both are unit times: the start of the earlier unit run and the end of the later one. `ChangePeriodStart` is null for `Discovered`.
- **`Diff`** is the entry list described under Canonical form. It is set for `Modified` and null for every other change type. A quota's entries use paths such as `QuotaLimit`.
- **Quota and relationship names.** The quota columns and the matching Go fields are `QuotaLimit`, `QuotaUsage` and `QuotaUnit`, because `Limit` is a reserved word in SQL: SQLite 3.53.1 rejects it unquoted as a column name. The plugin module's relationship field is `RelationshipType`, the column's name.
- **JSON output** uses the same names. `change show --output json` prints one `ChangeLog` row, with `Diff` as an array. Shortened here:

```json
{
  "ChangeId": 4821,
  "ScanId": 37,
  "ChangePeriodStart": "2026-12-01T06:00:04Z",
  "ChangePeriodEnd": "2026-12-02T06:03:51Z",
  "ChangeType": "Modified",
  "EntityType": "Resource",
  "SubAccountId": "123456789012",
  "RegionId": "us-east-1",
  "ResourceType": "AWS::EC2::Instance",
  "ResourceId": "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc",
  "ResourceName": "web-1",
  "QuotaId": null,
  "Diff": [
    {"Path": "Properties.InstanceType", "Before": "m5.large", "After": "m5.xlarge"}
  ]
}
```

## Scan and change semantics

This section says how a scan is split into units, how each unit ends, and which change the core records. A scan may infer a deletion only inside a scan unit that finished completely. Every other rule here exists to keep the change log free of false events.

**Scan units.** A scan unit is one collector run in one scope: collector, Sub Account, Region. A collector is an entry in a provider plugin's catalog: it reads one or more resource types, or the quotas, and vouches for their completeness. A Sub Account is the FOCUS term for an AWS account, an Azure subscription or a Google Cloud project. The engine expands units from the provider's catalog and the discovered scope, runs them with bounded concurrency, and diffs each unit as it finishes. Memory stays flat and a half-finished scan still leaves correct data.

A child type is a unit of its own. It runs after the units of its parent types, and it can be `Complete` only if each of those was.

**Unit outcomes.** Each unit ends with one outcome: `Complete`, `Partial`, `Denied`, `NotEnabled`, `Unsupported`, `Failed` or `NotRun`. The engine derives it from how the provider's record stream ended and the typed error it returned. The table shows how, and which units the engine tries again.

| The stream ends with | Outcome | Tried again at the end of the scan |
| --- | --- | --- |
| The complete claim, with the record count the core received | `Complete` |  |
| No claim and no error, or a wrong record count | `Failed` | Once |
| `AccessDenied` | `Denied` | No |
| `NotEnabled` | `NotEnabled` | No |
| `Unsupported` | `Unsupported` | No |
| `Throttled`, `Unavailable`, `Internal`, a time-out, or a plugin that died | `Failed` | Once |
| Anything but `CredentialsExpired` or `Canceled`, when the unit's write could not start because another process held the database too long. Nothing of the unit is stored, so the row for an error after records have arrived does not apply | `Failed` | Once |
| `RecordTooLarge` | `Failed` | No: it would fail the same way |
| A record that the core cannot put in stored form, in a line the host could read. Candidate (not confirmed): the core cancels the request, and its own error decides the outcome, not the `Canceled` that the plugin then answers with. The refused record and any after it are not stored, and the refused record does not count as arrived | `Failed` | No: it would fail the same way |
| `CredentialsExpired` | `Failed` | No: the scan stops |
| `Canceled` | `Failed` | No: the scan was stopped |
| Any error, after records have arrived | `Partial` | As the row of that error says |
| Nothing: the core did not start the unit, because no parent unit gave the child a parent and at least one of them was not complete | `NotRun` | The child is started if a parent unit's retry gives it a parent |

- **Retries.** A unit that fails for a reason that may pass is retried once, after every other unit has run. Expired credentials stop the scan. Operations has the detail of both.
- **`NotRun`.** A child unit with no parent to list under would make no call and send no record and no complete claim. The core does not start it and records the parent unit as the reason. Nothing of the child's type is read as deleted. A parent unit that is complete and empty gives an empty child, which is complete if every unit it runs after was. Part 6 of Provider plugin code structure has the detail.
- **A failed call about one resource does not end the stream.** The provider contract says what happens to it.
- **What the engine leaves open.** Candidate (not confirmed), built in `internal/engine` and listed under Open questions. The Go names, signatures and errors that the points name, and the layout of the tests, say what is built and are no candidates. Decided, and no candidate, though a point below says it again: that `--region` keeps the collectors that run once in a Sub Account, as CLI surface has it; and that a unit is not run for want of its `Parents` alone, and is not complete for want of any unit in its `RunsAfter`, as part 6 of Provider plugin code structure has it.
  - `engine.Runner` holds a provider's session, a store and a clock. Its `RunUnit` runs one unit: it begins the unit in the store, reads the stream, stages each resource, and ends the unit with the outcome that the table gives. A unit's outcome is no error. `RunUnit` returns an error only where the scan cannot go on, and the unit then has no outcome row: a fault of the store; `store.ErrNoLock`; a catalog entry with a path that is no path, or with a volatile, a secret, an ordered or a reference path that names one element of a list, which is `canon.ErrBadPath` and is found before the stream is read, or with a sign of a replacement that the rules do not know, which is `change.ErrUnknownReplacement` and shows only when a resource arrives that is already stored; and `engine.ErrBrokenStream` for a stream that the engine cannot read: one with a record that is not a value of one of the contract's three kinds, as a pointer to a record and no record at all are, or with a record after the complete claim. A transport gives the core values only and ends a stream at its claim, as What a stream means says under Transports, so only a session that is used with no transport can yield such a stream.
  - The engine makes the stored form and the content hash of a record before it stages the record. The schema it hashes under has the collector's `Fields`, `Volatile`, `SecretPaths`, `Ordered`, `References` and `SchemaHash`.
  - A stream that ends with no claim and no error after records have arrived is `Failed` and tried again once, as a wrong record count is, and not `Partial`. Why: no error says where the stream broke, so nothing says that the records are a known part. The records that arrived are stored, as for every outcome, and nothing is read as deleted.
  - The core refuses three more kinds of record, each with the row of the table for a record that cannot be put in stored form. An edge whose `PropertyPath` is no path is such a record, and gives `canon.ErrNotStorable`. A record with no ResourceId: `store.ErrNoResourceId`. A record whose Sub Account is not its unit's, because it names another or none: `engine.ErrOtherSubAccount`, before the store is asked, which refuses such a record too, as Scan locks says under Data model. A quota is refused for the same reasons, a missing `QuotaId` as a missing ResourceId.
  - The error of a unit's outcome row is the contract's code of the error that ended the stream, such as `AccessDenied`, or one fixed sentence: for no claim, which has no code; for a wrong record count, whose code `Internal` would not tell it from a fault in the plugin; and for each refusal. The row of a unit that was not run has a sentence with the `CollectorId` of the unit that gave it no parent, and the row of a unit that made the claim, or made none, after a unit that was not complete has one with that unit's `CollectorId`. A `CollectorId` is the catalog's text. It is never the provider's text or the library's, which can quote the account's own text. Where that text goes is not designed.
  - A unit whose context ends is ended in the store all the same, so that it has its outcome row: with the row of `Canceled` when the context was cancelled, and with the row of a time-out when its deadline passed. The error of the outcome row is then `Internal`, the contract's code for a deadline, and not the sentence of the engine's own time-out; no caller sets a deadline. When the store gives up the staging of a record with the context's own error or with its cause, that is how the stream ended and no fault of the store. The cause is the engine's time-out or a cause of the caller's own, as Go's `signal.NotifyContext` sets one, and the unit ends by the context's error either way. Any other error of the store stays a fault, also after the context has ended.
  - A unit whose write could not start has no outcome row for that attempt, as the row of the table says: `RunUnit` reports it `Failed`, with nothing stored.
  - The unit time-out is `Runner.UnitTimeout`, one amount of time for each wait of the unit's read loop, before a record or before the end of the stream, and zero or less is no time-out. The time the loop takes to stage a record of its own unit does not count. When one wait reaches the time-out the engine cancels the request, and the unit ends with the row of a time-out and the cause `engine.ErrUnitTimedOut`, whose sentence is the error of the outcome row. A transport ends a cancelled stream with `Canceled` whoever cancelled it, so the engine cancels with a cause and reads the cause to tell its own time-out, which is tried again, from the caller's cancellation, which is not. The cause of a unit that timed out is `engine.ErrUnitTimedOut` alone, and not the `Canceled` that the time-out caused. In a scan, the time the engine takes to stage a record of any unit counts for no unit: the clocks of all the units that `Run` has started, and that have not ended, stand while one of them is staged. That is the case that Time-outs measure the plugin names under Transports. The clock of a unit that has ended is none of them any more (`TestAStoppedClockLeavesItsSet`): each record that is staged stops every clock that is left and starts it again, so that work must not grow with the units that have ended. Where units share one pipe, the lines of one unit wait in the pipe while the core stages a record of another, so the core is ready to read only while it stages nothing. The engine does not ask whether the units share a pipe, so the clocks stand also where they share none, and a silent unit is cancelled later, by the clock on the wall, the more the scan stages. A unit that `RunUnit` runs outside a scan has a clock of its own, so a caller that runs two such units at once on one pipe does not keep the rule for them.
  - `engine.Discover` asks the session for its partitions, their Sub Accounts and the Regions of each, and `engine.Plan` makes the units of a scan from the catalog and those places, each unit after the units it waits for. A Sub Account with no Region keeps the units of the collectors that run once in a Sub Account. The core refuses a catalog with `engine.ErrBadCatalog`: for a cycle, as part 6 of Provider plugin code structure says, and also for a catalog with no entry and for an entry with no `CollectorId`, with the `CollectorId` of another entry, with a `Level` that the contract does not have, with a `RunsAfter` that names no entry or an entry of another `Level`, a pair that part 6 has no rule for yet, or with a parent that is not in its `RunsAfter`. A scope that the provider returns with a Sub Account or a Region that has no ID, or with one twice, is refused with `engine.ErrBadScope`. One Sub Account ID in two partitions counts as twice, because the scan lock knows a Sub Account by its ID alone. A call of the session that fails ends `Discover`. The flags `--sub-account` and `--region` narrow the places of a scan, and `--service` and `--resource-type` its collectors. The values of one flag are alternatives, and a collector is scanned when it meets both `--service` and `--resource-type`, where they are given. `--service` is compared, letter for letter, with a collector's `ServiceName` and with its `ApiService` as the catalog has them; "Services answer to two names" under CLI surface gives the two names. The billed name that an import gives a resource is not looked at. `--region` narrows no collector that runs once in a Sub Account, so a scan of one Region still reads the Sub Account's global resources, as CLI surface has it. The collectors that a selected collector runs after are added, those of another service too. A value that selects nothing is an error, `engine.ErrNotInScope`, and is not dropped in silence: a Sub Account that the provider did not return, a Region that no Sub Account of the scan has, a service or a resource type that no collector has, and a service or a resource type that no collector has together with a value of the other flag.
  - `Runner.Run` runs the planned units of a scan and returns what became of each: its last end and its count of attempts, which is zero for a unit that the scan did not come to. A run that ended in a fault is no end: it does not count, and a unit whose second run ended in one keeps the end of its first. An attempt whose write could not start counts and has no outcome row, so the count can be more than the store's. At most `Runner.Concurrency` units run at once, and less than one is one. A unit starts when the units it waits for have ended. The core cannot see which of a parent's records a child lists under, so "gave the child a parent" is read as: the parent unit's last attempt staged at least one record, whether or not the store took it. The rule for `NotRun` is applied to the collector's `Parents` alone, and the first of them that was not complete is named. The limit on `Complete` is applied to every collector in `RunsAfter`: a plan that lists the account's own items and also reads by ID what other records name is run, and is not `Complete` while a unit that can name an item is not. It is then `Failed`, and tried again once, as a child under an incomplete parent is. A unit that is not run has an outcome row whose error names the first of its parents that was not complete, and the provider is not asked for it. A unit that runs while one of the units it waits for was not complete cannot be `Complete`, as Scan units says of a child. A plugin that lists under a parent withholds the claim then. Where it makes the claim all the same, the core does not take it: the unit is `Failed` with the cause `engine.ErrEarlierNotComplete` and is tried again once, as a unit with no claim is, and nothing of it is read as deleted. When every unit has ended, a second pass runs the units that the table has tried again, in the same waiting order, and looks again at each unit that was not run: it runs if it has a parent now, and keeps its row if not. A unit of the second pass that has no parent any more ends `NotRun`. No unit runs after the second pass. `Run` gives an error when the scan did not run to its end, and its results are good all the same. It gives one also for a scan whose units all ended, when it cannot give the locks up or when a heartbeat failed after the last unit. Not designed: the exit code of such a scan. What stopped the scan first decides, as for the exit code, and first is by when the core takes a unit's end, not by when the provider sent it: an error that wraps `CredentialsExpired` when a unit ended with it, a fault of `RunUnit`, or the context's error when the context has ended. The scan then starts no unit and cancels those in flight, which are recorded as cancelled units are. What such a unit answers does not change the reason, so expired credentials that come after the stop are not in `Run`'s error. A fault that comes after the stop is, behind the reason, so that no fault is lost. Before any unit runs, `Run` refuses with `engine.ErrBadPlan` units that wait for each other, two units that are one collector in one scope, and a unit that runs after a collector with no unit in its scope.
  - `Run` takes the scan lock of each Sub Account that its units name, in one call of `Lock`, before any unit runs. Where it gets none it runs nothing, and its error wraps the store's, such as a `*store.LockedError` or `store.ErrSuperseded`. The times of the locks and of each heartbeat are from `Runner.Now`. Until it has given the locks up it sets the heartbeat once a minute, a fifth of `store.StaleAfter`: after three heartbeats in a row that did not arrive, the fourth still comes about a minute before the lock is stale. One minute is not measured. The heartbeat goes on when the caller's context has ended, because the units that are cancelled then still write their ends. A heartbeat that finds the database busy is left out, and the next one is its second try. The engine has no log, so it keeps the error of the last such heartbeat until one arrives, and gives it with the failure that ends the heartbeat, if one does. Any other failure of a heartbeat stops the scan as a fault does and is in the error of `Run`, where it counts as what stopped the scan if the caller's context had not ended by then: `store.ErrNoLock` is that of a scan whose locks another scan took over. A heartbeat that is under way when the scan ends is given up, and that is no error. `Run` gives the locks up when it ends, however it ends, also for a scan that was cut short, and a failure to do so is in its error, behind what stopped the scan. For no unit it takes no lock. Units of more than one scan are refused with `engine.ErrBadPlan`. `app.Scanner` waits for a lock under `--wait`. Not designed: how a heartbeat gets ahead of the ends of units, as Scan locks says under Data model.
  - Not built: the kill and restart of a plugin that stops answering.

**The change rules.**

1. **Created vs Discovered.** A new ResourceId, the one string that identifies a resource, is `Created` only if that unit has completed before. Otherwise it is `Discovered`. A first scan, or a tool upgrade that adds coverage, then reports a baseline instead of thousands of fake creations.
2. **Modified.** Same ResourceId, different content hash: close the old version, write a new one with its edges, and store a path-level diff plus the edges added and removed.
3. **Deleted.** Resource absent and the unit is `Complete`. In any other outcome nothing is inferred; the resource just shows an older last-seen scan.
4. **Replaced.** Same ResourceId but a different provider unique ID, or a different creation time where the provider issues no unique ID. A resource created again under a reused name is a new resource, because names get reused and identity should not silently carry over. When a parent is replaced, every child whose derived ID names it is replaced too. The generated plugin states, per type, whether a replacement can be detected, in `Collector.Replacement`: `UniqueId`, `CreatedTime` or `None`.
5. **One authoritative collector per ResourceType.** Two sources feeding one hash make resources flap between scans.
6. **Redaction, then hash.** Each record passes the redactor before anything of it is hashed or written. The redactor replaces nothing until redaction is built, as Secret redaction, below, says, and the rest of this rule is for then. The core runs a secret scanner over each record's properties and tags. Only the matched secret value is replaced, by a marker holding the rule name and a short checksum of the secret. Paths a collector declares as secrets are always redacted, and an uncertain match is redacted too. A value under a name that marks an identifier, such as an ARN (Amazon Resource Name) or a key ID, is scanned without its name, so that only a secret with a form of its own is found there. "How a text value is redacted", below, has the detail. The content hash then covers the redacted canonical JSON, keys sorted and lists sorted unless declared ordered, minus the volatile paths each collector declares (status counters, last-used timestamps), plus the version's edges. Canonical form, at the end of this section, has the exact rules.
7. **Unused.** No aggregating index, such as AWS Resource Explorer, is a scan source for the AWS plugin, so no rule for lagging sources is needed. The rule comes back if a later plugin scans from an index.
8. **Rebaselined.** When a record's collector schema differs from the schema of the stored version, compare the two only on the fields both schemas emit. A difference there is `Modified`, with the diff limited to those fields. No difference is `Rebaselined`: the new version is stored whole, and `change list` hides the entry unless asked. A plugin upgrade then cannot flood the change log. Four details:
   - A path that either schema declares volatile is ignored in the comparison.
   - A path that either schema declares secret is ignored in the comparison too. The marker there depends on the schema's lists of volatile, secret and ordered paths, so an upgrade can change it where the secret did not change, and the value is no longer there to take the checksum again. Cost: a secret that did change between the two scans is not logged. Under one schema a changed marker is a change.
   - Once redaction is built: when a schema declares a new secret path, stored versions are redacted again.
   - Reference paths are part of the catalog entry and of the schema hash. An edge from a rule that only one schema has is left out of the comparison.
9. **Renamed or Moved.** A resource that is gone and a resource that is new in the same scan, with the same service provider, ResourceType and provider unique ID, are one resource whose ResourceId changed. Write one change holding the old and the new ResourceId, not a `Deleted` and a `Created`.
   - The change is `Renamed` when `SubAccountId`, `RegionId` and `ParentResourceId` are the same as before, and `Moved` when any of the three differs. The core compares those columns and never parses a ResourceId.
   - A change of Availability Zone alone leaves the ResourceId as it is and is `Modified`.
   - Without a unique ID nothing is inferred, and the two changes stand. The one exception is a child of a renamed parent, below.
   - The renamed resource gets a new Resource row linked to the old one, and the one change row holds both IDs.
   - The children of a renamed or moved parent follow it, each with a change of the same type. A child of a renamed parent that has no unique ID follows by its type and its name: the resource of the same type and name under the parent's new ResourceId is the same resource. Not built: until a recorded type needs it, such a child is `Deleted` and `Created`. Candidate (not confirmed): the same holds under a moved parent. "What the change rules leave open" has the reason.
   - A resource renamed and edited in the same scan gets two change rows, the rename and then the modification.
   - Measured on December 4, 2026 in the generator spike, a throwaway Python prototype in `poc/generator-spike/` of the handoff folder, with its results in `docs/research/generator-spike.md`: a renamed IAM user, an IAM group whose path changed and a renamed RDS instance are each `Renamed`. Not verified on a real resource: `Moved` has no AWS case found so far and is checked on made-up records only.

Rule 8 needs a schema to compare. Generated collectors publish theirs in the catalog, and every resource collector of the AWS plugin is generated, because no aggregating index is a scan source for AWS. Not designed: the schema a plugin would publish if it scanned from an index.

**What the change rules leave open.** Candidate (not confirmed), each point built in `internal/change` and listed under Open questions, except where a point says that it is decided or not built. The Go names, signatures and errors that the points name, and the layout of the tests, say what is built and are no candidates.

- **The seam to the store.** The rules read the inventory and hand back their steps through one interface, `change.Inventory`, which a store implements inside the unit's transaction. It has three reads: the unit's records with the live resource of each, the live resources of the unit's types and scope that the unit did not send, and the resources of a type and unique ID that this scan made new or gone. Those are the live ones with a `Discovered` or `Created` change of their own, and the closed ones with a `Deleted` change of their own. It also reads the changes this scan has logged for a ResourceId. The rules ask record by record, where the storage interface says "over batched reads": a store may answer from a batch it has read. Not measured. A step is one of `Add`, `Keep`, `Revise`, `Replace`, `Remove` and `Follow`. `Follow` names the row of the resource that went, which the inventory gives with each resource it returns. A ResourceId does not name it: two resources may go under one ResourceId in one scan, and another may live under it by now. `Schema.ContentHash` gives a record's hash, and the engine sets it before the rules run. The text of an edge must be valid UTF-8, as every other text of the document, and gives `canon.ErrNotStorable` when it is not.
- **The golden scenarios.** `internal/change/changetest` holds one JSON file per scenario, with the changes each scan logs, written by hand from the rules above. It plays them into any inventory. The order of the changes of two resources is not compared, and the order of the changes of one resource is.
- **Rule 9 runs with the unit.** There is no pass at the end of a scan. The rules join the two halves when they meet the second one: its `Deleted`, `Created` or `Discovered` change and that of the first half give way to one `Renamed` or `Moved` change. The store does that, for the step `Follow`, so each store holds that part of rule 9. New means logged as `Created` or `Discovered` in this scan, and gone means logged as `Deleted` in this scan. So a partial unit that sends the new ResourceId one scan before a complete unit misses the old one gives `Created` and then `Deleted`.
- **Renamed and edited.** Decided: the modification is logged whenever the content hash differs, also where the only difference is a member that holds the name, such as `UserName` and `Arn` of an IAM user. Inferred: so most renames show as two rows. Leaving out the row that only repeats the rename would need a rule for which member holds the name. Measured on December 26, 2026: a renamed IAM group logs `Renamed` and `Modified`. Where the two schemas differ, rule 8 compares them, and no `Rebaselined` change is logged beside the rename. The rules take it that one collector vouches for a resource type and that a scan runs one build of a plugin, so the new half was made under the schema of the unit that joins the two.
- **Children of a renamed or moved parent.** A child is joined to what it was by its unique ID, as any resource is. It takes the type of its parent's change where this scan has logged a change from its old parent to its new one, and so the parent's unit must finish first. A child with no unique ID is `Deleted` and `Created` today, also where its derived ID changed only because its parent's did. Decided: under a renamed parent it follows by its type and name, as rule 9 says, and that is built when the first recorded type needs it. No type of the six services does. Measured on December 23, 2026 in the 188 plans of the generator spike: 34 recorded types have another resource as their parent, by a derived ID or by the input of their list call, and they have 26 parent types. Rule 9 sees a rename only where the parent has a unique ID, and 5 of the 26 have one: `AWS::EC2::FcaPolicy`, `AWS::EC2::IPAMPool`, `AWS::EC2::LocalGatewayRouteTable`, `AWS::EC2::Subnet` and `AWS::EC2::TransitGatewayMulticastDomain`. Inferred: none of the five can be renamed, because the unique ID is the ID that AWS assigned and that the ARN holds. An RDS proxy, a parent type with no unique ID, can be given a new name. Not checked: whether its ARN changes then. An inline policy of an IAM user, group or role is no case, because it is a contained part and not recorded. Not checked: other services and other providers. Candidate (not confirmed): the name in a derived ID is its key, so the core compares the two IDs without the parent at their end and parses neither. That does not do where the key names the parent too, as the `FunctionArn` of `AWS::Lambda::Url` and `AWS::Lambda::EventInvokeConfig`. Not designed: those, and what the name is where the child has an ID of the provider's own.
- **Children of a replaced parent.** A record is `Replaced` when the resource in its `ParentResourceId` was `Replaced` in this scan. That covers a child whose derived ID names the parent and a child with an ID of its own. A child whose row this scan wrote is left as it is, so a unit that is tried again replaces a child once: this scan logged it as `Created`, `Discovered`, `Replaced`, `Renamed` or `Moved`. A child that a complete unit does not send is `Deleted`.
- **What shows a replacement.** A unique ID or a creation time that only one of the two versions has decides nothing. A resource type with no entry in `Collector.Replacement` is treated as `None`. Any other value gives `change.ErrUnknownReplacement`. A `Replaced` change has no diff.
- **How rule 8 finds the fields both schemas emit.** Both emit a field only when both list its path. For a field that only one schema lists, the rules remove, from both documents, the shortest path above it that holds no field of the other schema. With the field alone removed, an object that held nothing else would stay behind, empty, and count as a difference. A field that one schema lists whole and the other in parts is removed whole, so a change inside it, in the scan that brings the new schema, is `Rebaselined`. An object that is left empty still differs from one that is absent. An edge at a removed path is left out too. An edge at a volatile path is compared, under one schema and under two: a new edge set means a new version. A list that only one schema declares ordered is compared as a bag. A record whose schema differs, and nothing else, is `Rebaselined`.
- **Reference paths.** Rule 8 needs each schema's reference paths. Decided, and no candidate: the contract's `Collector` has them, in `References`.
- **A unit tried again.** A resource that the first try logged as new and the second try does not send is `Created` and then `Deleted`, in one scan.
- **Not designed, and not built.** What the rules should say of a ResourceId that a unit sends twice: the store keeps the later record, as What the store leaves open says under Data model. A resource that is `Replaced` under its ResourceId while its old unique ID turns up under a new ResourceId in the same scan: today that is `Replaced` and `Created`. The same the other way round: a resource that is renamed to the ResourceId of one that went in the same scan is `Replaced` under that ResourceId and `Deleted` under its old one, although it still exists. Not built: redaction, and the redaction of stored versions again under rule 8.

**Change times are brackets, not instants:** "between scan N-1 and scan N". The ChangeLog view carries the two ends as ChangePeriodStart and ChangePeriodEnd. Polling cannot say who made a change, and it misses changes that reverted between scans. Audit logs (CloudTrail, Azure Activity Log, GCP Audit Logs) can answer both and are the natural later enrichment.

### Secret redaction

**Not built, and release 0.1 waits for it.** Until then disco stores and logs every secret as the plugin sends it, also at a path that a plugin declares secret.

- **What is built is the place for it.** The engine passes the properties and the tags of each record through a redactor before the record is hashed and written, with the secret, volatile and ordered paths of its collector. The log's lines from a plugin pass through it too. `internal/redact` holds the one redactor there is, which replaces nothing. A caller that gives the engine no redactor gets an error, so none is left out by mistake.
- **What a user sees.** `disco scan start` prints a warning that secrets are stored as they are, with the path of the database file. Decided: it does so under `--quiet` too, which turns off progress and not warnings. Built, and not decided: the warning comes once for each command, before the first scan. What the plugin logs as it starts can come before it, and a command that runs no scan does not print it. A scan's `RulesSHA256` is empty in the database and null in the output.
- **When redaction is added,** a database from before it still holds its secrets. It is deleted and scanned again. `RulesSHA256` tells which scans redacted nothing.
- **Which scanner is open.** It is chosen when redaction is built: Betterleaks, or something better. What counts in the choice: that it works with no network, what it adds to the binary, and how often it takes an identifier for a secret.
- **What Betterleaks takes for a secret and is none.** Measured on December 23, 2026 with v1.10.1 on the names in the models of botocore 1.44.18 (`poc/redactor-false-positives/` in the handoff folder): a made-up UUID is replaced under 395 of 12,716 names, 389 of them by the rule `generic-api-key`. Among those that hold no secret are `ClientToken` of EC2 and `StageKeys` of API Gateway. An ARN under those names stays. Not decided: whether that is accepted.

**The rest of this section is the design of the redactor, worked out with Betterleaks.** It was built and measured, and is not in the core. The code and the tests that it names, and an unfinished `db redact`, are on the branch `feature/db-redact`. What it says of the core, in the present tense, holds there and not here.

**The checksum is unkeyed and deliberately short.** The checksum in the redaction marker of rule 6 is the first 8 bits of SHA-256 over one fixed prefix followed by the secret. The standard library provides it, nothing is stored beside it and there is no key to manage. A rotated secret registers as `Modified` 255 times in 256, and one inside a declared object or list about 254 times.

**What it protects against.** A checksum only matters to someone who holds the inventory file without the cloud credentials; anyone with those can read the secrets from the provider directly. Random keys are safe under any scheme. For a guessable password the 8-bit limit is what counts: about 3,900 candidates survive a million-word dictionary, and each must be tried online.

**Why one fixed prefix and a fast hash.** The same secret must give the same 8 bits in every place, file and scan; otherwise each extra copy leaks 8 more. Not chosen: a salt that differs per value, because with it a secret reused in three places left only the true password standing in a million-guess test. Hashing speed is not the barrier, since a guesser still has to try the survivors online, so SHA-256 is enough.

**Revision markers back it up.** Many resource types carry a revision ID or last-modified time that changes on every update, a rotation included; Lambda's `RevisionId` is one. Collectors keep those fields out of the volatile list, so most missed rotations still surface as a change. Not verified: this comes from working knowledge of the provider APIs and was not checked for this doc.

One exception: the `RevisionId` of `AWS::Lambda::ResourcePolicy` is volatile. Measured on December 4, 2026 in the sandbox account: on an alias it is the alias's own `RevisionId`, and it changed when the alias moved to another version while the policy document stayed the same. The whole policy document is in the hash, so a change to the policy still shows.

**Scanner.** Betterleaks is the MIT-licensed successor to Gitleaks from the same author, it embeds as a Go library, and its CLI makes validation requests only when asked ([Betterleaks](https://github.com/betterleaks/betterleaks)). Gitleaks itself now receives security patches only ([Gitleaks](https://github.com/gitleaks/gitleaks)).

- What Betterleaks adds to the core's size, and that the linker's pruning is off with it linked, is measured under Binary size.
- One gate stays hard: scanning must run fully offline through the Betterleaks SDK. If a version of it cannot, the fallback is a small matcher written for disco.
- A test holds that gate on Linux. A process that the kernel kills at its first request for an IPv4 or IPv6 socket makes the scanner of `internal/redact` and finds a planted token in a string. A second test sees a process that dials killed under the same filter, so a filter that stops nothing would fail. The limits: the test covers the making of the scanner and one scan, of a text that one rule matches. It lets a socket of another family through. It does not run on macOS or Windows.
- How the core calls it: `detect.NewDetectorDefaultConfig`, which loads the rules that Betterleaks ships, and `DetectString` on a text. Read in `detect/detect.go` and `detect/deprecated.go` of v1.10.1: `DetectString` never validates a finding. Validation, which is the detector's use of the network, is reached from its other calls, and only where the detector's options switch it on.
- **Decided, and no candidate:** the core switches off Betterleaks' allow comment. Betterleaks leaves out a match on a line that holds `gitleaks:allow` or `betterleaks:allow`, which is meant for a person who marks a known match in source code. The text the core scans is the account's own, so anyone who may write a tag or a description could keep a secret on the same line from being redacted. Measured on December 21, 2026 with v1.10.1, by the test that now holds it: with that text as a tag's value, a planted token in the same record gave no finding.
- Other text on a line can still hide a match. The rules that Betterleaks ships hold filters that read the whole line of a match: the filter of `generic-api-key` leaves a match out where its line holds `--mount=type=secret,` or a JavaScript `import` of names in braces (`config/betterleaks.toml` of v1.10.1). Measured on December 21, 2026 on made-up values (`poc/betterleaks-probe/planted/` in the handoff folder, with a text as its argument): a random key under `SERVICE_API_KEY` gave one finding, and none with `--mount=type=secret,` as the value of another member of the same record. The redactor hands the scanner each value on its own, with its name, as the points under "How a text value is redacted" say, so such text reaches no further than its own value. Within the value it reaches its own line, and the name counts as part of the first line. The second form that the points describe holds the whole value as one line.
- **Decided, and no candidate:** the core loads Betterleaks' tokenizer when it makes the scanner, under one lock that every scanner made in the process takes. Left alone, a detector of v1.10.1 loads it at the first match of a rule whose filter uses it, and first sets a package-level variable of the library `github.com/pkoukk/tiktoken-go`, with no lock (`Tokenizer` in `detect/detect.go`). Counted in `config/betterleaks.toml` of v1.10.1: 125 of its 466 rules have such a filter, `generic-api-key` among them. Measured on December 21, 2026 by the test that now holds it, under the race detector: four scanners, each made and used in its own goroutine on a text that `generic-api-key` matches, were a data race in 5 runs of 5, and in none of 5 with the tokenizer loaded as the scanner is made. That variable names where the tokenizer's data comes from. The library's own loader fetches it over HTTP (`load.go` of v0.1.8), and Betterleaks puts a loader in its place that reads a file built into the binary. So the offline test covers that load as well. Cost, measured the same day on linux/amd64 (`poc/betterleaks-probe/tokenizer-time/` in the handoff folder, three runs of four detectors): about 65 ms for the load in the first scanner of a process and about 33 ms in each later one, after about 17 ms to make the detector. The lock is package-level state, which the Go rules otherwise forbid.
- **Decided, and no candidate:** a tokenizer that does not load is an error, and no scanner is made. Betterleaks itself would go on without it, and those 125 rules would then keep matches that their filters drop. That run's records would differ from every other run's, and the next scan would show changes that never happened.
- Read in the same source and in `logging/log.go`, not measured: Betterleaks writes its own log lines to stderr through a logger of its own, at info level and above, and names a found secret only at debug and trace level. Three faults in making the detector end the process through that logger: the validation expressions of the rules do not compile, their filters do not compile, or the runtime for those expressions cannot be made. Not designed: whether those lines should pass through disco's log.
- Betterleaks v1.10.1 asks for `github.com/klauspost/compress` v1.18.6. Measured on December 21, 2026 with `govulncheck` v1.11.0: it reports [GO-2026-6865](https://pkg.go.dev/vuln/GO-2026-6865) in that version as called, on a copy of this repository that linked Betterleaks, and reports nothing called with the module at v1.20.2. So `go.mod` has to ask for v1.20.2 with Betterleaks linked, the first version with the fix.

**How a text value is redacted.** The redactor is in `internal/redact`. Each point is decided, and none is a candidate, but for those that are marked.

- **The marker.** A secret is replaced by `[redacted:<rule>:<hh>]`: the ID of the Betterleaks rule that matched, and the checksum above as two hex digits, as in `[redacted:github-pat:3f]`. For a value at a path that a plugin declares secret, the rule part reads `declared`. The checksum's fixed prefix is the text `disco redaction checksum 1` and a line feed. The words keep the checksum from matching a plain SHA-256 of the secret that another tool might store, and the digit leaves room for a later scheme.
- **Each text value is scanned on its own, with its name.** The name is that of the member the value stands under, or a tag's key. Two reasons. Many rules tell a secret by the name beside it: measured on December 21, 2026 with made-up values (`poc/betterleaks-probe/planted/` in the handoff folder), an AWS secret access key, a password and a random API key were found with the name beside the value and not under the name `Value`. And text in another value can then hide no match, which the point on filters above measured for a record handed over whole. Measured the same day on 5,995 saved records of the sandbox account (`poc/betterleaks-probe/corpus/`, modes unset and `plain`): 130 microseconds a record as `name=value`, against 842 for whole records, with the same 251 findings. Cost: a rule that needs two members together cannot match.
- **Each value is scanned in two forms.** The scanner is handed `name=value`, and then `name="value"` with the value escaped onto one line. The rule for passwords reads a value without quotes only up to a space, a quote, a comma or a semicolon, so the first form alone leaves the rest of such a password stored. The first form finds a secret in a part of a longer value, such as one line of a settings file. Candidate (not confirmed): of the second form only a match on the whole value counts, because a rule can read past the end of a line there and would take the next line with it. A value scanned without a name is scanned once, as it is. Measured on December 22, 2026 on 1,000 random passwords of 20 printable ASCII characters under `DB_PASSWORD`: `name=value` alone found 250 whole, 203 in part and 547 not at all (`poc/betterleaks-probe/passwords/`), and the redactor with both forms replaced 981 whole, 2 in part and 17 not at all (`poc/betterleaks-probe/redact-check/`). On the 5,995 saved records it changed nothing, at 267 microseconds a record.
- **Identifiers.** Under a name that ends in `Id`, `ID`, `Ids`, `Arn`, `ARN` or `Arns`, the value is scanned without the name. A token that its own form gives away is still found there. Measured with the same program, mode `plain-id`: all 251 findings in the saved records were `generic-api-key` on `CurrentKeyMaterialId` of KMS `DescribeKey`, which is an identifier, and with this rule there were none. Cost: a secret with no form of its own under such a name is stored. Measured on December 21, 2026 in botocore's models (`poc/betterleaks-probe/sensitive_names.py`): 279 of the 6,488 members marked sensitive, under 93 names, end that way. Those are for a plugin to declare as secret paths.
- **Which name a value stands under.** The walk goes through a record's properties and tags. A text in a list stands under the name of the nearest member above it: `"Passwords": ["a"]` is scanned as `Passwords=a`, and the elements of `SubnetIds` are scanned without a name, as identifiers. A tag's value stands under the tag's key.
- **The walk takes the properties in stored form and returns them so.** Candidate (not confirmed), with where the canonical JSON call runs, under Open questions. Canonical form, below, defines the stored form. Every byte outside a replaced value stays, so a number keeps its digits. Properties that have no stored form, such as an object with a member's name twice, are refused before the walk.
- **A declared secret path.** The whole value there is replaced, whatever its kind, but `null` and an empty text stay, because nothing is there. Candidate (not confirmed), and listed under Open questions: a text there that is one marker and nothing else is kept, and one with a marker and anything beside it is replaced whole; and `null` and an empty text stay inside an object or a list too, for its checksum. The checksum of a text is over the text, and that of a number, `true` or `false` over its JSON. For an object or a list each value inside is first replaced by its own marker, as if its path were declared, and the checksum is over the hash form of what that gives: member names sorted, lists sorted unless the plugin declares them in `Ordered`, volatile members left out.
  - Why the hash form: another order of a list, or a new volatile value, then changes no marker. Measured on December 22, 2026 in botocore's models (`poc/betterleaks-probe/sensitive_kinds.py`): of the 6,488 members marked sensitive, 1,104 are structures, maps or lists, and 438 of those hold a list, whose order a provider may change between two scans.
  - Why the values first: a checksum over the object as it stands gives 8 new bits about an unchanged password in it each time another member changes. Measured the same day with 200,000 guesses for a password beside a member whose value is known (`poc/betterleaks-probe/declared_leak.py`): 775 guesses fitted after one version, 2 after two and 1 after three. With the values replaced first, 2,360 fitted after one version, and 804 after two and after every later one. Cost: a change inside an object is missed about 2 times in 256, and not 1.
  - Limit: a member's name is not replaced first. A secret that is itself a name inside a declared object, such as a key of a map, still gives 8 new bits each time a value beside it changes.
  - Cost: a value with few possibilities can be told from its checksum. For `true` or `false` the marker gives the value away, and for a small number it leaves few candidates. The same models mark 87 booleans and 308 numbers sensitive.
- **Only the secret goes.** Every place where the matched secret stands in the value is replaced, and the rest of the value stays. Cost: a longer word that holds the secret is cut, as `administrator` is in a value with `password=admin`. The checksum is over the stretch of the value that the marker replaces. For one secret that is the secret.
- **A match that does not fit the value cleanly.** Secrets that overlap go under one marker over the joined stretch, which names the rule of the secret that starts first. Where what a rule took for the secret cannot be found in the value, the whole value goes, under the rule of the first match: the redactor redacts when in doubt. A match that lies in the name alone leaves the value as it is, because a name is never changed.
- **A marker is kept.** The scanner sees the value whole, with its markers in place, but the rule's ID inside each is written over with other letters. Otherwise an ID such as `generic-password` would be read as a keyword, and the text after the marker taken for a password. A marker inside what a rule matched is cut out of what is replaced: the text on each side of it gets a marker of its own. The redactor scans again until the rules find nothing outside the markers. So redacting a redacted value changes nothing, which `db redact` rests on. Measured on December 21, 2026 with v1.10.1: the rule `generic-password` matched the text of a marker under a name like `DB_PASSWORD`, in 5 of 6 texts tried. A test holds that a password behind a marker, after the keyword its rule knows, is replaced. The limits below name a case where a marker does hide a key.
- **Which text is a marker.** A text counts as a marker only when its rule part is the ID of a rule in the scanner's ruleset, or `declared`. Otherwise text from the account could pass for a marker, with a secret written where the rule's ID belongs. Measured on December 21, 2026 by the test that holds it: with any text of that form kept, a made-up GitHub token written as `[redacted:<token>:00]` was stored. No scanner is made from a ruleset that has a rule with the ID `declared`, or with an ID that a marker cannot hold; the 466 IDs of v1.10.1 are made of lower-case letters, digits, dots and hyphens. Cost: after a ruleset that drops or renames a rule, `db redact` treats that rule's old markers as text, and a rule that matches one replaces it with a marker of the marker.
- **Limits.** Each of these is stored as the provider returned it, unless a plugin declares its path secret:
  - a secret with no form of its own under a name that says nothing, such as `Value` in a list of `Key` and `Value` pairs;
  - a secret that a rule tells by a keyword, with text between the keyword and the secret that the rule does not allow there. A test holds it on a made-up key: `SERVICE_API_KEY=` and the key is replaced, and the same with the key in round brackets, or behind a marker, is not;
  - a secret that only its name gives away, where the rule does not take the whole value for it. The rule for passwords wants 5 to 250 characters, and leaves out some values as unlikely passwords, such as one with a placeholder like `${a}` on any of its lines, when the password also holds a comma or the like. The rule for API keys takes a run of letters, digits and a few signs, so of a key with a semicolon in it the part before the semicolon is replaced and the rest stays;
  - a password with a space, a quote, a comma or a semicolon in it, on one line of a longer value and without quotes around it, as in a settings file. The part before the comma or the semicolon is replaced and the rest stays, and one with a space may stay whole;
  - a password right before a marker, where the rule leaves the two together out as an unlikely password. A test holds one;
  - a password inside a URL whose host is kept for examples, such as `db.example.com`, or that no rule knows. Disco runs only the rules that Betterleaks ships, and adds none. Measured on December 22, 2026 with made-up passwords, each held by a test: a password in a `postgres`, `mysql`, `redis` or `https` URL is replaced where the host is an internal name or an RDS endpoint;
  - a secret inside base64 text, as the point on EC2 user data says;
  - a secret on the same line as text that a rule's filter reads, such as `--mount=type=secret,`. The name stands on the value's first line, so such text in a name counts too. A test holds both halves on a made-up key in a script: the text hides the key on its own line, and does not hide it from another line;
  - a secret used as a member's name;
  - a number, `true` or `false`, which are not scanned.
- **Where the engine redacts.** Each record is redacted before its content hash is taken, so the hash is over the redacted record. Candidate (not confirmed), and listed under Open questions as where the canonical JSON call runs: the properties are in stored form by then.
- **What the engine redacts.** Only `Properties` and `Tags`. A resource's name is stored as the plugin sent it, so names show as they are in the account. Cost: AWS often takes the name from the `Name` tag, so a secret in that tag is replaced there and stored in the name. The other fields of a record are stored as sent too: its ResourceId and its parent's, its unique ID, `ManagedBy`, the owner's ID and name, the targets of its edges and its unread calls.
- Not finished: `db redact`, and with it the redaction again of stored versions for a new secret path, which change rule 8 asks for.

**Rule upgrades.** A new scanner ruleset changes what gets redacted. `db redact` re-applies the rules to stored versions and to the values in stored diff entries, and recomputes the hashes, without emitting changes. Each scan records which rules it used, as a SHA-256 that the core computes, `RulesSHA256`. It is over the text of the rules that Betterleaks ships and a number for the core's own redaction logic, which whoever changes that logic raises by hand: nothing checks it. Candidate (not confirmed), and listed under Open questions: it is over the version of Betterleaks too, because that library's code applies the rules. `db redact` can compare it to tell whether stored records were redacted by other rules. Two things change what is redacted and not the SHA-256: a plugin that declares other secret paths, which the collector's schema records, and another version of a module that Betterleaks itself uses, such as its tokenizer. Not designed: where `db redact` records the rules it has applied. Not chosen: the version of Betterleaks alone, because two scans that redact differently could then look the same. Cost: a person cannot read it as a version.

### Canonical form, paths and diffs

This section defines the JSON document that the core stores, hashes and compares for each resource version, the grammar of every path, and the form of a diff. A provider plugin declares the lists whose order is content, and the core sorts every other list for the hash, after redaction. The core stores each list as the provider returned it. Every path uses JMESPath syntax, and a diff entry holds the value before and after.

A prototype checked the rules on 40,000 generated pairs of documents, with null members dropped:

- Applying a diff to the old document gave the new one.
- None of the 9,778 pairs in which the provider returned the same resource in another order, with new volatile values, was a change.
- A reorder of a declared list was reported in all 4,988 cases.
- Each of 10,000 duplicates added or removed was reported as exactly one entry.

Not tested: the prototype has not been run again with null members kept, which is the rule below. The generated tests of `internal/canon` check the same four properties in Go on every run of `make check`, with null members kept, on documents they make themselves. The check of a reordered declared list uses lists of integers only.

**One document per version.** What is hashed and compared is one JSON object with six members: `ResourceName`, `AvailabilityZone`, `Tags`, `Properties`, `Relationships` and `Unread`. `Relationships` holds the version's edges. `Unread` holds the calls that could not read the resource, and is absent when every call could. `resource show --output json` has these members among its own.

**Stored form** is what the database keeps.

1. The record has passed the redactor, as change rule 6 says.
2. Object members are sorted by name, compared as UTF-16 code units.
3. An object member whose value is null is kept, as the plugin sent it. So are empty strings, lists and objects. The cost is a false change where a provider sends null in one scan and leaves the member out in the next. The AWS plugin never sends a null member, so the cost cannot arise there: the Go SDK gives nil both for a null member and for an absent one, and the generated code leaves a nil member out. Measured on December 12, 2026 (`poc/go-sdk-probe` in the handoff folder, a throwaway Go program on made-up answers, with version 1.49.1 of the AWS SDK for Go): in the two JSON protocols a member that is null arrives as nil, like an absent one, for text and for a list. Part 3 of Provider plugin code structure has the measurement. Open for the plugin of any other provider.
4. A number written without a fraction or exponent keeps every digit, except that `-0` is written `0`. Any other number is written as ECMAScript writes a double: the shortest digits that read back the same. Beyond a double's range it is written as the largest double of its sign, 1.7976931348623157e+308, and when it is too small for a double it is written `0`.
5. Strings are kept as they are, with no Unicode normalization, case folding or trimming.
6. No whitespace between tokens, and UTF-8 throughout.
7. Lists keep the order the provider returned.

**Hash form** is what `ContentHash` covers, as SHA-256 over its bytes. It is the stored form with the collector's volatile paths removed, and then every list that is not in the collector's `Ordered` sorted by the bytes of its elements, innermost lists first and duplicates kept. The sort is the last step, so it sees only redacted values and no volatile member.

In the stored form, rules 2, 5 and 6, and the doubles in rule 4, follow RFC 8785, the JSON Canonicalization Scheme. Exact integers and the sorted lists of the hash form are disco's own: RFC 8785 limits numbers to doubles and never reorders a list ([RFC 8785](https://www.rfc-editor.org/rfc/rfc8785)). As a double, 18446744073709551615 would read back as 18446744073709552000. What rule 4 does with a number beyond a double's range is the library's own too: RFC 8785 requires that numbers "MUST be expressible as IEEE 754 double-precision values" (read second-hand on December 13, 2026), so a number that is not has no form under it.

**How the stored form is made.** The core calls `jsontext.Value.Canonicalize` of the Go standard library with the option `jsontext.CanonicalizeRawInts(false)`, which keeps integers as written. Without that option the call writes every number as a double, as RFC 8785 does. Candidate (not confirmed): the call runs first on `Properties` as the plugin sent it, before anything decodes it, and once more on the assembled document after redaction. Measured on December 13, 2026 on Go 1.27.5 (`poc/canonical-json-probe` in the handoff folder, a throwaway Go program on made-up inputs):

- The output is what rules 2 to 7 ask for. A member named U+1F600 comes before one named U+E000, which is the order of UTF-16 code units and not of UTF-8 bytes. 18446744073709551615 and a 30-digit integer came back unchanged. An escape in a string is rewritten to its shortest form, which leaves the text of the string as it was. A second pass changed nothing.
- `-0` came back as `0`, `1e400` as 1.7976931348623157e+308, `-1e400` as the same with a minus sign, and `1e-400` and `-1e-400` as `0`, each with no error.
- The call refuses, with an error: a duplicate member name, also when one of the two is written with an escape; text that is not valid UTF-8; a lone surrogate escape; nesting deeper than 10,000 levels in the value it is given; and text that is not one JSON value, such as a number with a leading zero. Unit outcomes, under Scan and change semantics, says how the unit ends when the host could read the line; the last bullet here shows that it cannot always. The error's text quotes the member name, a path into the document and, for a string it refuses, bytes of the string.
- Why the candidate puts the call before any decoding. Go's `encoding/json`, decoding into a Go value and encoding it again, turned `{"a":1,"a":2}` into `{"a":2}`, a string that is not valid UTF-8 into U+FFFD, and 18446744073709551615 into 18446744073709552000, each with no error. So a decode first would hide what the call refuses and lose the digits that rule 4 keeps.
- What a plugin written in Go sends. `encoding/json` wrote a string holding an invalid byte with U+FFFD in its place, and with no error. For a map whose two keys differ only in an invalid byte, it wrote the same member name twice. Inferred: invalid text from a provider reaches the core already replaced, so the core meets invalid UTF-8 only from a plugin that encodes in another way, and the doubled member name is the one refusal here that a plugin written in Go can cause.
- What the line decoder does. Measured on December 14, 2026 on Go 1.27.5 (the `wireline` program in the same folder, on a made-up line with `Properties` as a `json.RawMessage`): `encoding/json` passed `Properties` through as sent, with its duplicate member name, its invalid UTF-8 and its large integer. It repaired the other fields with no error: of two `ResourceId` members and of two equal tag keys the last won, and an invalid byte in `ResourceName` became U+FFFD. A leading zero inside `Properties`, and `Properties` nested 9,999 deep, each made the whole line fail to decode, with no `id` read.
- A document of 3,457 bytes took 28 microseconds on one core of an AMD Ryzen 5 5500, and one of 35,110 bytes took 282.
- The package builds with no setting. Measured in the source of the Go 1.27.5 toolchain: the package is behind the experiment `jsonv2`, that experiment is on unless it is turned off, and the one sentence in the package that names the Go compatibility agreement exempts a single variable, `Internal`. The release notes say "Two new packages are now available" ([Go](https://go.dev/doc/go1.27), read second-hand on December 13, 2026). Not found, there or in the package's documentation ([pkg.go.dev](https://pkg.go.dev/encoding/json/jsontext), read second-hand the same day): a sentence that puts the API of `encoding/json/jsontext` under the Go 1 compatibility promise. The golden vectors under Testing pin the output, so a Go release that changes it fails CI.

- **The plugin declares, the core applies.** Which lists have an order worth keeping is knowledge about the provider. Each plugin names them in `Ordered`, beside `Volatile` and `SecretPaths`, and sends every list as the provider returned it. The core applies all three in one order: redact, drop volatile members, sort.
- **Sorted by default.** Every list that is not in `Ordered` is sorted for the hash. The order a provider happens to return therefore never causes a change, and one element more or fewer always does.
- **Ordered lists.** `Ordered` is written by hand, for lists where the order is the meaning: S3's CORS rules, where the first matching rule wins ([AWS](https://docs.aws.amazon.com/AmazonS3/latest/userguide/testing-cors.html)), or the `Command` of a Lambda container. A reorder there changes the hash and is a `Modified` change. Each entry counts as a hint.
- **Why the sort runs last.** Not chosen: sorting in the plugin, before redaction. It has three faults. A volatile member inside a list element can decide the stored order and cause a false change: a case built to trigger it logged 16,359 false changes in 20,000 pairs, and none with the sort in the core. A list of secrets is stored in an order that follows the secrets' values. And a list missing from the plugin's list loses the provider's order for good.
- **What it costs.** A reorder of a list that is not in `Ordered` is never seen. The stored copy keeps the order from the scan that wrote the version, so after such a reorder it shows the old order until something else changes. A list in `Ordered` that the provider returns in an unstable order causes false changes, which the scan of an unchanged account catches before a release.
- **Upgrades.** A plugin that changes `Ordered` sends a new `SchemaHash`. Under rule 8, a list that is ordered in only one of the two schemas is compared as a bag, so changing a list's treatment logs no change.
- **Members at every depth.** Object members are sorted at every depth because JSON gives their order no meaning ([RFC 8259](https://rfc-editor.org/rfc/rfc8259)). With only the top level sorted, one document written two ways got two hashes in a Go check on December 2, 2026.
- **Not chosen.** Sorting every list with no exception, because it would miss a reorder of CORS rules. Order marks taken from CloudFormation's `insertionOrder` ([AWS](https://docs.aws.amazon.com/cloudformation-cli/latest/userguide/resource-type-schema.html)): among the lists it marks across its 1,830 schemas, 93% of top-level ones and 72% of nested ones are order-free. Also not chosen: sorting only the top level, for the reason the Go check above gives, and a hidden change type for reorders, for which no reason is recorded.
- **Versioned.** These rules carry a version number in the database's metadata. A core that changes one bumps the number, and `db migrate` rewrites stored documents and hashes without logging a change, as `db redact` does for a new ruleset.

**Paths.** One grammar serves every path in the tool: a collector's `Fields`, `Volatile`, `SecretPaths`, `Ordered` and `References`, an edge's `PropertyPath`, a diff entry and `--show`. It is a subset of JMESPath ([JMESPath](https://jmespath.org/specification.html)), the syntax `aws --query` and `az --query` already use ([AWS](https://docs.aws.amazon.com/cli/latest/userguide/cli-usage-filter.html), [Microsoft](https://learn.microsoft.com/cli/azure/query-az-cli2)). Every disco path is therefore a valid JMESPath expression. disco parses only this subset and links no JMESPath library.

| Step | Written | Example |
| --- | --- | --- |
| A member | Its name, after a dot | `Placement.AvailabilityZone` |
| A member whose name starts with a digit or holds anything but letters, digits and underscores | In double quotes, as a JSON string | `Tags."aws:cloudformation:stack-name"` |
| Every element of a list | `[*]` | `SecurityGroups[*].GroupId` |
| One element of an ordered list, counted from 0 | `[n]` | `CORSRules[1]` |

- **Two roots.** A collector's paths, an edge's `PropertyPath` and `--show` start inside `Properties`. A diff path starts at the version document, so it begins with `Properties`, `Tags`, `ResourceName`, `AvailabilityZone`, `Relationships` or `Unread`.
- **Indexes are rare.** `[n]` appears only in a diff entry, as its last step, under a list named in `Ordered`. Collector and edge paths always use `[*]`, so a reorder never renames an edge. A resource that reaches one target twice through the same path holds one edge.
- **Keyed lists, later.** JMESPath's filter can address an element by a key member without new syntax, as in `BlockDeviceMappings[?DeviceName=='/dev/xvda']`. Not in release 0.1. Not designed: how a list gets its key member.

**Diffs.** A `Modified` change stores the difference between two hash forms as a list of entries. Each entry is a path with the value before, the value after, or both: no `Before` means added, and no `After` means removed.

- Objects are compared member by member, to any depth.
- Lists are compared element by element, as whole values. The differ never looks inside a list element, so a diff path has at most one list step, and it comes last.
- A list that is not in `Ordered` is compared as a bag, duplicates counted. An element that is gone gives `List[*]` with `Before`, and a new one gives `List[*]` with `After`.
- A list in `Ordered` is compared as a sequence, by a longest-common-subsequence edit script. An element that is gone gives `List[n]` with `Before`, where `n` counts in the old list. A new one gives `List[n]` with `After`, where `n` counts in the new list. An element that moved gives both.
- Edges need no special case. `Relationships` is never ordered, so an edge added or removed is an entry at `Relationships[*]`. `Unread` works the same way: a call that stops or starts being readable is an entry at `Unread[*]`.
- Entries hold whole values, as the redactor left them, so a diff still reads after `db prune` has dropped the versions it came from. Once redaction is built, `db redact` redacts them again with the versions, so a secret caught later leaves the change log too.
- The price: a change inside a list element shows as that element removed and its new form added. Keyed lists are the fix.

An instance changes type, swaps one security group, and has one tag changed and one added. A member on its collector's volatile list also changed, and the group it kept only moved, so neither of those shows. Nothing here is declared ordered. This is the prototype's output:

```json
[
  {"Path": "Properties.InstanceType", "Before": "m5.large", "After": "m5.xlarge"},
  {"Path": "Properties.SecurityGroups[*]", "After": {"GroupId": "sg-0123", "GroupName": "db-sg"}},
  {"Path": "Properties.SecurityGroups[*]", "Before": {"GroupId": "sg-0def", "GroupName": "web-sg"}},
  {"Path": "Relationships[*]", "After": {"PropertyPath": "SecurityGroups[*].GroupId", "RelationshipType": "References",
    "TargetResourceId": "arn:aws:ec2:us-east-1:123456789012:security-group/sg-0123"}},
  {"Path": "Relationships[*]", "Before": {"PropertyPath": "SecurityGroups[*].GroupId", "RelationshipType": "References",
    "TargetResourceId": "arn:aws:ec2:us-east-1:123456789012:security-group/sg-0def"}},
  {"Path": "Tags.env", "Before": "dev", "After": "prod"},
  {"Path": "Tags.owner", "After": "platform"}
]
```

A bucket has its two CORS rules swapped. `CORSRules` is declared ordered, so the move shows, and the methods inside the rule are sorted because that inner list is not declared:

```json
[
  {"Path": "Properties.CORSRules[0]", "Before": {"AllowedMethods": ["GET", "PUT"], "AllowedOrigins": ["https://app.example.com"]}},
  {"Path": "Properties.CORSRules[1]", "After": {"AllowedMethods": ["GET", "PUT"], "AllowedOrigins": ["https://app.example.com"]}}
]
```

**What the rules above leave open.** Candidate (not confirmed), each point built in `internal/canon` and listed under Open questions. The Go names, signatures and errors that the points name, and the layout of the tests, say what is built and are no candidates.

- **The members of the document.** The five members other than `Unread` are always written: a resource with no name or no zone has `null` there, as the data model writes an absent value, one with no tags has `{}`, one with no properties has `{}`, and one with no edges has `[]`. A tag added to a resource that had none is then an entry at `Tags.<key>` and not one entry for the whole of `Tags`.
- **`Properties` is a JSON object.** Properties that are `null`, a list or a single value cannot be stored. Nor can edges or unread calls that are not a JSON list. So a collector's path, which starts at a member, always has an object to start in.
- **Text beside `Properties`.** A name, a zone, a tag key or a tag value that is not valid UTF-8 cannot be stored. This rule is for the document only: what the line decoder does to those fields before the core sees them stays open.
- **The error.** A document that cannot be put in stored form gives `canon.ErrNotStorable`, which wraps the library's own error. The library's call runs on `Properties`, on the list of edges and on the list of unread calls as they arrive, and then on the assembled document. Redaction works on what the first calls return, and the last call follows it.
- **Numbers are never decoded.** For the hash form and for a diff the core reads the stored form into a tree that keeps the bytes of every value. A volatile member is left out and a list is sorted by moving those bytes, so a number comes out with the digits it went in with.
- **What a volatile path removes.** The value the path names is removed from what holds it: a member from its object, and with `[*]` as the last step every element of a list, which stays as an empty list. A path that names nothing in a document changes nothing. A volatile or ordered path with an index is refused, by the hash form and by the differ.
- **What an ordered path names.** Every list that the path leads to. `Rules[*].Actions` names the `Actions` list of every rule, and `Matrix[*]` names the lists inside `Matrix`.
- **The grammar's edges.** A path starts with a member. A name is written without quotes when it holds only the letters of ASCII, digits and underscores and does not start with a digit, and is written in that shortest form. An index is the last step, has no sign and no leading zero.
- **The order of a diff's entries.** Entries come in the order of the stored form's members, by UTF-16 code units. The entries of a bag come in the order of their elements' bytes, and those of a sequence in the order of the two lists. Of two edit scripts that are equally short, the differ gives the one that the greedy algorithm of Myers finds ("An O(ND) Difference Algorithm and Its Variations", 1986, not read for this doc).
- **Whole values.** A member that only one document has is one entry with its whole value. So is a value that is an object in one document and a list or a single value in the other. A member that is `null` differs from one that is absent: its entry holds `null`.
- **Two objects in hash form.** A diff compares two JSON objects, both in the hash form made with the ordered paths that the diff is given. Three faults give `canon.ErrNotHashForm`: a document that is no object, and one that holds, at any depth and inside list elements too, a list that no ordered path names and that is not sorted, or members that are not in the stored form's order. A diff of such a document would log an order that is no content as a change. The differ reads both documents once more for this check. It checks nothing else of the form: a number written `1.0` in one document and `1` in the other is an entry.
- **A document without `Unread`.** The differ compares it as one whose `Unread` is an empty list. So the first call that cannot read a resource is an entry at `Unread[*]`, as Diffs asks, and not one entry for the whole member.
- **A limit on the edit script.** The differ looks for a shortest edit script of at most 1,000 entries, after it sets aside what the two lists share at their start and at their end. When there is none, every element left of the old list is an entry and every element left of the new one is too. The search keeps about the square of the script's length in numbers, and a record's size sets no smaller bound on a list. Not measured: the time and memory of the search at the limit.

## CLI surface

This section lists the commands of the command-line interface (CLI) and the rules they share. Every capability is a command with flags and JSON output, and the terminal user interface (TUI) adds nothing the CLI lacks.

```text
disco install <key>|<OWNER/REPO> [--from FILE] [--version VERSION]
disco upgrade <key> [--from FILE] [--version VERSION] [--allow-downgrade]
disco uninstall <key>
disco service-provider list | show <key> | policy <key>
disco scan start <key> [--sub-account ID]... [--region ID]... [--service NAME]...
                       [--resource-type TYPE]... [--concurrency N] [--unit-timeout DURATION]
                       [--wait] [--fail-on denied,partial,failed] [provider options]
disco scan list | show <scan> | units <scan> [--outcome denied]
disco partition list
disco billing-account list
disco sub-account list
disco region list
disco service list [--service-category NAME]
disco resource list [--service-provider KEY] [--sub-account ID] [--region ID]
                    [--service NAME] [--resource-type TYPE] [--tag key=value]
                    [--as-of SCAN|TIME]
disco resource show <ResourceId> [--history] [--as-of SCAN|TIME]
disco relationship list <ResourceId> [--direction in|out] [--depth N]
                        [--as-of SCAN|TIME]
disco diagram ...        see Diagram export
disco quota list [--min-utilization PERCENT]
disco change list [--since SCAN|TIME] [--change-type created,modified,deleted]
                  [--exit-code]
disco change show <change>
disco diff <scan-a> <scan-b>
disco import focus <key> <file>...
disco coverage [<key>] [--billed]
disco export [--format csv|jsonl]
disco doctor [<key>]
disco db migrate | check | backup | prune | redact | path
disco tui
```

Global flags: `--db PATH`, `--output table|json|jsonl|csv`, `--csv-raw`, `--no-color`, `--quiet`, `--log-level LEVEL`, `--log-format text|json`. Each also reads a `DISCO_` environment variable, such as `DISCO_DB`. There is also a config file. Operations describes it, with its flag `--config PATH`, the flag `--allow-unverified-plugins` and the precedence: a flag wins over an environment variable, which wins over the file.

Built so far: `disco scan start`, `scan list`, `scan show`, `scan units`, `resource list`, `resource show`, `relationship list` without `--depth` and `--as-of`, `change list`, `quota list`, `service-provider list`, `show` and `policy`, `install`, `upgrade` and `uninstall`, `coverage` without `--billed`, and `doctor`, with the global flags `--db`, `--config`, `--output`, `--csv-raw`, `--quiet`, `--log-level`, `--log-format` and `--allow-unverified-plugins`, and the config file. The points under Operations, at What the use cases leave open, say how `scan start` behaves.

- **Nouns are FOCUS display names in kebab case:** `service-provider`, `billing-account`, `sub-account`, `region`, `service`, `resource`. FOCUS is the billing specification whose terms disco reuses. One flag, `--sub-account`, selects an AWS account, an Azure subscription or a Google Cloud project.
- **The commands that change which plugins are installed have no noun:** `install`, `upgrade` and `uninstall`. They are the first commands that a new user types, and there is no second spelling under `service-provider`, whose commands only read. `disco upgrade` with no key is an error that says how to upgrade a plugin and how to upgrade disco itself. `uninstall` is not called `remove`, which could be read as removing what was scanned. It leaves the database alone and says so.
- **The commands for plugins.** Decided: `install` refuses a key that is installed, and `upgrade` does all replacing. `service-provider list` has four columns in a table, Key, Version, Verified and Source, and `service-provider show` says why a plugin is not verified. `upgrade` leaves a plugin as it is that is verified and is that of the release, in its version and its executable, says so and exits with 0; it installs the same version again where the plugin is not verified or cannot run, which mends one whose files were changed. `upgrade` and `uninstall` both remove the plugin's folder, so they refuse one with a file in it of another name than those that disco puts there, and name the file. Built, and Candidate (not confirmed):
  - JSON, JSON lines and CSV have the columns Reason, SHA256 and Executable too. A list with no plugin prints an empty list, says so on stderr and exits with 0.
  - Version is that of the manifest, and only where the manifest names the executable that is there. A scan's row records it by the same rule. Source is the recorded repository, also of a plugin that was altered since, and is empty where none is recorded.
  - A plugin that cannot run, such as a folder with no executable in it, is in the list, with what is wrong as its Reason.
  - What stands in the plugin's place counts as installed, also when it was put there by hand.
  - `upgrade` and `uninstall` refuse a link in the place of the plugin's folder.
  - The version that an upgrade compares with is that of the installed manifest, also when the executable is not the one that the manifest names, so that mending it is no unseen downgrade. Where disco cannot tell the version, the upgrade asks for `--allow-downgrade`: the plugin has no manifest, as one that was put there by hand, or one that cannot be read or is another plugin's. A manifest whose signature fails does count, because one with a retired key looks the same.
  - With `--from`, `install` and `upgrade` want `manifest.json` and `manifest.json.sig` in the folder of the archive. `--from` and `--version` exclude each other, and OWNER/REPO does not go with `--from`.
  - `icearp/disco-<key>` as OWNER/REPO is the same as the key.
  - A download reads the manifest first: of the release that `--version` names, or of the latest one. The signature and the archive then come from the release of exactly the version that the manifest states, so a release that is published meanwhile cannot mix with it. The tag of a release is `v` and its version.
  - GitHub gives one answer, 404, for a missing repository, a private one, a missing version and a missing file. Measured on December 27, 2026 with curl. Where the manifest is missing, the message names all of these. A release whose `manifest.json.sig` is missing counts as not signed.
  - The repository that a plugin is from is recorded in the file `source` beside it, and `upgrade` downloads from there. For a release that the project signed it is `icearp/disco-<key>`, wherever that release was downloaded from, and also when it came from a file. For any other download it is the repository that was named. Any other release in a file does not say where it is from, so nothing is recorded. A plugin with no record whose manifest the project signed is the project's, because the core may have got the key after the install. `upgrade` does not download in the place of a plugin with no record, because the plugin may be anyone's: it is an error that names `--from`, and `disco uninstall` with `disco install`. So an upgrade takes a release from the recorded repository only. If another publisher's repository comes to hold a release that the project signed, the upgrade installs that and records the project's repository. A message that tells how to install a damaged plugin afresh names a command that stays with the publisher, or says that disco does not know it.
  - Where `install` finds the key taken by a plugin that is not from the repository it would download from, the message names `disco uninstall` and then `disco install`, because an upgrade stays with the publisher.
  - `upgrade --allow-downgrade` with neither `--version` nor `--from` is refused. A refused downgrade prints the whole command that allows it.
  - A proxy for HTTPS in the environment that cannot be read is an error. Go's `net/http` would leave it out and connect directly, with no word of it.
  - A download follows redirects to HTTPS only, asks once and does not try again, and ends as failed when nothing has come for 30 seconds. Beside that it has the limits of Go's `net/http`, such as the one on the TLS handshake. disco says on stderr which version it downloads and from where, and shows no progress.
  - One process at a time changes the installed plugins, held by a lock on the plugin folder. A second one fails and does not wait.
  - A release is unpacked beside its place and put there by one rename, and an upgrade swaps the two folders in one step. So an install that is killed leaves no plugin or the whole new one, and an upgrade that is killed leaves the old plugin or the new one. What is left over goes with the next change; what cannot be removed is logged as a warning, and the change stands. The swap needs `renameat2` with `RENAME_EXCHANGE`; where a file system lacks it, the upgrade fails and names `disco uninstall` and `disco install`. Not tested: such a file system, and a loss of power.
- **Other nouns are plain:** `partition`, `scan`, `relationship`, `quota`, `change`. FOCUS has no term for them.
- **One identity per scan.** A scan uses whatever identity the SDK resolves. Repeating a provider option such as `--profile` runs one scan per identity, in sequence.
- **JSON field names equal column IDs.** Scripts, exports and the TUI read one shape.
- **Provider options are generated.** `scan start aws --help` lists `--profile` and `scan start azure --help` lists `--tenant-id`, both from the descriptor of the plugin, which disco starts for it.
- **Services answer to two names.** `--service` accepts a ServiceName or an API namespace such as `ec2`.
- **Relationships follow versions.** `relationship list --as-of`, which is not built, shows the edges of the version that was current at that scan. `resource show --history`, `change show` and `diff` list edges added and removed beside property changes.
- **Rebaselined is hidden.** `change list` leaves out `Rebaselined` entries unless `--change-type rebaselined` names them.
- **FOCUS import is per provider.** `import focus` works only where the provider's plugin declares it. For any other provider it reports that there is no FOCUS export to import.
- **No scheduler.** Cron or CI runs the tool, and scans of different Sub Accounts may run side by side. The database file is the state: on an ephemeral CI runner, restore it before a scan and save it after, or every run is a baseline.
- **Exit codes.** 0 is success and 1 is an error. `change list --exit-code` returns 2 when changes exist. A scan returns 3 when an outcome named in `--fail-on` occurred, 4 when its Sub Account is locked by another scan, and 5 when its credentials expired. A run that the user's interrupt stopped exits with 130. When more than one code applies, what stopped the scan first decides: 130 for an interrupt and 5 for expired credentials, and 3 only for a scan that ran to its end.
- **The commands that read scans.** `scan list` prints the scans, the latest first. Decided: its table has `ScanId`, `ServiceProviderName`, `PrincipalId`, `State`, `ScanStart` and `ScanEnd`, and `scan units` prints every unit of the scan where `--outcome` is not given. Built, and not decided:
  - JSON, JSON lines and CSV have every column of the `Scan` and `ScanUnit` tables but the unit's internal key. `PluginVersion`, `RulesSHA256`, `ScanEnd`, `RegionId` and `Error` are null in JSON where there is none. In a table a cell with nothing in it is a hyphen.
  - The table of `scan units` has `Outcome`, `SubAccountId`, `RegionId`, `CollectorId`, `RecordCount`, `UnreadCount`, `Attempts` and `Error`. `--outcome` takes the names that `--fail-on` takes, and `complete`.
  - `scan show` prints one column on each line, and then the counts of the units by outcome and of the changes by type. `scan show` and `scan start` print `table` and `json` only, and refuse the other two forms.
  - The units of a scan are printed in the order in which they first ended. The database holds only units that have ended. So for a scan that has not run to its end, `scan show` and `scan units` say on stderr that the other units are left out.
  - A command that reads refuses a database file that is not there, or that is empty as How a file is recognised has it, and leaves the file as it is. A new one would read as an inventory with no scans.
  - `--outcome` with no outcome, as a script gives it whose variable is empty, is an error.
  - Not built: completion of the numbers of scans in the shell.
- **The limits.** Candidate (not confirmed), but for the command and its option: `quota list` prints the quotas, those of whose limit most is used first, and those with no usage last, so that the limit that is reached next comes first. `--min-utilization 80` keeps those of whose limit at least 80 percent is used, and leaves out those with no usage. A quota with the limit zero counts as used up when anything is used, because it has no percentage and must still be seen. The table has `SubAccountId`, `RegionId`, `ApiService`, `QuotaId`, `QuotaName`, `QuotaLimit` and `QuotaUsage`. The JSON and CSV forms have every column of `CurrentQuota`.
- **The inventory and the change log.** `resource list` prints the resources that exist, and `change list` what the scans logged. Both read the views of The stable surface, so JSON, JSON lines and CSV have every column of `CurrentResource` and of `ChangeLog`, in its order.
  - The table of `resource list` has `SubAccountId`, `RegionId`, `ResourceType`, `ResourceId` and `ResourceName`. That of `change list` has `ScanId`, `ChangePeriodEnd`, `ChangeType`, `RegionId`, `ResourceType`, `ResourceId`, `QuotaId`, `ResourceName` and `Diff`. In a table, `Diff` names the properties that changed and shows no value.
  - Resources are in the order of provider, Sub Account, Region, type and ResourceId. Changes are listed the latest first.
  - `--region` leaves out the global resources. That differs from `scan start`, where they are kept. `--resource-type` ignores letter case. `--tag` can be given more than once, and a resource must then have each tag.
  - `--since` with the number of a scan lists the changes of the scans after it. With a time it lists those found at that time or later. A day, as in `2026-12-24`, is its start in UTC.
  - With no resource to list, `resource list` says so on stderr and exits with 0. It is an error to give a filter an empty value, to give one twice other than `--tag` and `--change-type`, and to give `--since` a scan that the database does not hold.
  - A scan can have missed something when it did not run to its end, or when one of its units ended `Partial`, `Denied`, `Failed` or `NotRun`, or has an unread call. A list then says on stderr that it can lack something, and names the scan. `resource list` looks at the latest scan alone, and `change list` at each scan that it covers. So exit code 0 of `change list --exit-code` means that no change is listed, and not that nothing changed.
  - Known limits: `resource list` does not say that an earlier scan missed something, also where the latest scan was narrowed and did not come to the same place. And `--since` compares the numbers of scans. A scan that ran beside the named one and has a lower number is left out, with the changes that it logged later. And a unit that could not be stored, because another process kept the database locked, has no outcome row. A list does not name its scan, whose own `scan start` did say that the unit failed.
  - Known limit: a list is read whole into memory before it is printed, so that no read of the database stays open while a person looks at it. A table reads only the columns that it shows, and the other forms read every column. Measured on December 26, 2026 on 100,000 resources of the fake provider, each with one small property, as the peak memory of `resource list`: 126 MB for a table, 284 MB for JSON lines and 595 MB for JSON. Not measured: larger properties, and the scale target of a million.
  - Not built: `resource list` with `--service-provider`, `--service` and `--as-of`. `--service` waits for the column `ApiService`: until it is filled, a short name such as `iam` would match nothing, and the empty list would read as no resources.
- **One resource.** Decided: `resource show` prints a resource, and `resource show --history` what changed in it.
  - The ID is the ResourceId, or the unique ID that the provider gave the resource, as `sg-0123` in AWS. `relationship list` takes both too. A unique ID that more than one resource has is an error that lists their ResourceIds.
  - For a person it prints a line for each fact that there is, then the tags, the relationships with the type of each target, and last the properties as indented JSON, because they can be long. JSON has every column of `CurrentResource`, and `Relationships`.
  - A resource that is gone is an error with exit code 1, so that a script never takes it for one that exists. The message names the scan that found it gone, and has the commands that show its last state and its changes.
  - `--as-of` shows the resource as it was once a scan had ended. A time stands for the last scan that had ended then, and a day is its start in UTC, as in `--since`. A note on stderr names the scan.
  - `--history` prints the changes instead of the resource, the latest first, each with the values before and after. A table cuts a long value. The other forms are the rows of `ChangeLog` with the whole `Diff`. It works for a resource that is gone. It holds the changes of every resource that had the ResourceId, those from before a rename or a move, and those of the type `Rebaselined`, which explain a new version number.
  - An ID that is or was a ResourceId stands for that resource, also where another one has it as its unique ID, so that a command with a ResourceId never shows another resource. An edge is different: it holds no more than the ID, and resolves among the resources that exist then. The table leaves out `HostProviderName`, which is the same as `ServiceProviderName` so far, and `CollectorId`, a name inside the plugin; JSON has both. The calls that could not read the resource come before the properties. A value is cut after 80 characters, and a relationship is not, because a part of a ResourceId names nothing. A text and a value of another type are shown as JSON, so that `"5"` and `5` differ. `--as-of` and `--history` exclude each other. A resource that a scan found new and then gone has no state to show, and the message has the command for its changes alone. An ID that no resource had at the scan of `--as-of` is an error with the command for its history, or with that for the ResourceId that the resource had then. For a resource that was renamed or moved, the message has the command with the ResourceId that it has now. One that another resource took the place of is gone, and the message says so. Where the scan of `--as-of`, or without it the latest scan, did not read all, a note on stderr says so, because the state can be that of an earlier scan. Table and JSON are the only forms of a resource, because it is no list.
  - Known limit of `--as-of`: only what a version holds is as it was. The other columns, such as `ManagedBy`, and the volatile members of the properties are refreshed in place, so they are those of the last sighting. `LastSeenScanId` and `LastSeenTime` are null where they are of a later scan. And it compares the numbers of scans, as `--since` does: what a scan with a lower number found while it ran beside the named one is part of the state, also when it was found later.
  - Known limit: two service providers can have a resource under one ResourceId, and no flag selects one of them. The error names both. A unique ID can still select one, but a command that another message prints has the ResourceId, and so ends in the same error.
- **The relationships of one resource.** Decided: `relationship list` prints what the resource refers to, what refers to it, its parent and its children. A child, such as a bucket policy, does not always hold a reference to its parent, so a list of the references alone would leave it out without a word.
  - The rows have the columns of `CurrentRelationship` and the column `Direction` before them: `out`, `in`, `parent` or `child`. A row for a parent or a child has the child as its `ResourceId` and the parent as its `TargetResourceId`, and its `RelationshipType` and `PropertyPath` are null, because no edge is stored. `--direction out` gives `out` and `parent`, and `--direction in` gives `in` and `child`.
  - The table has `Direction`, the type and the ResourceId of the resource at the other end, and `PropertyPath`. The two in the middle are called `RelatedResourceType` and `RelatedResourceId`, because `ResourceId` is the source of the edge in the other forms.
  - The parent comes first, then `out`, `in` and the children, and each group is in the order of the type and the ResourceId of the resource at the other end.
  - `--depth` waits for diagrams, step 6. From a security group, two steps reach its VPC and then everything in it.
  - A type is null where the target is not in the inventory, or is given by a unique ID that several resources of the Region have, or none. The note about scans that did not read all is that of `resource list`.
- **The speed of the commands about one resource.** Measured on December 30, 2026 on a made-up database of a million resources, each with two versions, one edge and two changes, 3.0 GB, on a disk in memory: `resource show` took 0.34 s, `--as-of` 0.23 s, `--history` 0.74 s, and `relationship list` 0.89 s for a resource with one edge and 1.4 s for one with 30,002 relationships. The lookup reads the whole table `Resource`, because no index holds a unique ID alone or the ResourceId of a resource that is gone. For a resource that is gone it reads the table again, for the renames, and took 0.37 s for an ID that 365 of them had had. Measured on December 31, 2026 on such a database whose million edges hold unique IDs: 1.2 s for a resource that 10,000 others refer to, 0.9 s for one with one edge, `resource show` 0.44 s, `--as-of` 0.22 s, and the whole view `CurrentRelationship` 2.9 s in the `sqlite3` shell. Not measured: a file that is not in memory yet.
- **`--fail-on` names unit outcomes.** It also accepts the outcome `NotRun` as a name, as part 6 of Provider plugin code structure says.
- **A scan that was cut short is not continued.** There is no `scan resume`. Unit outcomes are stored as they finish, so what a stopped scan finished is kept, and a new scan follows it: the whole scan again, or one narrowed with `--sub-account`, `--region` or `--service` to what is still wanted. The message of a scan that was cut short says that the finished units are kept, and prints the `scan start` line of that scan, with the flags of `scan start` that it was given, ready to run again. Why no resume: it complicates the tool. Inferred, where: a resume is a new session of the plugin, which lists a child under the parents that it has listed itself, so complete parents would run again; a later scan may have written a Sub Account that the first then may not write; and two processes could continue one scan. Each needs rules. The outcome rows of units are kept, so a resume can be added later. Not measured: what a resume would save, which is the calls of the units that had finished, less those of the parents that it runs again.
- **What `coverage` prints.** Decided: a table with a line for each service with something collected, in the columns Service, Types, Collected, InAnother and NotCollected. JSON, JSON lines and CSV have a row for each type of the provider's list instead, with whether it is collected, the type that it is found in, and the reason of a known gap. On stderr it says the ratio, the name of the list, how many services have nothing collected, the hand-written exceptions, the calls left out, and the units of the last scan by outcome. With no key it covers every installed plugin.
  - Candidate (not confirmed): the service of a type is its name without the last part, as `AWS::EC2` is that of `AWS::EC2::VPC`. The ratio is rounded down, so that 100.0% is all of them. The types that are collected and are not in the list are counted on stderr and are in no row. A last scan that did not run to its end counts, and a note says that. A type that the plugin says is found in one that it does not collect counts as not collected. A plugin with no list of types is an error with exit code 1, and so is one that does not run. The other plugins are shown all the same.
- **The checks of `doctor`.** Decided: with no key it shows each installed plugin in the columns Key, Version, Verified, Source and Runs, and does not sign in. With a key it signs in with the plugin's own flags and shows the same facts of that plugin, and then each permission that is missing or could not be checked, with the Sub Account and the reason. Permissions that are held are not listed. The exit code is 1 where a permission is missing, where a plugin does not run or is refused, and where the question to the provider fails, because a failed question is a fault to repair. A permission that the provider gives no clear answer for, and an unverified plugin that is allowed, leave it at 0.
  - Candidate (not confirmed): doctor checks one identity, so a flag that selects it cannot be repeated. A Sub Account in which the plugin cannot ask its provider is a warning, and does not change the exit code. Where the question fails in one, what was found in the others is shown all the same. A plugin that ends with an error did run, and the exit code is 1. Where the sign-in fails, the facts of the plugin are printed first, and the exit code is 1. A plugin whose flags `scan start` would refuse does not run. An identity that sees no Sub Account is an error. The table with a key and `--output json` are the two forms there; without a key all four are.
- **`--region` keeps the global resources.** `--region` narrows the collectors that run in each Region. A collector that runs once in a Sub Account still runs, so a scan of one Region also reads the Sub Account's global resources. A regional resource refers to global ones, as a function does to its role, and `--service` narrows a scan to the services named. Candidate (not confirmed): a Sub Account of the scan that has none of the Regions named keeps its global resources too.
- **Permissions are inspectable.** `service-provider policy` prints the read-only policy that a scan needs, as the finished documents of the plugin's `Descriptor.Policies`. The plugin writes them, because each provider has its own form and its own limit on size, and the core knows neither. They cover the whole catalog, not a chosen service. The command prints them as the plugin wrote them, one after another with an empty line between two, and says on stderr how many there are and that a scan needs all of them. Candidate (not confirmed): a plugin with no policy is an error, `--output json` prints the same as `table`, and the other two forms are refused. Candidate (not confirmed): the policies also cover what a session calls to sign in and to find Sub Accounts and Regions. Measured on December 24, 2026: the 260 actions of the generator spike's plans make one IAM policy of 8,339 characters without white space, and a customer managed policy holds at most 6,144 ([AWS](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_iam-quotas.html), read on December 23, 2026). `doctor` checks the permissions before a long scan, through the plugin's `CheckPermissions`, because the core cannot read the documents. On AWS the plugin asks the IAM policy simulator, `iam:SimulatePrincipalPolicy`, and the printed policy has that action too. Where AWS cannot answer, as for a root user, a policy with a condition whose missing value AWS names, or a policy that explicitly denies, `doctor` says "could not check" and never that all is well. An explicit denial counts as that because the simulator answers the same for a policy that always denies and for one that denies all calls but those from some addresses, and names no missing value for either (measured with `iam:SimulateCustomPolicy` on December 28, 2026). A permission that no policy grants is missing. For the same reason the simulator can call a permission held that a condition denies in a real call, and `doctor` says that too. It also says that the simulator can differ from real calls and leaves out resource control policies, and that AWS does not say where a service control policy has a condition: such a policy can deny a permission that `doctor` does not report. AWS names the context keys that a policy needs and the question did not give, and of those "only context keys referenced by identity-based and resource-based policies" ([AWS SDK for Go](https://pkg.go.dev/github.com/aws/aws-sdk-go-v2/service/iam@v1.71.0/types#EvaluationResult), read on December 28, 2026).
- **cobra 1.9 or later** carries the command tree, shell completions and generated reference docs. It completes in bash, zsh, fish and PowerShell with values found at run time, such as provider keys and scan IDs, and its own module writes Markdown and man reference pages. Measured on December 16, 2026, in a stripped binary that also links SQLite and Bubble Tea, cobra v1.10.2 with pflag v1.1.0 adds 462,848 bytes (`docs/research/cli-library.md`). Its reference-page generator, `cobra/doc`, adds 356,352 bytes more when linked. Inferred, not tested: the pages can be made by a separate program, so the core need not link it. The others weighed were the standard `flag` package, google/subcommands, ff, fang, and the parsers on [awesome-go's list](https://awesome-go.com/standard-cli/) with at least 1,000 GitHub stars and a commit in the year before that date.
  - The standard `flag` package (53,248 bytes), pflag, go-arg and go-flags are smaller, but complete in no shell or in bash alone, so completions would be written by hand.
  - urfave/cli v3 also completes in four shells, and reads environment variables itself. It adds 1,232,896 bytes, keeps the linker's pruning only in a build with the tag `urfave_cli_no_template`, and writes reference docs only through a second module.
  - kong and kingpin switch pruning off and add 2.5 and 2.9 MB. ff v4 refuses a flag after `<key>`. google/subcommands is archived. fang v1.0.1, which wraps cobra for styled help, adds 962,560 bytes. Not measured: fang v2.
  - cobra reads no environment variable for a flag, so the core's own code gives each global flag its `DISCO_` variable. cobra itself reads two names from the root command's name, `DISCO_ACTIVE_HELP` and `DISCO_COMPLETION_DESCRIPTIONS`, so no flag may take either.
  - cobra is used with its default help, so that the linker can still drop unused code from the core. Binary size has the reason.

## TUI

`disco tui` is the terminal user interface (TUI), a second front end in the same binary. It calls only the application layer, so it cannot drift from the CLI.

| View | Shows | Actions |
| --- | --- | --- |
| Home | recent scans, change counts, units that were denied or failed | open a scan or a change set |
| Scan | service provider, then the Sub Accounts, Regions and services to include | start, watch per-unit progress and outcome, cancel |
| Resources | Service Provider, Sub Account, Region, Service, Resource Type, Resource as a drill-down | filter, pick an as-of scan, open properties, tags, relationships, history and a relationship diagram to a chosen depth |
| Changes | changes per scan, grouped by change type | open a path-level before and after diff |
| Quotas | limits sorted by utilization | filter by Sub Account, Region or service |

- **Library.** Bubble Tea v2 with Bubbles and Lip Gloss v2, out of beta since 23 February 2026 ([Charm](https://charm.land/blog/v2/)).
- **Scans run in-process.** The application layer publishes progress as an event stream. The CLI prints it as lines and the TUI renders it as a live table.
- **Parity is testable.** Each TUI action maps to one CLI command, and the TUI can show that command line.
- **Relationship diagram.** Boxes and connectors on Lip Gloss's canvas and layers when the pane is wide, and a tree when it is narrow. More than 8 neighbors of one type fold into one counted node. Diagram export has the proof of concept that picked the canvas.

## Diagram export

This section covers how `disco` draws relationships. The requirement: the command-line interface (CLI) exports relationships as diagrams. The diagrams are rich and provider-themed, carry useful metadata, and arrive laid out so the viewer has little to rearrange. The terminal user interface (TUI) shows a much simpler diagram for one resource, out to a depth the user sets.

What is decided:

- draw.io is the only export format for now, and D2 is the planned second.
- Each provider plugin supplies its own theme, because future providers are unknown: colors and shapes always, and icons only if it chooses, embedded or by URL.
- The first release with diagrams exports colors and shapes only. Icons and the D2 format come later. Release 0.1 has no diagrams.

What is not decided:

- The layout engine. A spike picks it; see "Layout for visibility".
- The details of icon delivery below: the cache, the checks, the flags and the form an icon takes in the file. They are Candidate (not confirmed). The flags and the form an icon takes are designed with icons, after the first release with diagrams. Inferred: so are the cache and the checks, because icons as a whole come then.

**The CLI writes files and renders nothing.** The core builds one diagram model, with a scope, groups, nodes, edges, metadata and a theme, and a small writer per format turns it into a file. The target tool does the rendering. No rendering library is linked, so the core's size budget is untouched.

| Format | Status | Why | Laid out by | Icons |
| --- | --- | --- | --- | --- |
| draw.io | First, and the only format for now | The one common format that stores positions, editable shapes and per-shape data in the same file. Lucidchart imports it, and draw.io saves Visio files | `disco`: positions are in the file | Optional: the plugin's icon set, written into each node |
| D2 | Planned second | The richest text format for nested infrastructure: containers, icons, tooltips, links and classes | The `d2` command, with the engine and direction chosen in the file | Optional: the same icon set, as files or URLs named in the file |

**Why draw.io leads.** Needing little rearranging means positions in the file, and of the common formats only draw.io carries them with editable shapes. Its format is documented with a schema ([draw.io](https://www.drawio.com/docs/reference/diagram-generation/)). A shape can hold custom properties, which show as a tooltip on hover, plus links, tags and layers ([draw.io](https://www.drawio.com/docs/manual/shapes/shape-data/)). Lucidchart imports draw.io files ([Lucid](https://help.lucid.co/hc/en-us/articles/16389149809428)), and AWS's own Workload Discovery exports to the format ([AWS](https://docs.aws.amazon.com/solutions/latest/workload-discovery-on-aws/features-and-benefits.html)).

**D2 comes second, not first.** The requirement is a layout that needs little rearranging. A draw.io file carries the positions `disco` computed, so every viewer opens the same picture, and its shapes stay editable by hand. A D2 file is laid out by whichever `d2` build and engine the viewer runs, so `disco` can only hint at the result. D2's strengths make it the right second format: it is text, it diffs in review, and since v0.9.0 it renders PNG and PDF without a browser ([D2](https://github.com/d2lang/d2/releases/tag/v0.9.0)).

**Layout for visibility.**

- **Scope and nesting do most of the work.** A diagram starts from one resource and a depth, or from a Sub Account and Region. Containment is drawn as nesting, never as lines. Past a node cap, siblings of one type fold into a single counted node.
- **draw.io positions come from a layout engine in the tool.** The engine is not chosen. The layout spike, a planned comparison that has not run, tries the three candidates below on real inventories. For each it scores overlaps, edge crossings, aspect ratio and truncated labels.
  - Candidate (not confirmed), and the preferred one: ELK's layered algorithm with nested groups, through elk-go, the native Go port that D2 now uses ([elk-go](https://github.com/d2lang/elk-go)). draw.io and D2 use the same engine family for their own layouts. Caveats: elk-go had 10 commits and no release when checked (the date of the check is not recorded), it targets D2's ELK profile only, and it is licensed under the Eclipse Public License 2.0 (EPL-2.0).
  - Graphviz's dot compiled to WebAssembly ([go-graphviz](https://pkg.go.dev/github.com/goccy/go-graphviz)).
  - A plain nested grid that leaves edge routing to draw.io.
- **D2 will be laid out by its renderer.** The export will set the knobs D2 offers: direction, grouping and the ELK engine.

**Layout.** The first release with diagrams ships whichever layout wins the spike and does not wait for a legal read. Both engines are EPL-licensed, and the release is MIT. An EPL-2.0 engine is allowed in 0.x releases, and a legal read is needed before 1.0. The engine is one of the two named exceptions to the CI check that fails on a licence outside MIT, BSD, 0BSD, ISC, Apache-2.0 and MPL-2.0.

Not verified, and not legal advice: EPL-2.0 section 3 is read here to mean that the release must keep the engine's source available under the EPL, say how to get it, and leave everyone's rights to that source intact ([EPL-2.0](https://www.eclipse.org/org/documents/epl-2.0/EPL-2.0.pdf)). On that reading, an engine that wins ships in its own package, unmodified or with its changes published, and the release notices carry the EPL text and a link to that source.

**The theme comes from the plugin: colors and shapes always, icons only if it has them.** `disco` ships no provider artwork and assumes no shape library in the target tool. Each plugin's descriptor carries a theme, so a provider added later needs no change to the core or to a writer. A provider may ship no icons at all and rely on color and shape. Not chosen: draw.io's built-in AWS, Azure and Google Cloud shape libraries, because a provider that draw.io has no library for would have no icons. The plugin's own icon set is the only mechanism.

```go
// Part of package plugin, as Descriptor.Theme
type Theme struct {
	Default    Style          // the baseline look
	Categories []Category     // "database", "network": a name and a style
	Services   []ServiceStyle // ApiService: its category, and any overrides
	Types      []TypeStyle    // ResourceType: any overrides
	Groups     []GroupStyle   // Sub Account, Region and network containers
	Icons      []Icon         // optional: empty for a theme of colors and shapes
	IconTerms  string         // the provider's terms for its icons, shown at install
}

// Style is how a node looks. Every field is optional.
type Style struct {
	Color  string // "#RRGGBB"
	Shape  string // one of the shared shapes below; Rounded when none is set
	IconId string // an entry in Icons
}

type Category struct {
	CategoryId string
	Name       string
	Style      Style
}

type ServiceStyle struct {
	ApiService string
	CategoryId string
	Style      Style
}

type TypeStyle struct {
	ResourceType string
	Style        Style
}

// GroupStyle styles a container. Color draws its border and IconId its corner icon; Shape is ignored.
type GroupStyle struct {
	Scope        string // "SubAccount", "Region" or "AvailabilityZone"; empty for a resource container
	ResourceType string // a resource drawn as a container, such as a virtual network
	Style        Style
}

type Icon struct {
	IconId    string
	MediaType string // image/svg+xml or image/png
	Sha256    string // of the image bytes
	Embedded  bool   // the plugin carries the bytes and serves them on the "icons" op
	Url       string // otherwise an https URL: one image, or an archive
	Member    string // the image's path inside that archive
}
```

**Shapes.** A theme can give any category, service or ResourceType a shape from one shared set, so a database can be the traditional cylinder. The set is closed and lives in `plugin`. Each shape is native to draw.io ([draw.io](https://www.drawio.com/docs/reference/diagram-generation/style-reference/)) and to D2 ([D2](https://d2lang.com/tour/shapes/)), so it survives the second format.

| Shape | Suggested for | draw.io | D2 |
| --- | --- | --- | --- |
| `Rounded` | The default | `rounded=1` | `rectangle` |
| `Rectangle` | A plain box | `rectangle` | `rectangle` |
| `Cylinder` | Database, data store | `cylinder3` | `cylinder` |
| `Queue` | Queue, stream | `cylinder3`, turned with `direction` | `queue` |
| `StoredData` | Object or file storage | `dataStorage` | `stored_data` |
| `Document` | File, template | `document` | `document` |
| `Package` | Image, bundle | `folder` | `package` |
| `Hexagon` | Compute | `hexagon` | `hexagon` |
| `Cloud` | Outside the estate | `cloud` | `cloud` |
| `Oval` | Endpoint | `ellipse` | `oval` |
| `Diamond` | Routing, decision | `rhombus` | `diamond` |
| `Person` | Identity | `umlActor` | `person` |

The tool names come from each tool's documentation. Candidate (not confirmed): the "Suggested for" column. Not tested: no shape has been opened in draw.io. The export spike, a planned trial of the draw.io writer that has not run, settles both.

- **One order for everything.** Color, shape and icon each come from the most specific level that sets them: ResourceType, then service, then category, then the theme's default. With nothing set, a node is a rounded rectangle.
- **Icon or shape.** A node is drawn as its icon when icons are on and the icon is set at least as specifically as the shape. Otherwise it is drawn as its shape, in its color. So a provider can give one service a cylinder even where its category has an icon.
- **Icons are optional three times over.** A provider may ship none. An install may fail to fetch them, which is a `doctor` warning and not a failed install. A user may switch them off; the flag for that is designed with icons. Each case still yields a full diagram in colors and shapes.
- **A shape outside the set.** A provider draws it as an SVG and ships it as an icon. Not chosen: native custom geometry, because draw.io can draw a stencil from XML ([draw.io](https://drawio.com/doc/faq/shape-complex-create-edit)), but D2 documents only its fixed catalog.
- **Two icon sources, one cache.** An embedded icon ships inside the plugin and is read over one op, `icons`, which is the method `Provider.Icons` of the provider contract. A URL icon is fetched by the core. Both happen at `disco install` and `disco upgrade`, the only times `disco` uses the network, and fill a content-addressed cache under the XDG data directory. An offline install takes the icon archive from disk; the flag for that is designed with icons. Export never fetches.
- **Checked like any download.** Each icon must match its SHA-256. Only SVG and PNG are accepted, under a size cap, and an SVG with scripts or external references is refused.
- **Generated, like collectors.** Categories come from the provider's own taxonomy where it publishes one. A default table maps common category names to shapes, such as database to `Cylinder`, and declarative hints override it for a category, a service or a type. Icons are matched by name against the files in the provider's icon package, with hints for the misses, and `coverage` counts the types that resolve at each level. AWS Labs publishes the official AWS icons with category colors ([AWS Labs](https://github.com/awslabs/aws-icons-for-plantuml)). Structurizr's themes ([Structurizr](https://docs.structurizr.com/ui/diagrams/themes)) and Powerpipe's categories ([Powerpipe](https://powerpipe.io/docs/powerpipe-hcl/graph)) show the same shape of data works across providers. Not tested: the matching of icons by name.
- **In the draw.io file.** A shape node is a native draw.io shape with its label inside, stroked in its color and filled with a light tint of it. An icon node is an image shape with its label underneath; draw.io's `image` style key takes a URL or a data URI ([draw.io](https://www.drawio.com/docs/reference/diagram-generation/style-reference/)). In the first release with diagrams every node is drawn as its shape. Not designed: whether the writer puts the data URI in the file, so that the file opens anywhere and offline, or the icon's URL. That choice and its flags are designed with icons, after 0.1.
- **Embedding costs file size.** draw.io stores a full copy of an embedded image in every shape that uses it. A shared-definition form stores one copy, but it is experimental and off by default, and draw.io builds older than January 2026 show those shapes blank ([draw.io](https://www.drawio.com/docs/reference/style-compression/)). The writer starts with full copies. Not measured: file size at 1,000 nodes. The draw.io export spike measures it. The icon spike, after the first release with diagrams, pins the exact data URI form, because a style value cannot hold a semicolon ([draw.io](https://www.drawio.com/docs/manual/styles/svg-css-variables/)).
- **Terminal.** The TUI uses the category colors for box borders. It draws neither icons nor shapes: every node is a box.

**Provider icons are not the project's to license.** AWS says customers and partners may use its icons to create architecture diagrams ([AWS](https://aws.amazon.com/architecture/icons)), and the AWS Labs package states CC-BY-ND 2.0 for the icons. Microsoft permits use in architectural diagrams, allows copying and distribution only for that use, and forbids cropping, flipping or rotating ([Microsoft](https://learn.microsoft.com/en-us/azure/architecture/icons/)). Google's icon library says its product icons may be used freely to reference its technology, for instance in architecture diagrams ([Google Cloud](https://cloud.google.com/icons)). None of that is MIT.

The two icon sources separate who redistributes the files. By URL, the user's machine fetches the provider's official package and `disco` redistributes nothing, as AWS's awsdac does ([awsdac](https://github.com/awslabs/diagram-as-code)). Embedded, the plugin redistributes the files, which the provider's terms must allow.

So the order is:

1. Every plugin ships colors and shapes first, which need no one's artwork.
2. The first three provider plugins then add icons by URL. The cost: official package URLs change between releases. Not measured: the sizes of the providers' icon packages.
3. A plugin embeds icons only after a legal read clears it.

**Useful metadata.**

- **Node:** shape or icon, ResourceName and short type. Chosen tags and property paths by flag. The rest travels as shape data: ResourceId, ResourceType, Sub Account, Region, tags and the scan.
- **Edge:** labeled with the property that holds the reference and styled by relationship type. Every relationship has the type `References` for now.
- **Diff:** with `--diff`, nodes and edges added, removed or changed between two scans are colored. Each resource version stores its own edges, which makes this exact.
- **Frame:** provider, scope and filters, scan and time, tool version and a legend.
- **Redaction:** only properties that have passed the redactor reach a diagram.

**TUI diagram: Lip Gloss canvas and layers, picked by a PoC.** The TUI draws the diagram of one resource as boxes and connectors on the canvas and layers of Lip Gloss, a library the TUI already uses beside Bubble Tea.

- **Boxes or tree.** The TUI draws boxes when the pane is wide enough and a tree when it is narrow. Candidate (not confirmed): a key to switch between the two.
- **Folding.** More than 8 neighbors of one type fold into one counted node.

Lip Gloss was picked over mermaid-ascii by a proof of concept (PoC). Measured on December 2, 2026: one neighborhood of 17 resources and 19 references around an EC2 instance was drawn by both candidates at depths 1 to 3. A harder variant added a self-reference, a mutual reference and a reference between two neighbors. Versions: Lip Gloss v2.0.0 ([Charm](https://github.com/charmbracelet/lipgloss/releases/tag/v2.0.0)) and mermaid-ascii 1.6.2 ([mermaid-ascii](https://github.com/AlexanderGrooff/mermaid-ascii)).

| Measure | Lip Gloss canvas and layers | mermaid-ascii |
| --- | --- | --- |
| Depth 1, columns × rows | 105 × 26 | 114 × 55, or 89 × 67 with two-line labels |
| Depth 2, columns × rows | 179 × 26 | 190 × 55, or 142 × 67 |
| Depth 2 in 120 columns | Fits with edge labels hidden: 108 × 26 | Fits with edge labels hidden: 96 × 67 |
| Depth 2 in 80 columns | Does not fit: 92 wide | Fits with two-line labels and edge labels hidden: 80 × 47 |
| One render at depth 2 | About 2 ms | About 25 ms |
| Hub with 50, then 200 neighbors | 8 ms, then 34 ms | 453 ms, then 6.5 s |
| Edge labels | Each sits on the outer resource's own row | They sit on shared trunks, and two overprinted each other |
| Lines | Edges merge only where they share an endpoint | Edges with different endpoints merge, so a line reads as a reference that does not exist |
| Self-reference under a width limit | Drawn inside the box | Panic: index out of range |
| Names holding `-->` or `"]` | Drawn as text | Split into extra boxes and edges. No escape syntax found |
| Selection, mouse, scrolling | Positions come from `disco`'s own layout: a hit test returned the resource, and an 80 × 24 window clipped cleanly | Positions are not exported |
| Per-resource style | Any Lip Gloss style | Text color only. With one colored node its width check counted escape codes: 514 columns reported for 114 |
| Added to a stripped binary | Nothing beyond Lip Gloss, plus about 300 lines of layout code in `disco` | 0.5 MB, with logrus, gookit/color and orderedmap |

The canvas renderer at depth 1, colors stripped. The resource sits in the middle, what it references runs right, and what references it runs left.

```text
                                                                                     ╭────────────────╮
                                                                                     │ al2023-2026.11 │
                                                          ╭─────────────── ImageId ─▶│ AMI            │
                                                          │                          ╰────────────────╯
                                                          │                          ╭──────────────────╮
                                                          │                          │ web-profile      │
╭──────────────╮                                          ├──── IamInstanceProfile ─▶│ Instance Profile │
│ 203.0.113.10 │                                          │                          ╰──────────────────╯
│ Elastic IP   │──────── InstanceId ─╮                    │                          ╭────────────────╮
╰──────────────╯                     │                    │                          │ ssh-sg         │
╭───────────────────╮                │   ╔══════════════╗ ├──────── SecurityGroups ─▶│ Security Group │
│ eni-07c2          │                │   ║ web-1        ║ │                          ╰────────────────╯
│ Network Interface │─┬─ Attachment ─┼──▶║ EC2 Instance ║─┤                          ╭────────────────╮
╰───────────────────╯ │              │   ╚══════════════╝ │                          │ web-sg         │
╭──────────────╮      │              │                    ├──────── SecurityGroups ─▶│ Security Group │
│ web-tg       │      │              │                    │                          ╰────────────────╯
│ Target Group │──────┼─ Targets ────╯                    │                          ╭──────────╮
╰──────────────╯      │                                   │                          │ public-a │
                      │                                   ├─┬──────────── SubnetId ─▶│ Subnet   │
                      │                                   │ │                        ╰──────────╯
                      │                                   │ │                        ╭────────────╮
                      │                                   │ │                        │ vol-0a41   │
                      │                                   ╰─┼─ BlockDeviceMappings ─▶│ EBS Volume │
                      │                                     │                        ╰────────────╯
                      │                                     │
                      ╰─ SubnetId ──────────────────────────╯
```

- **Why the canvas wins.** Not chosen: mermaid-ascii, because it failed on correctness, not looks: lines that mislead, a crash on a self-reference, and resource names that change the graph. Those come from feeding free text to a general flowchart engine. Its real advantage, no layout code, is small here, because a neighborhood lays out as columns by distance.
- **Where mermaid-ascii did better.** Its compact layout is narrower at the tight end. It fit depth 2 into 80 columns and depth 3 into 120, where the canvas did not. It paid in height: 47 rows against 26.
- **What the PoC renderer still lacks.** Folding for hubs: 200 neighbors drew 600 rows. Fewer crossings, and a crossing glyph that cannot be read as a junction. A rule for two different labels on one row, which it joins with a slash today.
- **Narrow panes.** Past depth 1, neither candidate fits 80 columns with edge labels. The canvas clips to a scrolling window. Lip Gloss's tree package drew the same neighborhood in 58 columns at every depth, which is why the tree serves narrow panes. Its limit: it omits a reference between two neighbors that is not on a path through the center.
- **Limits of the run.** Output was rendered to strings, not inside Bubble Tea. Lip Gloss v2.0.0 was tested, not the newest release, because the sandbox had Go 1.24. Timings come from one shared machine. Not checked: mermaid-ascii's issue tracker, for the panic.

**Checked and set aside.**

- Not planned: Mermaid, Graphviz DOT and PlantUML exports. draw.io is the format for now and D2 the next.
- Not chosen: mermaid-ascii, because it lost the TUI PoC above ([mermaid-ascii](https://github.com/AlexanderGrooff/mermaid-ascii)).
- Not chosen: gogv, a pure-Go Graphviz, because it draws no images or HTML labels yet ([gogv](https://github.com/ekalinin/gogv)).
- Not chosen: AWS's awsdac, because it draws AWS-style PNG and draw.io files but expects a declared layout.
- Not chosen: D2 as a linked renderer. It is not needed, because the CLI only writes files, and its text renderer for terminals is beta ([D2](https://d2lang.com/tour/exports/)).
- As an export target D2 carries a smaller risk, though one worth knowing: its company closed in 2026 and it continues as a non-profit with one part-time maintainer ([D2](https://d2lang.com/blog/d2-non-profit/)).

**The command.** `--format` has one value today, so adding `d2` later breaks nothing. Not designed: the icon flags `--icons` and `--icons-from`. They are designed with icons.

```text
disco diagram (--resource <ResourceId> [--depth N] | [--sub-account ID] [--region ID] [--service NAME])
              [--as-of SCAN|TIME] [--diff SCAN] [--format drawio]
              [--label-tag KEY]... [--show PATH]... [--max-nodes N] [-o FILE]
```

## Operations

This section sets how a scan behaves while it runs, how the database is kept safe from a crash, where settings and files live, and how releases are versioned and licensed. "Unit" means a scan unit throughout.

- **API pressure.** Fast by default: many units in flight, with each SDK backing off only when the provider throttles. `--concurrency` lowers it. The cost is that a scan can use up request allowance the account's other tooling needs while it runs. Candidate (not confirmed): the default is 32. Measured on December 26, 2026 with the six AWS services and their quotas in an almost empty sandbox: 2,664 units in 17 Regions took 120 seconds with 8 at once, 70 with 16, 50 with 32, 41 with 64 and 36 with 128, and the memory of both processes grew from 108 to 170 MB. One Region alone took 9 to 10 seconds with 16, 32 or 64. The SDK retried no call in the scans of 17 Regions with 16 or more, nor in those of one Region; with 8 the retries were not counted. Two scans at once did reach a limit, that of Service Quotas: one of a single Region with 128 at once retried 19 calls and its quota unit failed, and one of 17 Regions with 32, which ran at the same time, retried 10 calls, lost no unit and took 60 seconds. So 32 has most of the gain and keeps a distance from the limits. Not measured: an account with many resources, which makes more calls in each unit.
- **Time-outs.** A unit that sends nothing for as long as `--unit-timeout` is cancelled. The time starts again with each record, so a large unit that keeps sending is never cut. Candidate (not confirmed): that the time is for each silence, and that there is no limit by default. Why there is none: a silent unit can be healthy. A collector of children makes one call for each parent and sends nothing for a parent without children, so with thousands of those it is silent for minutes. The plugin limits what the core cannot see, a single call that is never answered. Candidate (not confirmed): `disco-aws` gives up a try of a call when its connection brings nothing for 60 seconds, which is also the default of AWS's own command line. The SDK makes three tries, so the call ends after about 3 minutes. A call whose answer does not come, or stops or is cut off before its end, is `Unavailable`. The cancelled unit is recorded as `Partial` if records had arrived and as `Failed` if none had. The clock runs only while the core is ready to read. A plugin that stops answering is killed and restarted.
- **Cancellation.** The first interrupt stops new units and cancels those in flight, which are recorded by the same rule as a time-out. The command says that the finished units are kept and prints the `scan start` line of the scan, to run it again. A second interrupt exits at once: the core kills every plugin's process group and exits without waiting. Either way the run exits with code 130. The core handles the second interrupt itself, because Go's `signal.NotifyContext` holds back later interrupts until its `stop` function is called ([Go](https://pkg.go.dev/os/signal)).
- **Retries.** A unit that ended `Failed` or `Partial` for a reason that may pass is run once more, after every other unit has finished. Those reasons are throttling the SDK gave up on, a provider or network fault, an unknown error, a time-out, a plugin that died and a database that stayed busy. No unit runs a third time. The unit keeps the second outcome and a count of attempts, and a new scan is the way to try again later.
- **Expired credentials.** A unit that ends with `CredentialsExpired` stops the scan. No new unit starts, units in flight are cancelled and recorded as for a cancellation, and finished units keep their results. The command names the identity, says that the finished units are kept, prints the `scan start` line of the scan to run after signing in again, and exits with code 5. Each plugin maps its SDK's expiry errors to the code: on AWS those include `ExpiredToken` and `ExpiredTokenException` ([AWS](https://docs.aws.amazon.com/STS/latest/APIReference/CommonErrors.html)).
- **Scans that were cut short.** A scan that was cut short is not continued, and a new scan follows it: CLI surface has the decision and its reason. A scan row holds a state and a heartbeat, and the next scan marks a scan whose process died as interrupted.
- **What the use cases leave open.** Candidate (not confirmed), built in `internal/app` and listed under Open questions. The Go names, signatures and errors that the points name, and the layout of the tests, say what is built and are no candidates. Decided, and no candidate, though the points below say it again: that a scan's row keeps the principal, the plugin's version, the SHA-256 of the plugin's executable and the request as a record, that nothing compares them, and that it does not hold the places that the scan found.
  - `app.Scanner` runs the scans of one plugin into one store, with `Start`. `disco scan start`, in `cmd/disco`, calls it. Its tests run the command as a process of its own, with the fake provider as the plugin.
  - Decided, of `disco scan start`: where a provider option that selects an identity is repeated, the scans go on after one that did not succeed, and the exit code is that of the first such scan. An interrupt stops them all. The log's level is `warn` where nothing sets it. The core logs what a plugin writes to stderr as a warning, so a unit that the plugin ends with an error shows twice: in the line of the unit, and in what the plugin itself logs.
  - Built, and not decided, of `disco scan start`:
    - The command starts the plugin before it reads the rest of the command line, because only the plugin can say which options it has. So `scan start <key> --help` starts the plugin too. The shell completes none of the provider's options for this command, and `disco help scan start` does not list them. Not built: completion that starts the plugin.
    - One option can be repeated in a run, and only one that selects an identity. A plugin whose option has the name of a flag of disco is refused.
    - The line of a unit has the outcome, the Sub Account, the Region or `global`, and the collector.
    - The summary counts as `not finished` the units that a scan which was cut short did not bring to an end. With `--output json` it is an object with `ScanId`, `State`, `ScanStart`, `ScanEnd`, `Units` and `Changes`, on a line of its own for each scan. The scans of a run that got no lock have none.
    - A scan that waits looks at the lock every 2 seconds. The line that says what it waits for, and what went wrong with a scan, show under `--quiet` too.
    - The exit code is 1 for a scan that was cut short by anything but a lock, expired credentials or an interrupt. The `scan start` line is printed then too, where the scan was recorded. Where a scan ran to its end and something failed after that, such as a write of the summary or the plugin's own end, the exit code is 1 and no such line is printed.
    - An interrupt while the plugin starts exits with 130, says that nothing was scanned, and prints no command. A second interrupt prints nothing, because a write to a stderr that nobody reads would keep disco from ending.
    - A name that is no command, after `disco` or `disco scan`, is an error with exit code 1. So is `--fail-on` with an empty list, which a variable that is not set gives in a script: the scan would fail on nothing.
    - Where a run has several scans, a message about one as a whole names its option, as in `error: --profile dev: `. The line of a unit does not, and has the Sub Account.
    - What fails after a scan was stopped, such as the count of its changes, the write of its summary or the end of its session, is printed as an error of its own after the message on what stopped the scan, and does not change the exit code. Where the changes could not be counted, the summary says `not counted`, and `null` as JSON.
    - The database is opened once the plugin runs and the command line has been read, so a plugin starts also where the database cannot be opened.
    - `--db` or `--config` with an empty path is an error, because a script gives that for a variable that is not set. An environment variable that is empty counts as not set.
    - disco has the command `completion`, which the library for the command line adds. It prints a script that has a shell complete disco's commands.
    - A stderr or stdout whose reader has gone does not end a scan, so its row and its locks do not stay behind as those of a scan that runs.
    - The database's own error text is not printed. A message says in plain words what it means, and the log has the text at the level `info`.
    - The database is `disco.db` in disco's data folder where neither `--db` nor its variable nor the config file sets it. The scan row of a plugin with no manifest has an empty `PluginVersion`.
  - Decided: under `--wait` a scan of a locked Sub Account waits without a limit, says once which scan it waits for, and looks again every few seconds, until an interrupt ends it. Built, in `Scanner.Wait`, and not decided: the scan opens its session and finds its places first, and waits before it has a row. So a place that appears during a long wait is not scanned, and credentials can expire in it. A row whose heartbeat stands still is marked as dead, and a scan may not write a Sub Account after a scan with a higher ScanId has. Where another scan takes the lock between the look and the scan's own try, the row of that try stays as `Interrupted`, and the scan waits again for a new row. That is so too where the other scan has already ended and written the Sub Account, which the older row may then not write. Where the end of that try cannot be recorded, or its changes cannot be counted, the scan ends with that error. A scan that is interrupted after such a try reports the row of that try.
  - Decided: while a scan runs, the command prints on stderr a line for each unit that did not end complete and, every 10 seconds, a count of the units and resources so far. At the end it prints a summary with the scan's number and time, its units by outcome and its changes by type. Built, and not decided: what the command prints that from. `Scanner.Planned` is given the number of units before the first runs, and again for each new row of a scan that lost a lock. `Scanner.Settled` is given each unit once, when it has ended and will not run again: a unit that is to be tried once more is given after its second end, and one that was left out and may still run is given when that is settled. The report holds the times and the changes by type, also for a scan that was cut short. A count of the changes that fails is an error of the scan, whose row still says `Ended`. A unit that the scan did not come to is not given, and has no outcome in the report.
  - A scan's row records the build of its plugin by the SHA-256 of the plugin's executable, which the core reads and the plugin cannot state for itself, so that two builds with one version number can be told apart afterwards. Nothing compares it. The one who starts the plugin reads the file and gives the value; a plugin that runs in-process has no executable, and its caller gives a value of its own. A `Scanner` with no SHA-256 starts nothing, and gives `app.ErrNoPluginSHA256`, so that no row is without its build. The plugin's version is stored too, from the one who starts the plugin, and only shown. Not designed: a plugin that is upgraded and restarted while a scan runs, which then has two builds while its row names one.
  - `Start` opens a session with the provider's options, finds the places to scan and plans the units before it records the scan, so a request that cannot be scanned leaves no scan row. The row holds the provider, the principal, the plugin's version and SHA-256, and, as JSON, the request (the provider's options, what the scan was narrowed to, and its `--concurrency` and `--unit-timeout`). Not checked: that no provider option holds a secret, which the row would then keep.
  - The row ends `Ended` when the engine's `Run` gives no error, and `Interrupted` when it gives one. That includes a scan that got no scan lock and ran nothing, and a scan whose units all ended but whose locks could not be given up. Three errors leave another state: a session that fails to close gives its error after the row has ended, so does a count of the changes that fails, and an end that cannot be recorded leaves the row `Running` until the next scan marks it as dead.
  - Built: finding, checking and starting a plugin, with `app.Plugins`. `disco scan start` uses it.
    - Decided: a plugin is the file `disco-<key>/disco-<key>` in the plugin folder, `$XDG_DATA_HOME/disco/plugins`. `disco install` puts it there with its manifest and signature, and the core checks all three at each start. A file that was put there by hand has no manifest, so it is refused unless unverified plugins are allowed, and then runs after a warning.
    - A key has lower-case letters, digits and single hyphens, because it becomes a part of a path. A plugin that gives another key than the one it is installed under is refused.
    - The core reads the executable's SHA-256 and starts the plugin as two steps. It does not notice a file that is replaced between them.
    - A plugin that states no contract version, or one that is not of the form MAJOR.MINOR, is refused too. The message then names no side to upgrade, because the core cannot tell which is older.
    - A refused plugin has run by then, because it states its key and its contract version in its first answer. The core kills its process group, so nothing that it started stays, unless that has left the group.
    - What an error shows of the plugin's own description passes the redactor first.
    - What is at the plugin's path is looked at before it is opened. A folder or a named pipe counts as no plugin. A file that the user may not execute is refused, with the `chmod` command where the file's mode is the cause. One that the user may not read is refused too, because the core could not record its SHA-256.
    - Each line that a plugin writes to stderr goes to the log at the level `Warn`, once it has passed the redactor. That replaces nothing until redaction is built, and what follows on secrets is for then. The codes that colour a terminal are taken out, and other control characters become spaces. The line is redacted with the codes marked and again without them, because a code can part a secret from the word beside it, and can also stand inside a secret. A line over 64 KiB is left out whole, and the log says so: of a line that was cut, a part of a secret could stay. For the same reason a last line with no line break is logged only when the plugin exited with status 0 and was read to its end, and is left out otherwise. Limit: each line is scanned alone, so two kinds of secret are not found: one that runs over several lines, such as a private key, and one that a rule knows only by a line near it.
  - Built: the `scan start` line of a scan's request: `disco scan start` with the plugin's key and the flags that the request holds, which are the provider's options, what the scan was narrowed to, `--concurrency` and `--unit-timeout`. Each word is quoted for a shell where it needs it, and a test has a POSIX shell read the line back word for word. `disco scan start` prints it for a scan that was cut short or got no lock. It adds `--fail-on` and `--wait`, and, decided, the global flags that change the scan, `--db`, `--config` and `--allow-unverified-plugins`, each only where the command line had it. A value from the environment or the config file is not added. A test has a shell run the line that expired credentials print, and it does the same again.
- **Crash safety.** Seven measures keep a crash from leaving corrupt or half-written data.
  1. Everything a unit produces, its records, versions, changes, edges and outcome row, is written in one transaction, so a unit is either all there or absent.
  2. The scan row holds a state and a heartbeat, as under Scans that were cut short.
  3. The file carries an application ID and a schema version. disco refuses a file that is not its own or is newer, and migrates inside one transaction, after a safe copy made under the write lock. Migrations, under Data model, has the order.
  4. `db check` runs SQLite's `integrity_check` and its `foreign_key_check`, and fails when either reports a problem. It runs both because the first "does not find FOREIGN KEY errors" ([SQLite](https://www.sqlite.org/pragma.html)). `db backup` makes a consistent copy. The live file is never copied by hand.
  5. The documentation says not to keep the database on a network filesystem, where SQLite's write-ahead log does not work ([SQLite](https://www.sqlite.org/wal.html)). disco does not look for one.
  6. A full disk fails the unit cleanly and stops the scan.
  7. A CI test kills the core and the plugin at random points, hundreds of times, then checks integrity and that no half-written unit is visible.

  Not ruled out: a drive that reports data as written when it is not, someone copying or editing the file while a scan runs, and silent decay of the disk.
- **Durability.** SQLite runs with `synchronous=NORMAL` in write-ahead log mode, and with `checkpoint_fullfsync` on macOS. SQLite's documentation, read on December 6, 2026, says a killed process loses no committed transaction at any setting, and that with `NORMAL` a power cut or operating-system crash cannot corrupt the file but may roll back the last commits ([SQLite](https://www.sqlite.org/pragma.html#pragma_synchronous)). A unit lost that way is scanned again. On macOS an ordinary sync does not reach the drive, so the full sync is asked for at each checkpoint ([SQLite](https://www.sqlite.org/pragma.html#pragma_checkpoint_fullfsync)). Inferred from that documentation and not tested: the file stays sound on macOS with the full sync at checkpoints only. The macOS setting and its test wait until disco is built for macOS, which no build step does yet. Not chosen: a full sync on every commit, which loses nothing in a power cut and costs one disk flush per unit. Not measured: that cost.
- **Logging.** `log/slog` to stderr, as text or JSON. Plugin stderr passes through the redactor into the same log, with its secrets in it until redaction is built. SDK wire logging stays off unless a debug flag asks for it, because it can include raw responses.
- **Untrusted strings.** Names, tags and property values are written by whoever can write to the account. Table and TUI output strip control characters. CSV output puts a single quote before a cell that starts with `=`, `+`, `-` or `@`, unless `--csv-raw` is set. JSON output is exact.
- **Configuration.** Flags, `DISCO_` environment variables and a config file. The file is TOML at `$XDG_CONFIG_HOME/disco/config.toml`, and `--config PATH` names another. A flag wins over an environment variable, which wins over the file. The file never holds credentials. One yes-or-no setting lets a plugin run when the core cannot verify it as first-party. It is off by default: `plugins.allow-unverified` in the file, `--allow-unverified-plugins` as a flag and `DISCO_ALLOW_UNVERIFIED_PLUGINS` in the environment.
  - Decided: the other settings have the names of their flags: `db`, `output`, `csv-raw`, `quiet`, `log-level` and `log-format`, at the top of the file. A setting that disco does not know is an error with exit code 1, which names the file, the line and the setting. So a slip in a name never leaves a setting off. Cost: a file written for a newer disco stops an older one.
  - Built, and not decided: where `XDG_CONFIG_HOME` is not an absolute path, the file is `~/.config/disco/config.toml`, and a user with no home folder has none. A file that `--config` names must be there, and the user's own need not be. A link in the file's path that leads nowhere is an error for both. A path for `db`, `--db` or `--config` that starts with `~/` is an error, because disco does not turn `~` into the home folder as a shell does. A wrong value is an error also where a flag or a variable wins over it. The help of `scan start` is printed also where the file is wrong. A setting of the wrong kind, such as `quiet = "true"`, is an error that names the file, the line and the setting. A setting that is there twice is an error that names the file and the setting. The letter case of a setting's name counts: `Quiet` is a setting that disco does not know. It does not count in the words that `--output`, `--log-level` and `--log-format` take. A command that cannot print the form of output that is set, as `scan start` cannot print CSV, is an error that names the file or the variable it is from. A relative path in `db` starts at the folder disco runs in, as that of `--db` does. The file is read with go-toml v2, which Betterleaks links already.
- **Paths.** XDG base directories on Linux and, later, macOS: the database, plugins and icon sets under the data directory, the config file under the config directory. `--db` overrides the database path, and `db path` prints it.
- **Network.** The core uses the network only to install or upgrade a plugin, including that plugin's icon set when it comes by URL, and it honors the standard proxy variables. `disco install <key> --from FILE` installs from a local archive and its manifest with the same signature check, and `disco upgrade <key> --from FILE` replaces a plugin so. There is no telemetry and no update check.
- **Releases.**
  - Semantic versioning. The core and each plugin are released separately and carry their own versions.
  - Because they are released separately, the plugin contract has a version of its own. A plugin reports the contract version it speaks in its first answer, and the core runs it only when the major number matches, with a message that says which side to upgrade. The contract version is two numbers, MAJOR.MINOR.
  - Each plugin has a repository of its own, such as icearp/disco-aws. The contract package is a Go module of its own inside the core's repository, github.com/icearp/disco/plugin, and the first two numbers of its version are the contract version.
  - From 1.0, a breaking change to a documented view or to JSON output needs a new major version. Before that, a 0.x release may make one and says so in its notes.
  - Release archives carry the license notices of the linked dependencies.
  - Each core release also publishes a checksum file of its archives, named `SHA256SUMS`, for Homebrew and for people. It is not signed: only the self-update command would read a signature, and that command is parked (see Self-update (parked)).
- **License.** MIT. The copyright holder is Icearp Consulting, LLC.

## Threat model and release integrity

disco runs with the user's cloud credentials and writes a map of the user's estate to disk. The table lists each threat, what limits it and what is left. The points under the table describe how a release is made trustworthy: build provenance, plugin verification, the signing key, the toolchain and the dependencies.

| Threat | What limits it | What is left |
| --- | --- | --- |
| A fake or altered disco download | Every release archive carries signed build provenance, checked with `gh attestation verify` | A user who skips the check. Provenance shows where a binary was built, not that its code is safe |
| An altered plugin | Each plugin release publishes a manifest signed with the project's ECDSA P-384 key, naming the plugin, its version, the contract version and the SHA-256 of each archive. The core embeds two public keys, the current and the next, checks the signature, then checks the archive. The manifest also lists the SHA-256 of each executable, and the core checks the signature and the executable again each time it starts a plugin. The current key is in AWS KMS and cannot be copied out; only the release workflow and the owner may ask for a signature. The next key is a second KMS key that the release workflow may not use. Every archive also carries signed build provenance. Nothing is fetched during a scan | A stolen signing key signs anything until a core release retires it, and no public log shows the misuse; the provenance on each archive is the record to check against. Nothing signed says which release is the latest, so someone who controls the download path can hide a newer one. The check at each start identifies a plugin. It is no defence against someone who can write to the plugin folder as the user, because they can replace the core as well. With unverified plugins allowed, a replaced plugin runs after a warning |
| A plugin misuses the user's credentials | First-party plugins are generated, and a plugin the core cannot verify as first-party is refused unless the user opts in. Collectors call only operations classed as read-only and control-plane, minus the two deny-lists: the secret reads that are never called, and reads known to change the account. Scanning under the role that `service-provider policy` prints makes the provider enforce it | A third-party plugin the user chose to allow: only the permissions of the scan role limit it. Actions the provider has not classified. A read that changes the account and is not yet on the list: the provider's flags marked the one measured case as not a write. Both deny-lists are empty for the six AWS services of build step 3, as checked on December 12, 2026 (part 5 of Provider plugin code structure, and `docs/research/generator-spike.md`). Not checked: services beyond the six |
| Secrets in provider responses | None until redaction is built, but for the file's mode 0600 and a warning before the first scan of each `scan start`. SDK wire logging stays off. Release 0.1 waits for redaction | Every secret that a scan reads is in the database, and one that a plugin writes to stderr is in the log. With redaction: a secret that no rule matches, or one in a field other than the properties and the tags, such as a resource's name |
| Someone copies the inventory file | Mode 0600. disco does not encrypt it, so use the machine's disk encryption | The file still maps the user's estate. Backups, and the CI cache that carries it between runs, need the same care |
| Hostile names, tags and values | Control characters are stripped from tables and the TUI, formula cells are quoted in CSV, and an SVG icon holding a script is refused. A diagram label is never parsed as HTML: draw.io does that only when a style sets `html=1` ([draw.io](https://www.drawio.com/docs/reference/file-format/)), and the writer leaves it unset | Not tested until the export spike: how draw.io treats shape data |
| A huge or endless response | `MaxRecordBytes` and bounded concurrency | A unit that never stops sending: nothing ends it, and its rows fill the disk. `--unit-timeout` ends only a silent one. `db prune` bounds what complete scans leave |
| Another local user | Both processes run as the user over anonymous pipes, and nothing listens on a socket | Anyone already running as the user holds the user's credentials too. Out of scope |
| A compromised dependency or build step | go.sum pins every module. CI fails on a govulncheck finding and on a licence outside the allow-list. Release builds use one pinned Go version, and the workflow's actions are pinned by commit. Each archive's provenance names the workflow and the commit that built it | A vulnerability nobody has reported yet, and a dependency that was malicious from the start. Whoever can change the release workflow can have the current key sign while they are in. They cannot copy it and cannot use the next key. Inferred, not tested: whoever controls the machine that a release job runs on can do the same, and can change what the job builds before it is attested. Every CI job runs on a Ubicloud runner, so those machines are Ubicloud's, and so is the machine of any job whose GitHub token can write to the repository, such as the release job and the weekly job that opens a pull request. The scheduled job for the live sandbox scan, which comes after release 0.1, will put rights in the sandbox account on such a machine too; which rights is not decided. Measured on December 14, 2026 with `gh api orgs/icearp/installations`: the Ubicloud Managed Runners app is installed on every repository of the organization, with the permissions `actions: write`, `administration: write`, `metadata: read` and `organization_self_hosted_runners: write`. Not checked: what `administration: write` lets the app do in a repository. Whoever takes over the AWS account that holds the keys, or the management account of its Organization, or the owner's computer, can use both |

**Provenance.** The release workflow attests every archive, of the core and of each plugin, with GitHub's artifact attestations: a statement of the repository, commit and workflow that built it, signed through Sigstore, with no key for the project to keep ([GitHub](https://docs.github.com/en/actions/concepts/security/artifact-attestations)). `gh attestation verify disco_linux_amd64.tar.gz -R OWNER/disco` checks one ([GitHub CLI](https://cli.github.com/manual/gh_attestation_verify)), and it can run offline from a downloaded bundle ([GitHub](https://docs.github.com/en/enterprise-cloud@latest/actions/how-tos/secure-your-work/use-artifact-attestations/verify-attestations-offline)). The archive name is only an example. A plugin's release attests the plugin's executable too, because disco keeps that file alone, and it is what `doctor` prints the line for. The workflow is `.github/workflows/release.yml` of `icearp/disco-aws`. It made the first release of a plugin, `disco-aws` 0.1.1, on December 29, 2026 ([the run](https://github.com/icearp/disco-aws/actions/runs/52626297660)), and that release installs with `disco install aws` as first-party. The tag `v0.1.0` has no release: the workflow failed on it after signing, and a tag is never moved. Not built: the release workflow of the core.

Its limits: GitHub rates this SLSA v1.0 Build Level 2. Level 3 needs the build in a reusable workflow, which can follow. On GitHub's free plans attestations exist only for public repositories, so the repository must be public by the first release. The release job runs on a Ubicloud runner, like every CI job. Ubicloud says each job gets "a clean and ephemeral VM" that is decommissioned when the job completes ([Ubicloud](https://www.ubicloud.com/docs/github-actions-integration/security), read second-hand on December 14, 2026). `gh attestation verify` has a flag, `--deny-self-hosted-runners`, described as "Fail verification for attestations generated on self-hosted runners" ([GitHub CLI](https://cli.github.com/manual/gh_attestation_verify), read second-hand on December 14, 2026). Ubicloud says it uses GitHub's "just-in-time (JIT) runner APIs", and that its runners "perform at most one job before being automatically removed from the repository" ([Ubicloud](https://www.ubicloud.com/docs/github-actions-integration/security)). Measured on December 29, 2026 with a probe on a Ubicloud runner ([the run](https://github.com/icearp/disco-aws/actions/runs/52579045589)): the job gets GitHub's identity token, its claim `runner_environment` is `self-hosted`, and it can attest a file. `gh attestation verify` accepts that attestation, and refuses it with `--deny-self-hosted-runners`. So a user who passes that flag sees every release of disco refused. In the same run `make release` of `icearp/disco-aws` gave the same bytes as on the owner's computer: the executable, the archive and the manifest have the same SHA-256.

**Plugin verification.** Plugins are released apart from the core, so the core cannot carry their checksums. Each plugin release publishes one signed manifest of its own, and the core holds only the public keys.

- **The manifest.** The files are `manifest.json` and `manifest.json.sig`, as release assets and beside the installed plugin. The fields are Name, Version, ContractVersion, and Archives with OS, Arch, FileName, SHA256 and ExecutableSHA256 for each platform. The signature covers the exact bytes of `manifest.json` and is in ASN.1 DER. AWS KMS returns that form: its documentation says that with `ECDSA_SHA_384` a signature "is a DER-encoded object as defined by ANSI X9.62–2005 and RFC 3279 Section 2.2.3" ([AWS](https://docs.aws.amazon.com/kms/latest/APIReference/API_Sign.html), read on December 27, 2026 in the API model of the Go SDK, `service/kms/v1.64.0`). Tested on December 29, 2026: a core built from its main branch installs [`disco-aws` 0.1.1](https://github.com/icearp/disco-aws/releases/tag/v0.1.1), whose manifest KMS signed, as first-party.
- **What the core asks of a release.** Decided: the fields, that only the executable is unpacked, that there are limits on size, and that links and paths that point outside are refused. The rest is Candidate (not confirmed). Built in `internal/release/`.
  - `Name` is the plugin's key, as in `aws`. `Version` is MAJOR.MINOR.PATCH, with no `v` and nothing after the numbers, so a pre-release is refused.
  - An archive is a gzip-compressed tar file whose name ends in `.tar.gz`, and a platform has one at most. The SHA-256 values are in lower-case hexadecimal.
  - The executable is the regular file `disco-<key>` at the top of the archive, once. Any other file, such as a licence notice, stays packed. An archive that holds a link, or a path that points outside, is refused.
  - Nothing is unpacked before the SHA-256 of the whole archive is the one of the manifest. The SHA-256 of the executable is compared as well.
  - An archive has at most 512 MiB, unpacks to at most 512 MiB, and its executable has at most 512 MiB. The third is a limit of its own because of sparse files: a tar file can say that a file has a size and hold none of it. Binary size has the size of `disco-aws`.
  - A field of the manifest that the core does not know is ignored, so that a later release can add one.
- **At install.** The core checks the manifest's signature against the public keys it embeds, then checks the archive's SHA-256 against the manifest.
- **At each start.** The core keeps the manifest and its signature beside the installed plugin and checks both each time it starts the plugin, together with the SHA-256 of the executable.
- **First-party.** A plugin is first-party only when that check passes, never because it says so. A plugin that fails it is refused unless the setting that allows unverified plugins is on. There is no partner grade, no store of other publishers' keys and no registry.
- **The core does not verify the Sigstore attestation itself**, because of what that adds to the binary. Measured on December 6, 2026 (`docs/research/plugin-signing.md`), with sigstore-go v1.4.1 and Go 1.27 on linux/amd64: a program that downloads an archive and verifies its attestation is 18.6 MB, against 5.9 MB without the verification and 6.6 MB with an Ed25519 signature check. It links `text/template` and `html/template`, and the linker's pruning of unused methods is off in it. Not measured: the size with the ECDSA P-384 check that the design uses. Inferred: no difference, because the core's HTTPS client already links that curve.
- **Where this sits in practice.** A review of how other tools check their plugins (`docs/research/plugin-signing.md`, December 6, 2026) found no industry standard. Practice runs from no check at all (gh extensions, kubectl plugins), through a pinned checksum (Packer, krew), to a signature checked against a key the host embeds (Terraform, Helm 4), which is where this design sits. Read second-hand; the Sources section lists the pages.
- **The limit.** Someone who can write to the plugin folder as the user can replace the core too, so the check identifies a plugin and does not defend against a local attacker.
- **The time it takes.** Measured on December 29, 2026 on an AMD Ryzen 5 5500, with the function that the core calls: 15 milliseconds for the 25,989,280 bytes of `disco-aws` 0.1.1, with the file in the memory of the system. Not measured: the first start after a boot, which reads the file from the disk.

**Signing key.** Signatures are ECDSA with the NIST P-384 curve and SHA-384.

- **Reasons for the algorithm.** Compliance rules name NIST curves. Key services hold such keys. Two events of early December 2026 point the same way:
  - OpenSSH changed the default key that `ssh-keygen` makes from Ed25519 to ECDSA with a 384-bit curve on December 3, 2026 ([OpenSSH](https://github.com/openssh/openssh-portable/commit/5b63da24d393ec5f08ec4371e09b692fc86587a8), read on December 6, 2026; the commit message gives no reason).
  - An NSA advisory of December 1 or 2, 2026 is reported to tell owners of National Security Systems to flag elliptic curves other than P-384 or P-521, and EdDSA ([Network World](https://www.networkworld.com/article/4256431/nsa-urges-immediate-post-quantum-shift-after-ai-labs-report-cryptography-breakthroughs-2.html), read second-hand on December 6, 2026). Not verified: the advisory itself could not be read. The reports say no break of any curve has been published.
- **Not post-quantum.** P-384 is not post-quantum. Not chosen: P-384 together with ML-DSA, the post-quantum signature standard that Go 1.27's standard library includes. A later core release can require a second signature.
- **Where the keys are.** Both private keys are AWS KMS keys in one AWS account, and neither can be copied out. The account is a new one in the owner's AWS Organization, used only for release signing. The cost of one account: whoever takes it over, or the management account of the Organization, can use both keys, where a key kept offline would have stayed out of reach.
- **The current key.** Each plugin's release workflow holds no credential. It proves its repository and its protected environment to AWS through GitHub's identity federation, and may only ask KMS to sign with the current key.
- **The next key.** It is a second KMS key that the workflow's role may not use. It is used by hand at a rotation. Its policy names the project's owner alone, requires multi-factor authentication and denies the release role.
- **The set-up.** `docs/release-signing/` has the CloudFormation template of the account and the steps. The owner of both keys is the root user of that account and its administrator role `OrganizationAccountAccessRole`, which the Organization makes. The account has no other user. The owner takes the role through a profile of the AWS command line, so the set-up and a rotation need no console. Cost: whatever runs under the owner's user on that computer can manage the keys, and can make the release role trust another repository. Not chosen: the root user alone, with the role deleted. An IAM policy alone can give no right to a key, because a key policy decides whether IAM policies count ([AWS](https://docs.aws.amazon.com/kms/latest/developerguide/key-policies.html)), and both key policies name the root user, the administrator role and the release role alone. Not checked: whether AWS Resource Access Manager can share such a key from within the account. Candidate (not confirmed): the next key asks for multi-factor authentication for a signature and not for a change of its policy, because CloudFormation has to be able to make the key. Checked on December 29, 2026 with `iam:SimulateCustomPolicy`: the release role may sign with the current key, with SHA-384 over a whole message and in no other way, and may do nothing with the next key. The administrator role may manage the next key, and may sign with it only after a multi-factor sign-in. The simulator takes no root user, so that user's rights are not checked. The stack was made on December 29, 2026 with this template, and KMS took both policies. disco embeds the two public keys, in `internal/app/keys/`.
- **Two embedded keys.** The core embeds the current public key and the next one, so a key is retired by an ordinary core release.
- **Rotation.** A key is rotated only when needed: after suspected misuse, or to change the algorithm. The steps:
  1. Create a new next key.
  2. Release a core that embeds the old next key as current and the new one as next.
  3. Change the policy of the new current key: take out both denials and add the statement with which the release role signs. Take that statement out of the old key's policy. Point the variable `SIGNING_KEY` of the environment `release` at the new key.
  4. Release each plugin again, signed with it.
  5. Disable the retired key.
- **After a rotation.** A new core no longer trusts the retired key, so a plugin installed under it is refused at start until it is upgraded. The message names both causes that a signature of no trusted key can have, a changed manifest and a retired key, and the upgrade command. A core two rotations behind refuses newer plugin releases and says to upgrade the core.

**Toolchain.** Both `go.mod` files require Go 1.27. Release builds use one pinned Go version. Developers and CI may use a newer one. The cost is that a size or pruning regression can first show at release time.

Each `go.mod` also has a `toolchain` line that names a patch release. With `GOTOOLCHAIN` at `auto`, which is Go's default, a machine whose Go is older downloads that release, and a newer Go is used as it is. The line is a suggestion and not a floor: only the `go` line is enforced. The line is raised to the newest patch release, in a pull request of its own, when that release fixes a vulnerability. The sign is a `govulncheck` failure on a developer's machine that CI, which installs the newest patch release, does not show. Measured on December 12, 2026, on a machine whose installed Go is 1.24.4 and whose `GOTOOLCHAIN` is `go1.25.0+auto`:

- With `go 1.27.0` and no `toolchain` line, the build ran on Go 1.27.0. `govulncheck` v1.11.0 then counted 21 known vulnerabilities in what the two modules require, none of them called. Under Go 1.27.5 it counted none. Inferred: the 21 are in the standard library of Go 1.27.0, because neither module has a dependency.
- A `toolchain` line cannot leave out the patch version to mean the newest one. `toolchain go1.27` is accepted and selects Go 1.27.0.
- Go ignores the `toolchain` line of a module it imports, so the line in `plugin/go.mod` sets nothing for a plugin author. A throwaway module with `go 1.27.0` built on Go 1.27.0 while the module it imports named `toolchain go1.27.5`.
- Measured by a review agent, with Go toolchains already downloaded: with `GOTOOLCHAIN=local`, a module with the line built on Go 1.27.2 with no warning, and an older Go stopped with an error that names the `go` line.

**Dependencies.** `go.sum` pins every module. CI fails on a `govulncheck` finding, and on a licence outside MIT, BSD, 0BSD, ISC, Apache-2.0 and MPL-2.0. Two exceptions are named. The EPL-2.0 layout engine is allowed in 0.x, with a legal read needed before 1.0. SQLite's own code is in the public domain: the decided driver, `modernc.org/sqlite`, carries it (the module's `LICENSE-SQLITE` and section 1 of its `LICENSE-3RD-PARTY.md`). `make licences` reads the BSD `LICENSE` beside those files, and does not read them.

- **The licence check.** It is `go-licenses` ([go-licenses](https://github.com/google/go-licenses)), at the version the `Makefile` pins, and a part of `make check`. It covers each package that the code or the tests import, directly or through another package; a module that only a test imports must carry an allowed licence too. "BSD" in the list is BSD-2-Clause and BSD-3-Clause. 0BSD is the BSD Zero Clause License, and no other licence with BSD in its name is allowed.
  - Why 0BSD is allowed: it grants use, copying, change and distribution and sets no condition, not even that its notice is kept, so it asks less than every other licence in the list ([SPDX](https://spdx.org/licenses/0BSD.html)).
  - The tool names that licence `BSD-0-Clause`, and the `Makefile`'s list holds that name. Measured on December 21, 2026 with v2.0.1 and Go 1.27.5, on a throwaway copy of this repository with one command package that imported Betterleaks v1.10.1: the tool's `check` on that package, with the list and the `--ignore` of `make licences` and without `--include_tests`, failed with that name for `github.com/mikelolasagasti/xz` v1.0.1 ([LICENSE](https://github.com/mikelolasagasti/xz/blob/v1.0.1/LICENSE)), and passed with the name in the list. `go mod why` on that copy: Betterleaks' `sources` package imports `github.com/mholt/archives`, which imports that module. No module that disco links now has this licence.
- How the tool names a licence, read in the source of v2.0.1 (`licenses/find.go` and `licenses/library.go`): for each package it collects the files named like a licence, a README or a notice, from the package's folder up to the root of its module, and takes the first one in which it recognises a licence. It reads no other file for that package. With the flag that includes tests, it skips every package whose import path ends in `.test`.
- Measured on December 14, 2026 with v2.0.1 and Go 1.27.5, on the throwaway modules in `poc/licence-check-probe/` of the handoff folder: a module under LGPL-3.0 fails the check, also when only a test imports it. Modules under MPL-2.0 and BSD-3-Clause pass. A package of the module under test fails when that module has no licence file, which is why the check leaves out the packages below the root of disco's own module path: `plugin/` is a module with no licence file of its own.
- Four gaps. Measured the same day: the check passes a module under LGPL-3.0 that is imported only in a file for another operating system, because the tool reads the build for the machine it runs on. Measured by a review agent the same day: the same holds for a file for another architecture, a file behind a build tag, and a file for cgo switched the other way. It passes a module that holds an MIT licence file and a second file with the LGPL, and a module whose path ends in `.test`. Measured on December 21, 2026 with v2.0.1 on throwaway modules: it names a text by the licence that the text resembles, so it passes the MIT text with "for non-commercial purposes only" added to the grant, as `MIT`, and the 0BSD text with a like addition, as `BSD-0-Clause`. So the check does not replace reading a module's licence before adding it.
- Not built: the entry for the layout engine, which waits for the engine. Measured by a review agent: a dependency with no licence file fails the check.

### Self-update (parked)

This section holds a parked design. It is not part of the first release: 0.x has no self-update command, and Homebrew, the install script and `go install` upgrade the core. The design is kept so that it need not be worked out again. Candidate (not confirmed): everything below. None of it is built. The signature on the core's checksum file is parked with it, because this command is the only thing that would read it.

```text
disco self upgrade [--check] [--version VERSION]
```

The command replaces the running `disco` file with a newer release, after checking that release with the keys the running core embeds. `--check` reports the installed and the newest version and changes nothing. `--version` names a release, and is the only way to go to an older one. The verb is that of `disco upgrade`, which upgrades a plugin.

**It is plugin install with a different target.** Downloading over HTTPS, checking a signature against the two embedded keys, comparing a SHA-256, taking one executable out of an archive and putting a file in place by rename are all needed for plugins already. One internal package does them for both. The parts that are new: finding the core's own file, refusing where an upgrade would break an installation, and swapping a file that is running.

**Steps.** Each one must pass before the next starts.

1. **Find the file.** The path of the running executable, with symbolic links resolved.
2. **Refuse where it should not run.** The command never asks for more rights. It refuses in three cases:
   - A build that the release workflow did not make, such as one from `go install` or a local build. It carries no release marker, and a release would replace it with something else.
   - A file inside a Homebrew installation. Homebrew owns it, and the message says to use Homebrew.
   - A directory the user cannot write to. The message names the directory.
3. **Fetch the checksum file and its signature.** `SHA256SUMS` and `SHA256SUMS.sig`, from the latest core release, or from the release that `--version` names. Both are small, and a size cap bounds them.
4. **Verify the signature** against either embedded key, before anything in the file is parsed.
5. **Read the version from a signed name.** Exactly one line must name the archive for this platform, as `disco_<version>_<os>_<arch>.tar.gz`. The version comes from that name and from nowhere else. A version that is not higher than the running one is refused unless `--version` asked for it. `--check` stops here.
6. **Download the archive** to a temporary file in the directory of the executable, hashing as it is written and stopping at a size cap, then compare the SHA-256 with the signed line.
7. **Take out the executable** from the verified archive, into a new file beside the old one, and flush it to disk.
8. **Run the new file once**, asking only for its version and for the contract version it speaks. It must report the version of step 5. This catches a file that cannot run on this machine before the old one is gone. If an installed plugin speaks another major version of the contract, the command names that plugin and the command that upgrades it, and goes on.
9. **Swap.** Rename the new file over the old one and flush the directory. The process that is running keeps the old file open until it exits. Any failure before this step removes the temporary files and leaves the old file untouched.

**What it does not do.** No check in the background and no check by any other command. No upgrade of plugins, which have their own releases and their own command. No database migration: `db migrate` stays the only command that migrates. No Windows: the swap above is the Linux and macOS one.

**What it asks of a core release.**

- **The archive name carries the version**, as in `disco_1.4.0_linux_arm64.tar.gz`. The signed checksum file then ties a version to a digest. Without that, someone on the download path could serve an old, validly signed release as the newest one. The checksum file that each core release publishes is enough once names have this form.
- **Fixed names for the two files**, so that one address finds them. GitHub documents a link of the form `/releases/latest/download/<asset-name>` for an asset of the latest release ([GitHub](https://docs.github.com/en/repositories/releasing-projects-on-github/linking-to-releases), read second-hand on December 6, 2026).
- **Only a core release is marked latest.** GitHub marks each new release latest unless the release is created with `make_latest` set to false ([GitHub](https://docs.github.com/en/rest/releases/releases), read second-hand on December 6, 2026). Each plugin has a repository of its own, so the core's repository holds only core releases and nothing has to be set.
- **A release marker in the binary**, set by the release workflow at link time, for step 2.

**Key rotation.** A core one rotation behind verifies the new release, because it already trusts the next key. A core two rotations behind cannot: the command fails and says to install a release by hand and check it with `gh attestation verify`. `--version` can also step through a release signed with a key the old core still knows.

**What is left.**

- **The new core brings its own keys.** Whoever can sign a release replaces what the installation trusts, and runs with the user's cloud credentials. That is one person with the current key and control of the download path, or anyone who can publish a release. Plugin install has the same exposure.
- **A hidden release.** Someone on the download path can answer that nothing newer exists, or serve a release that is newer than the installed one and older than the newest. Nothing signed says which release is the latest. Closing this needs signed files that expire, as The Update Framework has, and that is not proposed.
- **No revocation.** A stolen key stays trusted by every core that has not upgraded. Not chosen: a signed revocation list, because it is more than the design needs.
- **macOS, not checked.** From memory and not verified: a signed executable must be replaced by a new file and a rename, never overwritten in place, or the system can kill it. Apple's page on updating software did not load on December 6, 2026. Inferred and not tested: a file that disco downloads itself carries no quarantine mark. Testing both on Apple silicon waits until disco is built for macOS.

**The alternative.** A core release could publish the same signed manifest as a plugin release, with the version and the contract version as fields. That is one format in place of two, and no version read from a file name. Not chosen, because each core release already publishes the checksum file, Homebrew and people already read that format, and parsing it is a few lines. The cost of the checksum file is that the archive's name becomes part of what is signed, so the name's form can never change loosely.

**Tests.** An altered archive, a signature from an unknown key, and an older signed release offered as the newest are each refused. A run killed at any step leaves a `disco` that still works. A file under Homebrew and a build without the release marker are refused. On Apple silicon the swapped file runs; that test waits until disco is built for macOS.

## Testing

This section lists the kinds of test and what each one guards.

- **Core.** A fake provider runs in-process. Golden tests for the change rules run twice. They run against `internal/change` alone, with no store, because that package holds no SQL. They also run through the `Store` conformance suite, which every backend must pass, so that what a backend stores and reads back gives the same changes. A second test rejects FOCUS synonyms in the schema.
- **Transports.** One conformance suite runs against every transport: ordering, concurrent streams, cancellation, backpressure, the record size cap, error codes, the complete claim, the record count and exit on stdin close. The transports are the in-process transport and JSON Lines. Candidate (not confirmed): the record count is checked by the tests of JSON Lines, against lines those tests write themselves, and not by the suite. The suite sees a transport only as a `Provider`, so it cannot hand the core a wrong count, and the in-process transport carries none. Another test walks the plugin module's types and rejects shapes protobuf cannot carry.
- **The crash test and the million-resource test.** Build step 1's check has both, built in `internal/endtoend`. The test binary is both the core and the plugin, each in a process of its own, as in the plugin host's tests.
  - Decided by the project owner:
    - The tiers. `make check` runs the crash test without the race detector. `make check-full` runs it with the race detector, and runs the million-resource test, which never runs with the race detector: with it, inferred and not measured, it would take more than an hour. The two runs of the full suite go on at once.
    - The crash test makes 200 kills, in four chains of 50 that run at once, each on a file of its own.
    - Its units hold 100 resources, not 300. Why: with the race detector a whole scan of six units of 300 took 2.74 seconds, and the test, then one chain, did not end within 10 minutes. Cost, inferred and not measured: a unit's commit is about a third as large, so a kill of the core is less likely to land inside a commit, which is the weakness that the test already has. The same size runs in `make check` without the race detector. Every broken build that failed the test with units of 300 failed it with units of 100, measured when a run could resume the scan before it.
    - The crash test sets `atexit_sleep_ms=0` in `GORACE` for the core and the plugin, so that each exits at once and not after the race detector's default wait of a second. A race found before the exit is already reported.
    - After each run the file passes `Store.Check`, and no unit is half-written, which is three checks. No resource has a first or last sighting, a deletion, a version or a change in a scan that has no outcome row for the resource's Sub Account and Region. Where the latest unit of a place is complete, the place holds exactly the resources that the fake provider yields, each last seen by that unit's scan. Where the latest unit of a place was tried once, as many resources are last seen by its scan as its row counts records.
    - Each run starts a new scan in the same file, and none resumes one. At the end of a chain, a scan that nothing kills ends with a complete unit in every place, and the stored inventory matches what the fake provider holds.
    - Flat means that each of the two scans of a million resources has a peak resident memory, `VmHWM` as Linux counts it, of at most 1.25 times that of the same two scans of 100,000 resources.
  - Measured on the development machine, which has 12 processors.
    - On December 23, 2026, figures with Betterleaks in the core, which no longer links it. A whole scan of the crash test, with the four chains running and counted from the moment the rules are loaded: about 0.07 seconds without the race detector and about 1.3 with it. The crash test took 14 to 16 seconds without the race detector in three runs and 138 with it in one, because each run's core first loads the rules. In one run of `make check-full`, which took 457 seconds while other tests ran beside it, the tests with the race detector took 272 seconds for `internal/endtoend`, and the run without it, which has the million-resource test, 448. The scans of a million resources peaked at 84.3 and 81.8 MB, against 79.6 and 78.8 MB for 100,000. Before the redactor they peaked at 36.3 and 35.0 MB, against 35.3 and 33.8 MB, as measured from December 16 to 19, 2026.
    - Broken builds, run the same day. Four failed the crash test in every run, three without the race detector and one with it: a store that writes a unit in two transactions, a core that records a cut stream as complete, a core that panics when its plugin dies, and a store that never takes a stale lock over, which fails a run that nothing killed. A core with a data race failed it with the race detector.
  - What the crash test does not catch, as run on December 20, 2026 without the race detector. A store with SQLite's journal turned off passed it. Inferred, not tested: a kill rarely lands inside a commit, and SQLite writes nothing of a unit of a few hundred records to the file before the commit. The test is of a crash of the process, not of a power cut. Nor does it catch a core that records a cut stream as complete and then tries the unit again, as run on December 23, 2026: the plugin is dead by then, so the second attempt fails and its outcome takes the place of the false one. Nor does it catch a second attempt at a unit that is written in two transactions: a store that did so passed it. Inferred: the only second attempts in the test are at units whose plugin has died, and those stage no record.
  - Candidate (not confirmed), all of what follows, but for the build tag, which is layout of the tests and no candidate.
  - How the test reads the check at the end of a chain. The run gives no error, its scan ends with a complete unit in each of the six places, and each of those places holds exactly the resources that the fake provider yields, each last seen by that scan. The test looks at no other place: the fake provider has none. It holds every run that nothing killed to the same check, and not only the last of a chain.
  - The build tag `full` marks the full suite. The crash test's file carries `!race || full`, and the million-resource test's `full && !race`. So a bare `go test -race ./...` builds neither.
  - The fake provider takes three options: `sub-accounts`, at most three, the account numbers that AWS keeps for documentation; `regions`; and `things`, the resources of each unit. With none it lists one Sub Account and one Region, and yields three resources a unit. It reads no other option.
  - A chain of the crash test runs the core on its file until 50 kills have landed, at most 200 runs. Each run starts a new scan of two Sub Accounts of three Regions, so six units. A random half of the runs has the core killed with SIGKILL at a random time of up to 1.25 times one whole scan. Both times count from the moment the core has started and has not yet opened the file, because a kill before that would test nothing. The other half has the plugin kill itself with SIGKILL as it is about to yield a record, after a random number of records of up to 1.25 times those of a whole scan. A kill lands when it ends the run before the run ends. The plugin counts records, not time. With kills of the plugin at random times, a broken core that records a cut stream as complete passed the test under the race detector; with kills at a random record, it failed. Inferred, not measured: the plugin yields a unit's records far faster than the core stores them, so a kill at a random time mostly came after it had yielded them all. The plugin kills itself so that the test never signals a process ID that may by then be another process's. Each run moves the core's clock on by `store.StaleAfter` and a minute, so that the scan locks which a killed core left behind are stale, and the next scan takes them over at once. One seed, in `DISCO_TEST_SEED`, makes the same random choices again in every chain. It does not make the same run again, since the time a kill takes to land is not the seed's.
  - The million-resource test scans a million resources twice, in ten units of 100,000, each scan in a core process of its own, and the scans it compares them with have ten units too. It also checks that each scan stored all its resources, in complete units.
  - A core whose plugin died ends by itself, with the exit code 0 or 1, and leaves its scan no longer `Running`. Any race report from the core or the plugin, killed or not, fails the test.
- **Generator.** Golden output per snapshot of the provider's API definitions, so a model update shows up as a reviewable diff in generated code.
- **Plugins.** A sandbox account per provider is scanned live by a command that is run by hand after each change to the plugin and before each release. A scheduled job for it comes after release 0.1. Pull-request CI tests the generated code on made-up data and needs no credentials. The live scan makes one resource that the scanning role may list but not describe. Nothing from the sandbox is recorded or committed. Not chosen: recorded responses replayed in CI. What they alone would test is small: the SDK's own decoding of real answers, which is the provider's code, and real quirks, which are pinned as made-up test cases. Their cost is a tool to rewrite them, stale files, a weekly pull request and sandbox data in a public repository. The cost of having none: a break that only real answers show is found when the live scan is next run. Each quirk a live scan finds becomes a made-up test case.
- **Learning from the sandbox.** The live sandbox scan scans an unchanged account twice to find volatile paths. Not built: matching property values against known IDs to propose reference paths. Both feed generated metadata.
- **Throughput.** Once the first real scans have set a budget, a benchmark on the fake provider guards records per second through redaction, diff and storage.
- **Canonical form.** Golden vectors for key order, numbers, nulls and list order, plus two generated tests. One applies a diff to the old document and expects the new one. The other returns the same resource in another order, with new volatile values, and expects the same hash. The vectors include `-0`, a number beyond a double's range and each input that Canonical form says the library refuses, so a Go release that changes the library's output fails here.
- **Sandbox mutations.** A script makes known changes between two live scans of the sandbox, and the expected change log is the golden file. The generator spike, a throwaway Python prototype in poc/generator-spike/ of the handoff folder, holds prototypes of this: `make_stack.py` writes a stack of 53 fixtures, `identity_fixtures.sh` renames, moves and re-creates resources between two scans, and `compare_runs.py` names the changes. A fixture is created only where it has no fixed monthly charge, and is deleted after the run.

**Speed of CI.** Pull-request CI is kept as fast as reasonably possible, and whoever adds or changes a check looks for the faster way to the same proof. There is no target and no limit. The measure is the time a developer waits. So checks may be spread over parallel jobs where a measurement shows that this shortens the wait by more than the start-up each job adds; the jobs together then run every part of the target that the event runs, `make check` or `make check-full`. No test has a short form. The tests run in two tiers: every pull request runs `make check`, and every push to main runs `make check-full`, which adds the crash test with the race detector and the scan of a million fake resources; "The crash test and the million-resource test", above, has the two. A failure of the full suite on main is looked into as a real defect, starting from the change just merged, and is fixed in the next pull request. Neither tier runs the tests that need the live sandbox, because they need credentials, or the tests that need a platform that disco is not yet built for. Measured on December 20, 2026 on the development machine, one run each, with warm caches: `make check` took 43 seconds and `make check-full` 344. Measured on December 19, 2026, when a run of the crash test could resume the scan before it, on a Ubicloud runner with 2 vCPUs, one run each, with the Go cache restored and no golangci-lint cache, from the times GitHub records for the run, its job and its steps. The pull request's run, [50519153803](https://github.com/icearp/disco/actions/runs/50519153803), took 126 seconds: its job ran for 110, and `make check` took 90 of them, the crash test 10. The run of the push to main, [50519414729](https://github.com/icearp/disco/actions/runs/50519414729), took 628 seconds: its job ran for 608, and `make check-full` took 584 of them. In it the tests of `internal/endtoend` took 475 seconds with the race detector, and 537 in the run without it, which goes on at the same time and has the crash test and the million-resource test. Measured on December 13, 2026 on the second attempt of CI run 49151241657 of this repository, a pull request on a Ubicloud runner, from the times GitHub records for the attempt, its job and its steps: the attempt took 41 seconds. The job waited 18 of them for a runner and ran for 21. `make check` took 2, with no test in the repository yet and both caches restored. Setting up Go took 9 and the checkout 1. The first attempt, with no cache to restore, took 67 seconds, of which `make check` took 24. One run was measured, so these figures show where the time goes and are not an average.

## Build order

This section gives the order in which the parts are built, what the first release contains, and the check each step must pass. The order proves the change semantics on a fake provider before any cloud code exists. Every step up to release 0.1 is built and tested for Linux on x86-64 only, and 0.1 is released for it alone. The other platforms in the Platforms decision come after 0.1, and no step is set for them.

1. **The plugin module, the wire protocol and the core, against a fake provider plugin.** Golden tests for the change rules run against `internal/change` alone and through the `Store` conformance suite, partial units first. Scan locks are proven here too, and so is the transport conformance suite. A schema test rejects synonyms for FOCUS terms.
2. **The command line, and the place for secret redaction.** Step 1 builds no command, so this step builds `cmd/disco` with the scan commands, and the tests that run each command a message prints. It puts a redactor before the hash and the store, which replaces nothing. No provider but the fake one exists before step 3.
3. **The generator and the AWS plugin, on six services:** IAM, EC2 and VPC, S3, RDS, Lambda and KMS.
   - The generator: measure how much of each collector is generated with no hand-written input, and turn every miss into a general rule or a declarative hint. A throwaway Python spike tested the generation rules on these six services against a sandbox account from December 3 to 12, 2026. It is in `poc/generator-spike/` of the handoff folder and written up in `docs/research/generator-spike.md`, and the Open questions section has its status.
   - The rule for provider-owned items that nothing refers to is built with EC2, and quotas with their collector, and not before the other services. Checked on December 26, 2026 in the plans of the six services: only EC2 has types that carry an owner and have no list filter.
   - `resource list` and `change list`, once the first service scans and before the other five. A scan can then be judged through disco, and not by reading the database.
   - The live sandbox scan, as a command that is run by hand.
   - The AWS plugin at depth for those services, from generated collectors, with relationships and Service Quotas.
   - Binary sizes are measured here, and each budget is set at that size plus 10%.
4. **Plugin install and upgrade, `doctor` and `coverage`.**
5. **The TUI.** Read-only browsing first, with the per-resource relationship diagram, then scan launch.
6. **Diagram export.** The diagram model, the plugin theme of colors and shapes, and the draw.io writer with its layout. Icons follow as an optional layer, then D2 as the second format.
7. **FOCUS import in the AWS plugin**, then `coverage --billed`.
8. **The AWS long tail, then Azure and Google Cloud.** Generated collectors cover the AWS tail. An AWS scan calls each service's own API directly, so neither Cloud Control nor an aggregating index is a scan source for AWS. The scan sources of Azure and Google Cloud are decided when each plugin starts. OCI, Cloudflare and DigitalOcean stay on the roadmap; their account mapping and collection sources are settled when each plugin starts.

**First release.** 0.1 is for Linux on x86-64 and is the command line only, on AWS. That is steps 1 to 4, so it has no FOCUS import, which is step 7. It also needs secret redaction: a scanner is chosen, and the redactor, the 8-bit checksum and `db redact` are built. Candidate (not confirmed): that has no step of its own, and comes at any point before the release. The TUI and diagram export, steps 5 and 6, come after 0.1, and so does the scheduled job for the live sandbox scan. Of the reading commands under CLI surface that steps 1 to 4 do not build, 0.1 also has `resource show` and `relationship list`: without them no command shows the relationships that a scan stores, or the older versions of a resource. The others come after 0.1. The two are built between step 4 and the release.

Each step is done when its check passes. The table is the bar each step must pass.

| Step | Done when |
| --- | --- |
| 1 | The golden tests for the change rules and the generated diff test pass through the `Store` conformance suite, and a store gives back the outputs of the canonical-form vectors byte for byte. The canonical-form vectors pass in `internal/canon`: the caller of a store makes the stored form there, and no store does. The golden tests for the change rules also pass against `internal/change` alone. The transport suite passes in-process and over JSON Lines. A stream that ends without the claim, or with a wrong record count, deletes nothing. A test kills the plugin and the core at random points, hundreds of times; each time the file passes the integrity check and shows no half-written unit, and a scan that nothing kills then ends complete in the same file, with the resources that the fake provider holds. A million fake resources scan twice in flat memory. |
| 2 | Each command that a message prints runs. A record passes the redactor before it is hashed and stored, and a scan warns that secrets are stored as they are. The core's size is measured and its budget set. |
| 3, the generator | On the six services, every Unproven row of the generation table is proven or replaced, no resource collector is written by hand, and every hint is of a kind listed under Expected hints and is used only where no general rule and no published provider metadata gives the fact. |
| 3, the plugin | In the sandbox, no unit ends `Failed` under the printed policy, and the one resource the role cannot describe does not stop its unit: the call is listed as unread. A second scan of the unchanged account logs no change to a resource. A quota whose usage moved may log Modified, since usage is content. A scripted run of creates, edits, deletes, a replacement, a tag change and a list reorder logs exactly the changes expected. Binary budgets are set. |
| 4 | A release installs from the network and from a file. An altered archive, an archive whose manifest signature does not verify, a plugin that speaks another major version of the contract, and a release with no manifest are each refused. So is another publisher's plugin, given as OWNER/REPO, unless unverified plugins are allowed. An installed plugin whose executable was replaced, and a plugin with no signed manifest, are each refused at start by default, and run after a warning when unverified plugins are allowed. An upgrade to an older plugin version is refused without the downgrade flag. The time to hash a plugin executable at start is measured. A plugin signed with a key the core does not embed is refused with a message that names the plugin upgrade command. `doctor` names a permission taken away from the sandbox role. `coverage` prints the AWS ratio. |
| 5 | Every action shows its CLI command, and a test runs each one. Browsing works while a scan writes. The diagram stays readable in an 80 × 24 terminal on the sandbox's hub, self-reference and mutual reference. |
| 6 | The sandbox's network neighborhood opens in draw.io with no overlapping nodes and no truncated label. Each of the 12 shapes has been opened once. File size and editor response are measured at 1,000 nodes. No cloud-supplied string is parsed as HTML. |
| 7 | A real AWS export imports, and `coverage --billed` names a resource planted where no collector reaches. |
| 8 | Step 3's checks pass on each new provider's sandbox. |
| Secret redaction, before release 0.1 | The scanner scans with the network unreachable. In a corpus of cloud-shaped JSON, every planted secret is redacted and no identifier is. `db redact` after a ruleset change logs no change, and leaves no planted secret in a stored version or a diff entry. |

`coverage` counts collector hints, entries in `Ordered` included. Theme hints are counted apart. There is no limit on either count.

## Open questions

The design decisions are settled and summarised under Decisions. This section lists what is left: proposals that nobody has confirmed, things that are not designed yet, things that are not verified or not measured, and the spikes and tasks that settle them. Each section also marks its own open points where they apply. The generator spike named here is a throwaway Python prototype in `poc/generator-spike/` of the handoff folder, written up in `docs/research/generator-spike.md`.

**Candidates (not confirmed).** Each is a proposal that is used in this doc and that nobody has confirmed. The names and signatures of Go packages, types, functions and errors under `internal/`, and the layout of the tests there, are not listed: the code records them, and each can change with no migration.

- [ ] **`MaxRecordBytes`.** 16 MiB is the proposed value. Measured on December 12, 2026 (`measure_saved_runs.py` in the spike's folder) on the 5,598 records of 86 types that the spike's sandbox scans saved, each taken as compact JSON of the listed item and the reads: the largest record is 158,343 bytes, an IAM managed policy, and the next is an RDS parameter group at 125,760 bytes. 16 MiB is about 100 times the largest. The sandbox is small, so this is a floor, and the limit is not set from it.
- [ ] **Four values of the store and the plugin host.** Proposed, and not measured: a wait of 30 seconds for a busy database, made of tries of 100 milliseconds, a read pool limit of 4, a drain time of 2 seconds after a plugin's exit, and an envelope allowance of 1 KiB on a line. Build step 1 measures the longest unit transaction and the connections a reader opens, for the first two.
- [ ] **What the change rules leave open.** The candidates after the change rules, under Scan and change semantics: that the rules ask the store record by record, where Storage and backends has them run over batched reads, rule 9 run with the unit and what "new" and "gone" mean, how a child with a unique ID follows a renamed or moved parent, how a child follows a replaced parent, what shows a replacement, how rule 8 finds the fields both schemas emit, a unit tried again, a ResourceId sent twice by one unit, and a resource replaced while its old unique ID turns up elsewhere, or renamed to the ResourceId of one that went.
- [ ] **What the store leaves open.** The candidates after Storage and backends, under Data model: that the store runs the change rules itself, inside its end of a unit; the four views: the columns that are null until their tables are built, and `HostProviderName`, which is the service provider until another host is written; `OwnerAccountName`, which the name of a scanned account does not replace yet; `CollectorId` as the collector of the current version; the two seen times as scan starts; a resource that exists as one with a current version; which resource an edge's target is where two service providers have its ResourceId, and the index `Resource_LiveId` or another order of the columns of `Resource_Live`; the details of an edge to a unique ID, with the index `Resource_LiveUniqueId`; the name a `ChangeLog` row shows, and its limit where one scan gives a resource two versions; the scope columns of `ChangeLog`; the schema version, which stays 1; the synonym test, the FOCUS column ID it gives for each name, that it reads columns only, and that `internal/focus` holds five FOCUS column IDs and no full list; a temporary table for a unit's records; a job for the writer goroutine per record; a transaction that begins without the caller's context; that `Close` waits for the write that is running; the wait for a busy database as tries of 100 milliseconds that the store counts up to 30 seconds; a file examined inside one read transaction; the steps of `Open` run in tries of the same kind, with a pause after a try that SQLite refused at once, so that an `Open` of a new file can wait three times 30 seconds; that `Open` gives up on a busy database also where the other process only reads; the start of a unit that is tried again; a ResourceId staged twice; records handed to the rules in the order of their ResourceIds; the records of a unit that is not `Complete`; where each change period starts, and the start of a scan where another unit saw the resource last; a SQLite file with no tables that counts as empty; the columns a kept record refreshes, and `ServiceName` that no scan overwrites; times stored to the second; `{}` for a record with no properties; the columns of `Scan`, `ScanUnit` and `CollectorSchema` and five indexes; an attempt after a complete one in the same scan, which is not designed; the read batch of 500; the `application_id`; the read-only examination of a file before the write connection opens it; and no write lock to open a database that has its schema; the scan locks: the columns of `ScanLock`, a heartbeat that is stale after 5 minutes, that a scan taken for dead loses every lock, that a unit is stored only while its scan holds the lock of its Sub Account, that a scan gets no lock of a Sub Account a later scan has written, and is told so before it is told of a holder, how a heartbeat gets ahead of the ends of units, which is not designed, and a row that a unit moves from another Sub Account, which is not designed either; the scan row: its columns, that `Lock` and `Heartbeat` set its heartbeat, that `BeginScan` marks the scans that died, that a scan which is heard of runs, and that the rest of the identity is not stored; what the findings of a check say, and that a damaged file which `Open` refuses gets no check.
- [ ] **What the rules of the canonical form leave open.** The candidates at the end of Canonical form, paths and diffs: the members that are always written, `Properties` as an object, numbers that are never decoded, what a volatile path removes, what an ordered path names, the edges of the path grammar, the order of a diff's entries, whole values, that a diff refuses a document for three faults of the hash form and checks nothing else of it, a document without `Unread`, text beside `Properties`, and the limit of 1,000 entries on an edit script.
- [ ] **Where the canonical JSON call runs.** Proposed: on `Properties` as the plugin sent it, before anything decodes it, and once more on the assembled document after redaction. The walk over a record's properties then takes them in stored form and returns them so. Canonical form has the measurements behind it.
- [ ] **How the core ends the unit of a record it refuses.** Proposed: the core cancels the request, and its own error decides the outcome, not the `Canceled` that the plugin then answers with. The refused record and any after it are not stored, and the refused record does not count as arrived, so a refused first record gives `Failed` and a later one `Partial`.
- [ ] **The JSON Lines lines the wire example does not show.** The candidate rules listed under Transports: the lines for `partitions`, `subAccounts`, `regions`, `checkPermissions`, `close` and `cancel`, the end line of a failed request, one session for each plugin process, a call on a session the core has closed, `plugin.ErrRecordCount`, an unknown op, where the text of an error goes, no call from inside a stream's loop, how the core reads an end line, a line that breaks the protocol, where the record count is tested, `Serve`, `Lookup` and `Register`, and what a plugin's `main` does with the error of `Serve`.
- [ ] **What a stream means where the design was silent.** The candidate rules listed under Transports: how a record's size is measured, a record after the complete claim, a pointer to a record, a nil record and a record of another type, errors across a transport and `ErrorCode`, a hang-up, and the form of the in-process transport and of the conformance suite.
- [ ] **A derived ID with an empty part.** Proposed: the encoder in the `plugin` module refuses an empty ResourceType and an empty parent ResourceId with an error, and the plugin ends that unit's stream. Inferred: with an empty parent, the children of two parents would get one ResourceId. An empty key, and an empty value of a key field, are allowed. Not decided: whether an empty or a repeated field name is refused, and whether the key fields are put in a fixed order; the encoder accepts such names and keeps the order it is given. Not designed: a part that is not valid UTF-8, which is part of the item "A record that cannot be stored".
- [ ] **A changed ResourceId rule.** Proposed: the generator stops when the ResourceId rule of a type that already ships changes, until someone accepts the change by name. Left open until it first happens. Part 4 of Provider plugin code structure has the context.
- [ ] **File names in the generator's diagram** (part 2 of Provider plugin code structure). The names of single files in a plugin's layout may also still change when the code is written.
- [ ] **Regions that refuse where they mean unsupported.** Measured on December 26, 2026: in ap-northeast-3 the list calls of Lambda's code signing configurations and of S3's Storage Lens configurations and groups answer with an access error to an identity that the other 16 Regions let through. The three units are `Denied`, and the scan says each time that it could not read them. Only the text of one error says that the Region is the cause. Not decided: whether a hint should mark such a type and Region.
- [ ] **Diagrams.** The preferred layout engine (ELK through elk-go), the "Suggested for" column of the shape table, a key that switches the TUI diagram between boxes and tree, and the details of icon delivery. Diagram export marks each.
- [ ] **What the core asks of a plugin release.** The candidates under Plugin verification, in Threat model and release integrity.
- [ ] **How the commands for plugins behave.** The candidates under The commands for plugins, in CLI surface.
- [ ] **Self-update.** The whole parked design under Self-update (parked).

**Not designed.**

- [ ] **FOCUS 1.5.** The names in this design were read from FOCUS 1.4, and `internal/focus/` is described as holding FOCUS 1.4 column IDs. FOCUS 1.5 was published on December 3, 2026. Not read: what 1.5 changes for the terms this design uses, apart from `AvailabilityZone`. To decide: whether the design moves to 1.5.
- [ ] **The platforms after 0.1.** No build step is set for Linux on ARM64, macOS on ARM64 or Windows on x86-64. Nothing is designed for Windows. Among the parts that assume Linux or macOS: the XDG paths, the file mode 0600 on the database, a plugin's process group, and the swap of a running executable in the parked self-update. Not checked: the rest of the design for such parts, and the SQLite driver on each of the three. Not designed: where a CI job for macOS or Windows runs. Every CI job runs on a Ubicloud runner, and Ubicloud's quickstart names "Native x64 and arm64 Linux runners" only ([Ubicloud](https://www.ubicloud.com/docs/github-actions-integration/quickstart), read second-hand on December 14, 2026). Not verified: that Ubicloud has no runner for the other two.
- [ ] **Exit codes for a kill and a panic.** CLI surface gives codes 0 to 5 and 130, and none for a run that is killed or that panics.
- [ ] **The outcome of a unit while the database stays busy.** A unit whose write could not start ends `Failed`, and its outcome row is part of that same write. Not designed: how the outcome is recorded while the database stays busy.
- [ ] **Writers that `db migrate` does not shut out.** Its scan-lock check does not cover a command that holds no scan lock, such as `db prune` or `db redact`, or a process that read the schema version before the migration and writes after it. Candidate (not confirmed), under What the store leaves open: a heartbeat counts as fresh for 5 minutes. Inferred: a heartbeat write waits behind a unit that is waiting for a busy database, because the write pool has one connection, so that age must exceed the wait.
- [ ] **The contract version of the first release.** The contract module's first tag is `plugin/v0.1.0`, and by the Contract version decision the contract version stays 0.1 until disco's own first release. The examples in this doc show `1.0`. Not designed: which contract version that release carries. Not built: the `go.work` file that CI makes to test a contract change that is not tagged yet. Until it is, a change to the contract and the core's use of it are two pull requests, with the tag between them.
- [ ] **What the host leaves open.** The candidates under Transports: that the context of a plugin's start bounds the start only, and that a plugin whose first line breaks the protocol is killed at once; the plugin's environment; that the host makes the stdin pipe and holds it open until `Close`; the caller's writer for stderr, that the host reads apart from it and reads on when it fails, and that `Close` waits for it without a bound; the context of `Close`, whose end kills the group at once; an exit wait of 5 seconds, not measured, which is for the exit alone; an error for a stderr not read to its end within the drain time; that the host learns of an exit without collecting it, that `Close` collects it, that the host sends no kill from then on, and that it kills a plugin it cannot watch; that a plugin which left its group is killed as one process; the direct requirement of `golang.org/x/sys`, and that the package builds for Linux only; that a process a plugin left behind lives on unless a kill comes before `Close` has collected the exit; when `Done` says that a plugin has exited. Not built: the kill of a plugin whose line broke the protocol after the start, and the restart of a plugin.
- [ ] **Three gaps at the plugin's pipes and in `db migrate`.** How long the host waits for a plugin to exit after closing its stdin, before it kills the plugin's group. The cap for a line that is not a record, where the candidate under Transports is the cap on a record line. Whether the safe copy is made with `VACUUM INTO` or with SQLite's backup API.
- [ ] **Quotas.** The candidates of rule 4 under "Rules beyond the engine", of the four views under "What the store leaves open", and of "The limits" under CLI surface: a quota as a row of `Resource`; that only `Modified` is logged of one; a collector with no resource type, and at most one of each Level; the list of services; the second collector for the quotas of the whole account; usage only from a metric whose statistic is `Maximum`, from the last 15 minutes; what ends the unit; the order and the columns of the list, and a limit of zero that counts as used up.
- [ ] **What the engine leaves open.** The candidates under Unit outcomes, in Scan and change semantics: which faults leave a unit with no outcome row, a stream that breaks the contract of `Collect` among them; that a unit whose write could not start has no outcome row for that attempt; that the engine makes the stored form and the content hash; that a stream with no claim and no error is `Failed` also after records; the refusal of a record with no ResourceId and of a record of another Sub Account; what the error of an outcome row holds, and that the provider's text is kept out of it; that a cancelled unit is ended in the store, and that a staging which the store gives up with the context's error or with its cause is the end of the stream; the unit time-out as the longest wait of the unit's read loop, with zero or less for none, and that the clocks of all the units of a scan that have not ended stand while a record of any of them is staged; and the planning of a scan: which catalogs the core refuses, how the four narrowing flags combine, that a Sub Account which has none of the Regions named keeps the collectors that run once in a Sub Account, that the collectors a selected one runs after are added from other services too, that a service is matched letter for letter, that a value which selects nothing is an error, that a failing call of the session ends the planning, the `Regions` call too where only collectors that run once in a Sub Account are selected, and which scopes are refused; and the running of a scan: the limit on units in flight, for which less than one is one, when a scan gives an error, that a parent unit gave a parent when it staged a record, the outcome row of a unit that is not run, that the core does not take a complete claim from a unit that ran under a unit which was not complete, what the second pass runs, which plans are refused; that a scan takes the scan locks of its units' Sub Accounts and gives them up when it ends, a heartbeat each minute, a busy heartbeat left out, and any other failure of a heartbeat as the end of the scan. Not designed: the exit code of a scan whose units all ended and whose locks could not be given up; how a heartbeat gets ahead of the ends of units; whether a unit that could not be complete under a unit which is not tried again should be tried again itself, as it is today; whether a unit that ended for good in the first pass, as a `Denied` child does, should run again when a parent's retry lists more; whether the engine should tell a scan that was cut short from one whose context ended after its last unit, both of which give the context's error today; whether `--service` should also accept the billed name that an import gave a resource; a scan whose plan has no unit, as where the provider returns no Sub Account, or no Region and every collector runs in each Region, for which the plan is an empty list and no error today; what the core does with a Sub Account whose `PartitionId` is not the partition it was listed under; a record whose Region is not its unit's, or whose ResourceType is none of its collector's, which the engine stores today and which no later unit then reads as deleted, because a unit looks for missing resources in its own scope; where the text of a provider's error goes; a record that reads as deleted because the read that would have named it was refused, which part 6 of Provider plugin code structure describes; whether a catalog entry is checked whole before a scan starts; what the engine does when the store, while its database stays busy, also fails to drop the unit's staged records, which today reads as a busy database alone; whether the clocks of a scan's units should stand, as they do today, also for units that share no pipe. Not built: the kill and restart of a plugin that stops answering.
- [ ] **The crash test and the million-resource test.** The candidates under Testing: how the test reads the check at the end of a chain; the fake provider's three options; the core killed at a random time or the plugin killing itself at a random record, until the kills have landed; the clock moved on past `store.StaleAfter`; what a core whose plugin died must do; and ten units of 100,000 resources.
- [ ] **What `coverage` and `doctor` leave open.** The candidates under CLI surface, at What `coverage` prints and The checks of `doctor`, and that the generator stops at a type that nothing accounts for.
- [ ] **What the use cases leave open.** The candidates under Operations, after Scans that were cut short: that a request is stored as JSON in the scan row, provider options included; that a scan which got no lock ends `Interrupted`; that a scan under `--wait` has no row while it waits, finds its places before it waits, leaves an `Interrupted` row where another scan took the lock first, and reports that row when it is interrupted after that; that a unit is told of only when its last end is known, and a unit the scan did not come to is not told of; that a scan which was cut short has a summary too; that a scanner with no SHA-256 of its plugin's executable starts nothing; and, for the start of a plugin, the form of a key, the refusal of a plugin that gives another key or no readable contract version, that a refused plugin is killed with its process group, that a file is replaced unnoticed between the reading of its SHA-256 and the start, that what is no executable file is refused before it is opened and that one which cannot be read is refused, that an error shows the plugin's description redacted, the level `Warn` for what a plugin writes to stderr, and the codes and the lines of it that are left out. Also the points there that say of `disco scan start` what is built and not decided, and those under CLI surface that say it of the commands that read scans, and the ones at Configuration.
- [ ] **A record that cannot be stored.** What of the library's error text a message or a log may show: it quotes a member name, a path into the document and bytes of a string, which are the account's own text. A line that does not decode at all, such as one whose `Properties` holds a number with a leading zero or is nested too deep: no `id` can be read from it. Only the over-long line has a decided rule, and the candidate under Transports treats a line that is not JSON the same way. The fields beside `Properties`: the line decoder repairs a duplicate name or invalid text in them with no error. Whether the `plugin` module checks a record before it sends one, as it does for size.
- [ ] **The exit code when the user quits the TUI.** In the TUI, `ctrl+c` is a key and sends no signal. Whether quitting with it counts as an interrupted run is decided at build step 5.
- [ ] **Where logs go while the TUI runs.** Operations sends logs to stderr. While `disco tui` runs, stderr is the same terminal, so a log line would corrupt the screen. Bubble Tea's README says to log to a file for that reason ([Charm](https://github.com/charmbracelet/bubbletea), read second-hand on December 12, 2026). To be decided at build step 5. The choices seen so far: a log file by default with mode 0600, a file only when a flag asks for one, or a log view inside the TUI.
- [ ] **Jobs with credentials on Ubicloud runners.** Not checked: what the permission `administration: write` lets Ubicloud's GitHub app do in a repository. That such a job gets the token of GitHub's identity federation is measured, under Provenance.
- [ ] **Release signing in AWS KMS.** The role the release workflows assume and how it trusts GitHub's identity federation. With one repository per plugin, the role has to name each plugin's repository. Inferred: the core's repository needs no access to the keys, because a core release is not signed with them.
- [ ] **The private store for generator inputs.** It holds the copies of the inputs that have no version upstream: the IAM Service Reference files and the CloudFormation schemas. Part 1 of Provider plugin code structure has the rule.
- [ ] **Counts for a dropped record.** Confirm the candidate in part 6 of Provider plugin code structure: a record that the core drops at the end of a scan, under the in-use rule, counts as a record of its unit and in no count of changes.
- [ ] **`Fields` in a shape that contains itself.** Where the list of paths stops.
- [ ] **Reference paths of the AWS plugin.** Confirm the naming rule and its known limit under Reference paths, in part 3 of Provider plugin code structure, and that the ID which alone fills a type's ARN format is its unique ID. Not tried: a transit gateway attachment that AWS lists to two accounts. Each scan puts its own account in the ARN, so the two records share one unique ID, and a link by it stays short where both accounts are in one database.
- [ ] **Relationship types beyond `References`.** Every edge is `References` for now. Types that say more, or that imply a direction, are designed later. Measured on December 10, 2026 for that work: this doc defines neither `Contains` nor `AttachedTo`, diagrams need containment to draw nesting, and the best rule without hints sorted 57 of 71 hand-labelled references correctly, so a rule alone does not do it. The relationship work in the predecessor tool, icearp/disco-cli, is possible inspiration and not the model. `docs/research/relationship-types.md` holds the measurements and a summary of what that tool's typing cost; the detailed review of that private repository is in the handoff folder, read second-hand apart from four citations that were checked.
- [ ] **Where shared generator code lives.** Nothing is shared between providers until a second provider shows what is common. Part 8 of Provider plugin code structure lists the choices.
- [ ] **A child with no unique ID under a renamed parent.** It follows by its type and name, and that is not built. The first recorded type that needs it settles whether a child of a moved parent follows the same way, and what its name is where it has an ID of the provider's own or a key that names the parent. What the change rules leave open, under Scan and change semantics, has the measurement.
- [ ] **A child whose parent has another scope.** The generator stops on one. No plan of the six services needs the rule.
- [ ] **A plugin that scans from an aggregating index.** Which schema it publishes for change rule 8, and the rule for a lagging source that would take the unused number 7.
- [ ] **Null members for a provider other than AWS.** The core keeps a null member that a plugin sends. The AWS plugin never sends one. Whether another provider's plugin sends them, and what that costs in false changes, is open.
- [ ] **Sorting the error codes of calls about one resource.** On the six services, sort the codes into not configured, denied or gone, and stream-ending, and count the hints that takes. The models cannot do it alone: they declare no errors for EC2 or for S3's 24 `GetBucket` calls. The rule that a snapshot which is not found is no error relies on this sorting. Telling gone from not configured is built, by whether a later read is answered. It cannot tell for the last read of a plan. That is the one named after the type, where the type has one. Measured on December 26, 2026 on three S3 buckets: no setting that a bucket lacks is listed as unread. Measured on the same day on 14 Lambda resources of ten types: none is listed as unread. No web function, runtime or capacity provider was among them. Measured on December 26, 2026: KMS answers the rotation status of one RSA_2048 key and one HMAC_256 key, enabled and then pending deletion, with false and no error. It sends the empty value of a tag as empty text.
- [ ] **Ordered lists of the AWS plugin.** Seven lists of four types are named, in the row `ordered` under Expected hints. Not tested live: the routing rules, the two of the container and the two of RDS. To do: confirm for these that AWS returns them in a stable order, because a list that comes back in another order each time would log a `Modified` that nobody made. Reviewed on December 26, 2026: in the six namespaces, the lists that CloudFormation marks as ordered and those it leaves unmarked. Its mark is no rule, because it stands on sets too, such as the methods of a CORS rule. Most lists are sets, have a priority or a number in each element, or cannot be changed after they are made. One is left open: the DNS servers of a Client VPN endpoint, of which it has up to two. AWS's console numbers them ([AWS](https://docs.aws.amazon.com/vpn/latest/clientvpn-admin/cvpn-working-endpoint-create.html), read on December 26, 2026), and no page of AWS that was read says that the order counts. So another order of them is not logged. Measured on December 12, 2026 on the saved sandbox scans, comparing each list of the same resource from one scan to the next where its elements were the same: of 149 list paths, in 6,495 comparisons, 2 came back in another order. Both are the same list, the Service principals in an IAM role's trust policy, once in the listed item and once in the read of the role, in 9 of 21 comparisons each. It is a set, so sorting it for the hash is right. Not checked: whether the saved scans hold any of the lists named above.
- [ ] **Volatile paths.** The hints were found by reading the API models of the six services and by scans of a sandbox, so a value that moves by itself in a type the sandbox does not hold can be missing. It then shows as a `Modified` change that nobody made. Not covered on purpose: `LastStatusChange` of a VPN tunnel, because the tunnel's own status changed.

**Not verified or not measured.**

- [ ] **Concurrency in a large account.** The default is set from a sandbox that is almost empty, as "API pressure" under Operations says. Not measured: how AWS throttles, and how the SDK's retries behave, in an account whose units make many calls; and how slow one call at a time is for a type with many reads per resource.
- [ ] **Crash safety, to prove in build step 1.** Reported from SQLite's documentation and not tested: with `synchronous=NORMAL` a power cut cannot corrupt the file. Inferred, not tested: the same holds on macOS with a full sync only at checkpoints; that one is not for build step 1, and waits until disco is built for macOS. That a change to `user_version` rolls back with its transaction, which the migration design relies on, has no test in the repository: it did on `modernc.org/sqlite` v1.56.0, and on the pinned v1.64.0 on December 15, 2026 (`poc/store-host-probes/step1/driver` in the handoff folder). Not checked: the pure-Go driver's default sync level on Linux, and its issue tracker.
- [ ] **The temporary file of staged records.** A unit's records wait in a temporary table until the unit ends, and What the store leaves open, under Data model, has the measurement: with `TMPDIR` not set, SQLite kept it in `/var/tmp`, in a file of mode 0600 with no name. The records are as sensitive as the database. Decided: disco keeps the file in the folder that holds the database. Candidate (not confirmed): it does so with `SQLITE_TMPDIR`, which a user can set to another folder. Not measured: how large that file grows for a unit of a million real records.
- [ ] **A unit that holds the write lock longer than the busy wait.** Inferred from one measurement, under What the store leaves open: a unit of a million small records holds the write lock for about 39 seconds, so one of about 770,000 reaches the 30 seconds that another scan waits. That scan's unit then ends `Failed` as busy, and is tried again at the end of its scan. Measured on December 26, 2026: the largest unit of the sandbox had 2,059 records. Candidate (not confirmed): the wait stays 30 seconds, and units stay one transaction, until a real account has such a unit.
- [ ] **The policies of the signing keys.** To test before a rotation: whether AWS sees a multi-factor sign-in where the owner signs with the next key. Candidate (not confirmed): the next key asks for that sign-in for a signature alone. "Signing key", under Threat model and release integrity, has the reason.
- [ ] **Store and plugin host, to prove in build step 1.** Not tested: a plugin's helper that prompts on the terminal from a process group of its own, and that an interrupt typed at the terminal reaches the core alone. Not measured: the migration order on the driver version the project pins, the cost of foreign-key enforcement per row, and the time `foreign_key_check` takes on a large file. Also not measured, and not for build step 1: the plugin pipes on any system but Linux, which wait until disco is built for another platform. The programs behind this design's store and plugin-host measurements of December 13, 2026 are throwaway Go and Python programs in `poc/store-host-probes/` of the handoff folder.
- [ ] **Secret redaction, before release 0.1.** Choose the scanner. Decide whether an identifier that it takes for a secret is accepted, which the check under Build order does not allow. `db redact` on the branch `feature/db-redact` can miss a stored secret with no warning, for one where a plugin renames a collector and declares a new secret path. With Betterleaks: confirm that only a match on the whole value counts in the second form a value is scanned in, under "How a text value is redacted". Confirm that the SHA-256 of a scan's rules covers the version of Betterleaks. Confirm the two points marked there for a declared secret path: what happens to a text that holds a marker, and that `null` and an empty text stay inside an object or a list. Decide whether the lines Betterleaks logs itself pass through disco's log, and what `whydeadcode` checks on the core with pruning off.
- [ ] **The core's size check.** Confirm that it builds for linux/amd64 on every machine and runs in `make check`, under Binary size.
- [ ] **`whydeadcode` in CI.** Run by hand on December 26, 2026 on `cmd/disco` and on `disco-aws`: pruning is on in both. The same run on a small program with `text/template` named what switched pruning off, so the tool does find it. Not built: the check in CI. The size budgets catch the same fault today. Measured the same day with a package added that uses `text/template`: `cmd/disco` is 10,698,912 bytes and `disco-aws` 33,235,104, and both were over their budgets of that day.
- [ ] **What a scan that redacts nothing shows.** Confirm when the warning is printed, and the null `RulesSHA256`, under Secret redaction. Confirm that redaction has no build step of its own, under Build order.
- [ ] **Plugin trust.** Not checked: a review's report that macOS blocks a browser download of a binary that is not notarized and does not block one fetched by `curl` or a Homebrew formula. `docs/research/plugin-signing.md` has the review.
- [ ] **KMS signing keys.** A key costs 1 USD a month ([AWS](https://aws.amazon.com/kms/pricing/), read second-hand on December 27, 2026). Not read: the NSA advisory of December 2026, whose site refused the download. Not measured: binary size with an ECDSA P-384 check. Put off by choice: a second, post-quantum signature with ML-DSA.
- [ ] **Deny-list of secret reads.** Empty for the six services. Not checked: services beyond the six, where the second class gets its first entries. An example of that class is `secretsmanager:GetSecretValue`; that `DescribeSecret` already shows a change is from memory. Not tested against a real resource: the reads `ec2:DescribeInstanceAttribute` and `lambda:GetLayerVersion`, because the sandbox holds no instance and no layer.
- [ ] **Deny-list of reads that write.** Empty for the six services. Measured on December 12, 2026: a sandbox scan in us-east-1 made 207 calls under 166 plans. In the scan's 42 seconds CloudTrail's event history logged 227 read-only events for that session and no event that it marks as not read-only, from that session or from anyone else. Limits: one account and one Region, management events only, and a read that writes only in some state of the account would not show. For other services, two entries are known, both from December 3, 2026. `redshift-serverless:GetExpressConfiguration` is measured in a sandbox: it creates the Redshift service-linked role, so it is called only when that role already exists. `controltower:ListLandingZones` is from its documentation only, which says it "also creates an ARN"; it has no role to check and is never called. The measurements are in `docs/research/cloudcontrol-poc.md`.
- [ ] **Generator spike, status.** Measured at 03:24 UTC on December 7, 2026, in a full fixture run: 166 plans ran, 62 types returned a resource, every one of them has an ARN or a whole child identifier, and the two refusals were the two expected. Buckets were listed per Region, the Multi-Region Access Point was found from both Regions through us-west-2, 21 AWS-managed policies were kept and marked, and the read of a network connector answered. Plans have been added and changed since that run, for example by the hints and reads added on December 12, 2026. Not recorded: a full fixture run after it.
- [ ] **Generator spike, not tested against a real resource.** The local gateway route and the SQL standby instance; the reads planned for Lambda runtimes; two announcements over one transit gateway peering; which transit gateway attachment types support NAT; whether the versions and aliases of a Lambda runtime carry policies; whether any other planned call needs an IAM action that is not its own name; and Smithy models in place of botocore's.
- [ ] **The `RevisionId` of a Lambda function's own policy.** Measured on December 12, 2026 with a fixture that was deleted afterwards: it stayed the same when the function's description changed, the function's own `RevisionId` changed, and the two were different values before and after. One function, one change.
- [ ] **The account's own custom RDS engine versions.** No filter of `rds:DescribeDBEngineVersions` returns only them (checked on December 6, 2026). The spike keeps an engine version only when it carries `DBEngineVersionArn`, by a hint. Measured that day: none of the 1,631 versions AWS offers in us-east-1 has the field. Not measured: an own version, because the sandbox has none. AWS's sample outputs show the field on a customer's version, and show that `DBEngineMediaType` is not a safe mark ([AWS](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/custom-viewing-sqlserver.html), read second-hand on December 6, 2026). The hint stays, marked not proven, and no version is made to test it. The first scan of an account that has a custom engine version proves or disproves it.
- [ ] **Known AWS accounts.** Not verified: whether the four accounts seen on network interfaces are AWS's. A search on December 10, 2026 found no page that says so. Inferred from public test data of two open-source projects, read that day: two of the four fill the same field in unrelated customers' accounts in us-east-1, one on instances that CloudFormation launched and one on transit gateway interfaces, which fits an account that AWS runs. Nothing was found for the other two. Not done: a new scan under the list's current pin. Tested on made-up records only: a scanned account's name winning over a name in the list.
- [ ] **Generator and plugin, not measured or not tried.** Not tried: the generated test that fills every member of each SDK answer type. Not measured: the size of the generated code, and how long a live sandbox scan takes as a job. Not checked: whether the Go SDK plans to drop endpoints.json, and what RDS means by `SnapshotAvailabilityZone`.
- [ ] **Record size.** A few kilobytes of JSON per resource is the planning figure. Measured on December 12, 2026 on the 5,598 saved sandbox records, each as compact JSON of the listed item and the reads, before redaction: the median is 973 bytes, the mean 3,369 and the 99th percentile 103,487. So the figure holds on average, and the tail is policy documents and parameter groups. Not measured: an account that is not a sandbox.
- [ ] **Canonical form.** The prototype that checked the rules ran with null members dropped. It has not been run again with nulls kept, which is the rule now. The spike's saved sandbox scans could not test it either: they hold no null in 5,598 records, because botocore, which the spike uses, drops a null member when it parses an answer (read in `botocore/parsers.py` at the pinned version).
- [ ] **`ServiceName` before an import.** Measure how closely API model service titles match the billing ServiceName in a real FOCUS export.
- [ ] **`Moved`.** No AWS case has been found, so the change type is checked on made-up records only.
- [ ] **Derived ID.** Test the grammar on a provider other than AWS.

**Spikes for diagrams.**

- [ ] **Layout.** Try elk-go against Graphviz in WebAssembly and a plain nested grid on real inventories. Both engines are EPL-licensed. That is allowed in 0.x, and a legal read is needed before 1.0.
- [ ] **draw.io export.** Measure file size and editor responsiveness at 1,000 nodes, confirm that labels lay out well as plain text, without `html=1`, and find out how draw.io treats shape data.
- [ ] **Shapes.** Open every shape of the set in draw.io, and settle the default table from category names to shapes.
- [ ] **Icons, after the first release with diagrams.** Get a legal read on embedding provider icons in a plugin, pin the data URI form draw.io accepts, measure the providers' icon package sizes, and measure how many ResourceTypes of the six AWS services match a file in AWS's icon package by name. The flags `--icons` and `--icons-from` are designed then.

**Parked.**

- [ ] **Self-update.** The command, and the signature on the core's checksum file. Self-update (parked) keeps the design, with its own unchecked points on macOS.
- [ ] **Keyed lists.** Choose how a list gets its key member, so that a change inside an element shows as a path. After 0.1.
- [ ] **A second transport.** Revisit protobuf over gRPC when third-party plugins want generated stubs, or if measured scans spend a real share of their time on the wire.

## Sources

Every link the body cites, by topic. The last group holds links that fit no topic above. A date in brackets is the day a page was read, where the doc depends on its wording at that time.

**FOCUS**

- [FOCUS releases on GitHub](https://github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS_Spec/releases) (read on December 12, 2026)
- [FinOps Foundation: Introducing FOCUS 1.4](https://www.finops.org/insights/introducing-focus-1-4/)
- [FOCUS specification, the page without a version](https://focus.finops.org/focus-specification/)
- [FOCUS 1.4: Host Provider Name](https://focus.finops.org/docs/specification/v1-4/columns/cost-and-usage/host-provider-name/)
- [FOCUS 1.4: participating entity examples](https://focus.finops.org/docs/specification/v1-4/sections/appendix/participating-entity-identification/)
- [FOCUS 1.1: grouping constructs appendix](https://focus.finops.org/docs/specification/v1-1/sections/appendix/grouping-constructs-for-resources-and-or-services/)
- [FOCUS 1.5: the AvailabilityZone column](https://github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS_Spec/blob/v1.5/specification/datasets/cost_and_usage/columns/availabilityzone.md) (read on December 11, 2026)
- [Microsoft: convert cost data to FOCUS](https://learn.microsoft.com/cloud-computing/finops/focus/convert)
- [AWS: FOCUS 1.2 with AWS columns](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-focus-1-2-aws.md)
- [AWS: Amazon VPC codes in billing and usage reports](https://docs.aws.amazon.com/vpc/latest/userguide/vpc-billing-usage-reports.md)

**AWS API definitions and metadata**

- [AWS: account identifiers](https://docs.aws.amazon.com/accounts/latest/reference/manage-acct-identifiers.html) (read second-hand on December 12, 2026)
- [AWS: introducing AWS API models](https://aws.amazon.com/blogs/aws/introducing-aws-api-models-and-publicly-available-resources-for-aws-api-definitions)
- [AWS API models on GitHub](https://github.com/aws/api-models-aws)
- [AWS SDK for Go v2: the Smithy models and endpoints.json, at the tag release-2026-12-09](https://github.com/aws/aws-sdk-go-v2/tree/release-2026-12-09/codegen) (read on December 10, 2026)
- [AWS: service reference information](https://docs.aws.amazon.com/service-authorization/latest/reference/service-reference.html)
- [AWS: SDK operation to action mapping](https://aws.amazon.com/about-aws/whats-new/2025/11/aws-service-reference-information-sdk-operation-action-mapping)
- [AWS: CloudFormation resource type schema](https://docs.aws.amazon.com/cloudformation-cli/latest/userguide/resource-type-schema.html)
- [AWS: CloudFormation resource provider schemas](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/resource-type-schemas.html)
- [terraform-provider-awscc: CloudFormation schema mirror](https://github.com/hashicorp/terraform-provider-awscc)
- [AWS CDK: awscdk-service-spec](https://github.com/cdklabs/awscdk-service-spec)
- [AWS: Capabilities by Region datasets in Amazon S3](https://aws.amazon.com/blogs/storage/building-automated-aws-regional-availability-checks-with-amazon-s3)
- [AWS Systems Manager: public parameters for global infrastructure](https://docs.aws.amazon.com/systems-manager/latest/userguide/parameter-store-public-parameters-global-infrastructure.html)
- [AWS Resource Explorer: supported resource types](https://docs.aws.amazon.com/resource-explorer/latest/userguide/supported-resource-types.html)
- [AWS Resource Explorer: ResourceCount](https://docs.aws.amazon.com/resource-explorer/latest/apireference/API_ResourceCount.html)
- [AWS CloudFormation: IaC generator](https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/generate-IaC.html)
- [AWS Labs: aws-config-resource-schema](https://github.com/awslabs/aws-config-resource-schema)
- [AWS CLI](https://github.com/aws/aws-cli)
- [botocore](https://github.com/boto/botocore)
- [boto3](https://github.com/boto/boto3)
- [Boto3: Amazon S3 bucket CORS configuration](https://boto3.readthedocs.io/guide/s3-example-configuring-buckets.html)
- [iam-dataset](https://github.com/iann0036/iam-dataset)
- [Cloud Copilot: iam-data](https://www.npmjs.com/package/@cloud-copilot/iam-data)
- [Cloud Custodian](https://github.com/cloud-custodian/cloud-custodian)
- [Terraform AWS provider: names data](https://github.com/hashicorp/terraform-provider-aws/blob/main/names/data/names_data.hcl)
- [aws-arn](https://github.com/gabrielsoltz/aws-arn)
- [AWS managed policy reference: ReadOnlyAccess](https://docs.aws.amazon.com/aws-managed-policy/latest/reference/ReadOnlyAccess.html) (read on December 10, 2026)
- [AWS STS: common errors](https://docs.aws.amazon.com/STS/latest/APIReference/CommonErrors.html)
- [AWS: ExpiredToken errors](https://aws.amazon.com/premiumsupport/knowledge-center/ec2-expired-token/)
- [AWS: testing CORS](https://docs.aws.amazon.com/AmazonS3/latest/userguide/testing-cors.html)

**AWS terms for the generator's inputs.** Read second-hand on December 12, 2026.

- [AWS Site Terms](https://aws.amazon.com/terms/) (last updated June 4, 2025)
- [AWS Intellectual Property License](https://aws.amazon.com/legal/aws-ip-license-terms/) (last updated October 27, 2025)

**Other providers**

- [Google AIP-217: unreachable resources](https://google.aip.dev/217)
- [Microsoft: Azure Resource Graph overview](https://learn.microsoft.com/azure/governance/resource-graph/overview)
- [Microsoft: working with large Azure resource data sets](https://learn.microsoft.com/azure/governance/resource-graph/concepts/work-with-data)

**Go, binary size and libraries**

- [Go: release history and support policy](https://go.dev/doc/devel/release) (read December 12, 2026)
- [Go: package os/exec](https://pkg.go.dev/os/exec) (Go 1.27.5, read with `go doc` on December 12, 2026)
- [Go: package os](https://pkg.go.dev/os) (as above)
- [Go: package os/signal](https://pkg.go.dev/os/signal) (as above)
- [Bubble Tea](https://github.com/charmbracelet/bubbletea)
- [TinyGo: packages supported](https://tinygo.org/lang-support/stdlib)
- [whydeadcode](https://github.com/aarzilli/whydeadcode)
- [cobra pull request 1956](https://github.com/spf13/cobra/pull/1956)
- [awesome-go: Standard CLI](https://awesome-go.com/standard-cli/) (read December 16, 2026)
- [grpc-go pull request 6954](https://github.com/grpc/grpc-go/pull/6954)
- [grpc-go v1.80.0: default receive limit](https://github.com/grpc/grpc-go/blob/v1.80.0/server.go)
- [protobuf-go v1.36.11: Struct stores numbers as doubles](https://github.com/protocolbuffers/protobuf-go/blob/v1.36.11/types/known/structpb/struct.pb.go)
- [HashiCorp go-plugin: internals](https://github.com/hashicorp/go-plugin/blob/main/docs/internals.md)
- [HashiCorp go-plugin on pkg.go.dev](https://pkg.go.dev/github.com/hashicorp/go-plugin)
- [Go blog: package names](https://go.dev/blog/package-names)
- [Betterleaks](https://github.com/betterleaks/betterleaks)
- [Gitleaks](https://github.com/gitleaks/gitleaks)
- [Charm: v2 announcement](https://charm.land/blog/v2/)
- [Lip Gloss v2.0.0](https://github.com/charmbracelet/lipgloss/releases/tag/v2.0.0)

**Storage, canonical form and paths**

- [modernc.org/sqlite on pkg.go.dev](https://pkg.go.dev/modernc.org/sqlite)
- [SQLite: PRAGMA statements (`synchronous`, `checkpoint_fullfsync`, `integrity_check`)](https://www.sqlite.org/pragma.html)
- [SQLite: Write-Ahead Logging](https://www.sqlite.org/wal.html)
- [SQLite: result codes (`SQLITE_BUSY_SNAPSHOT`)](https://www.sqlite.org/rescode.html#busy_snapshot) (read December 12, 2026)
- [SQLite: foreign key support](https://www.sqlite.org/foreignkeys.html) (read December 12, 2026)
- [RFC 8785: JSON Canonicalization Scheme](https://www.rfc-editor.org/rfc/rfc8785)
- [Go 1.27 release notes](https://go.dev/doc/go1.27) (read second-hand on December 13, 2026)
- [Go package encoding/json/jsontext](https://pkg.go.dev/encoding/json/jsontext) (read second-hand on December 13, 2026)
- [RFC 8259: the JSON data interchange format](https://rfc-editor.org/rfc/rfc8259)
- [JMESPath specification](https://jmespath.org/specification.html)
- [AWS CLI: filtering output](https://docs.aws.amazon.com/cli/latest/userguide/cli-usage-filter.html)
- [Azure CLI: querying command output](https://learn.microsoft.com/cli/azure/query-az-cli2)

**Diagrams**

- [draw.io: generating diagram files](https://www.drawio.com/docs/reference/diagram-generation/)
- [draw.io: style reference](https://www.drawio.com/docs/reference/diagram-generation/style-reference/)
- [draw.io: shape data](https://www.drawio.com/docs/manual/shapes/shape-data/)
- [draw.io: the .drawio file format](https://www.drawio.com/docs/reference/file-format/)
- [draw.io: style compression](https://www.drawio.com/docs/reference/style-compression/)
- [draw.io: style embedded SVG images](https://www.drawio.com/docs/manual/styles/svg-css-variables/)
- [draw.io: create and edit complex custom shapes](https://drawio.com/doc/faq/shape-complex-create-edit)
- [Lucid: import files into Lucidchart](https://help.lucid.co/hc/en-us/articles/16389149809428)
- [AWS: Workload Discovery features](https://docs.aws.amazon.com/solutions/latest/workload-discovery-on-aws/features-and-benefits.html)
- [D2: exports](https://d2lang.com/tour/exports/)
- [D2: icons](https://d2lang.com/tour/icons/)
- [D2: shapes](https://d2lang.com/tour/shapes/)
- [D2 release v0.8.2](https://github.com/d2lang/d2/releases/tag/v0.8.2)
- [D2 release v0.9.0](https://github.com/d2lang/d2/releases/tag/v0.9.0)
- [D2 is non-profit](https://d2lang.com/blog/d2-non-profit/)
- [elk-go](https://github.com/d2lang/elk-go)
- [go-graphviz](https://pkg.go.dev/github.com/goccy/go-graphviz)
- [gogv](https://github.com/ekalinin/gogv)
- [mermaid-ascii](https://github.com/AlexanderGrooff/mermaid-ascii)
- [Eclipse Public License 2.0](https://www.eclipse.org/org/documents/epl-2.0/EPL-2.0.pdf)
- [AWS Labs: AWS icons for PlantUML](https://github.com/awslabs/aws-icons-for-plantuml)
- [AWS Labs: diagram-as-code](https://github.com/awslabs/diagram-as-code)
- [Structurizr themes](https://docs.structurizr.com/ui/diagrams/themes)
- [Powerpipe: graph and category](https://powerpipe.io/docs/powerpipe-hcl/graph)
- [AWS architecture icons](https://aws.amazon.com/architecture/icons)
- [Microsoft: Azure architecture icons](https://learn.microsoft.com/en-us/azure/architecture/icons/)
- [Google Cloud icons](https://cloud.google.com/icons)

**Release integrity and plugin trust**

- [GitHub: artifact attestations](https://docs.github.com/en/actions/concepts/security/artifact-attestations)
- [GitHub: verifying attestations offline](https://docs.github.com/en/enterprise-cloud@latest/actions/how-tos/secure-your-work/use-artifact-attestations/verify-attestations-offline)
- [GitHub CLI: gh attestation verify](https://cli.github.com/manual/gh_attestation_verify)
- [GitHub: linking to releases](https://docs.github.com/en/repositories/releasing-projects-on-github/linking-to-releases)
- [GitHub: REST API endpoints for releases](https://docs.github.com/en/rest/releases/releases)
- [sigstore-go](https://github.com/sigstore/sigstore-go), the library measured for `docs/research/plugin-signing.md`
- [OpenSSH: commit that makes ECDSA with a 384-bit curve the default key type](https://github.com/openssh/openssh-portable/commit/5b63da24d393ec5f08ec4371e09b692fc86587a8)
- [Network World: report on the NSA advisory of December 2026](https://www.networkworld.com/article/4256431/nsa-urges-immediate-post-quantum-shift-after-ai-labs-report-cryptography-breakthroughs-2.html)
- [AWS KMS: key spec reference](https://docs.aws.amazon.com/kms/latest/developerguide/symm-asymm-choose-key-spec.html) (from a search summary on December 6, 2026; the page itself was not opened)

**How other tools verify plugins.** Read second-hand on December 6, 2026, for the survey under Plugin verification.

- [Terraform: provider package authentication, source](https://raw.githubusercontent.com/hashicorp/terraform/main/internal/getproviders/package_authentication.go)
- [HashiCorp go-plugin: client, source](https://raw.githubusercontent.com/hashicorp/go-plugin/main/client.go)
- [GitHub CLI: extension manager, source](https://raw.githubusercontent.com/cli/cli/trunk/pkg/cmd/extension/manager.go)
- [Kubernetes: kubectl plugins](https://kubernetes.io/docs/tasks/extend-kubectl/kubectl-plugins/)
- [Packer: installing plugins](https://developer.hashicorp.com/packer/docs/plugins/install)
- [krew: plugin manifest](https://krew.sigs.k8s.io/docs/developer-guide/plugin-manifest/)
- [Helm: plugins](https://helm.sh/docs/topics/plugins/)

**Also cited in the body**

- [Ubicloud: pricing](https://www.ubicloud.com/docs/about/pricing) (read second-hand on December 13, 2026)
- [Ubicloud: security of its GitHub Actions runners](https://www.ubicloud.com/docs/github-actions-integration/security) (read second-hand on December 14, 2026)
- [Ubicloud: GitHub Actions quickstart](https://www.ubicloud.com/docs/github-actions-integration/quickstart) (read second-hand on December 14, 2026)
- [GitHub: OpenID Connect](https://docs.github.com/en/actions/concepts/security/openid-connect) (read second-hand on December 14, 2026)
- [go-licenses](https://github.com/google/go-licenses)
- [FOCUS 1.4: the ResourceId column](https://focus.finops.org/docs/specification/v1-4/columns/cost-and-usage/resource-id)
- [AWS: the Service Reference](https://servicereference.us-east-1.amazonaws.com/)
- [AWS SDK for Go v2: tags](https://github.com/aws/aws-sdk-go-v2/tags)
- [npm: @aws-cdk/aws-service-spec](https://www.npmjs.com/package/@aws-cdk/aws-service-spec)
- [AWS EC2: instance user data](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-add-user-data.html) (read second-hand on December 12, 2026)
- [AWS RDS Custom for SQL Server: viewing engine versions](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/custom-viewing-sqlserver.html) (read second-hand on December 6, 2026)
- [AWS Lambda: publishing versions on managed instances](https://docs.aws.amazon.com/lambda/latest/dg/lambda-managed-instances-version-publishing.html)
- [AWS FPGA: CLI commands, at a pinned commit](https://github.com/aws/aws-fpga/blob/e023d3b325a1c2215f30a16d7865322daa820929/hdk/docs/AWS_CLI_FPGA_Commands.md)
- [fwdcloudsec: known_aws_accounts](https://github.com/fwdcloudsec/known_aws_accounts), its [accounts.yaml at a pinned commit](https://github.com/fwdcloudsec/known_aws_accounts/blob/226d4f276a8269436ae2b53b5276c99063ea9ff3/accounts.yaml), issues [92](https://github.com/fwdcloudsec/known_aws_accounts/issues/92) and [93](https://github.com/fwdcloudsec/known_aws_accounts/issues/93), and pull requests [94](https://github.com/fwdcloudsec/known_aws_accounts/pull/94) and [95](https://github.com/fwdcloudsec/known_aws_accounts/pull/95)
- [Azure: REST API specifications](https://github.com/Azure/azure-rest-api-specs)
- [Azure Resource Manager: Resources, List](https://learn.microsoft.com/en-us/rest/api/resources/resources/list)
- [Azure Resource Manager templates: the resourceId function](https://learn.microsoft.com/en-us/azure/azure-resource-manager/templates/template-functions-resource#resourceid)
- [Google: API Discovery Service](https://developers.google.com/discovery/v1/getting_started)
- [Go modules reference: workspaces](https://go.dev/ref/mod#workspaces)
- [Go: the marker for generated code](https://go.dev/s/generatedcode)
- [SQLite: PRAGMA synchronous](https://www.sqlite.org/pragma.html#pragma_synchronous)
- [SQLite: PRAGMA checkpoint_fullfsync](https://www.sqlite.org/pragma.html#pragma_checkpoint_fullfsync)
