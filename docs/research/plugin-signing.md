# Plugin signing: what verifying a Sigstore attestation inside the core costs

Measured on December 6, 2026. The question was whether the core should verify a plugin's
GitHub artifact attestation itself, with the `sigstore-go` library, now that plugins are
released apart from the core and the core can no longer carry their checksums.

**Result.** It costs too much for the core. The user decided the same day: the core
verifies a signed manifest that each plugin release publishes, with an Ed25519 public key
the core embeds. Every archive still carries a GitHub attestation, checked outside the
core with `gh attestation verify`.

## What was built

`poc/sigstore-size/` holds four small programs. Each downloads an archive over HTTPS and
checks it in a different way. Nothing was run: the programs were only built and measured,
so no signature was verified against a real bundle.

| Program | What it checks |
| --- | --- |
| `cmd/base` | The archive's SHA-256 against a digest on the command line. No signature |
| `cmd/ed25519` | An Ed25519 signature over a JSON index, then the archive's SHA-256 against the index. Standard library only |
| `cmd/sigstore` | A Sigstore bundle for the archive's digest with `sigstore-go`, against a trusted root read from a file |
| `cmd/sigstoretuf` | The same, with the trusted root fetched over TUF, which is `sigstore-go`'s default |

Inputs: `sigstore-go` v1.4.1, which requires Go 1.27, so the builds used Go 1.27.0
(`go.mod` and `go.sum` pin the rest). Build: `CGO_ENABLED=0`, `-trimpath`,
`-ldflags "-s -w"`. Run it again with `sh measure.sh OUT_DIR` from `poc/sigstore-size/`.

## Measured

Size of each stripped binary, in bytes:

| Program | linux/amd64 | linux/arm64 | darwin/arm64 |
| --- | --- | --- | --- |
| `base` | 5,882,016 | 5,439,648 | 5,595,570 |
| `ed25519` | 6,631,584 | 6,095,008 | 6,268,498 |
| `sigstore` | 18,600,096 | 17,432,736 | 18,032,210 |
| `sigstoretuf` | 18,919,584 | 17,760,416 | 18,322,706 |

- Sigstore verification adds 12,718,080 bytes to the baseline on linux/amd64.
- Built with the `grpcnotrace` tag, `sigstore` is 13,299,872 bytes on linux/amd64, which
  is 7,417,856 over the baseline. The tag is gRPC's switch for leaving out its tracing.
- Packages linked (`go list -deps`): `base` 191, `ed25519` 200, `sigstore` 559,
  `sigstoretuf` 559. Reading the trusted root from a file does not remove the TUF client
  from the import graph: both Sigstore programs link the same 559 packages.
- The Sigstore programs link `text/template` and `html/template`, which the architecture
  doc bans from every binary. They still do with `grpcnotrace`.
- `reflect.Value.Method` and `reflect.Value.MethodByName` are in the symbol table of both
  Sigstore programs and of neither other program. The Go linker stops pruning unused
  exported methods once either is reachable. This is a proxy: I did not measure how much
  pruning the real core would lose.
- The modules that bring the most packages into `sigstore` are gRPC, protobuf,
  `sigstore/rekor`, `go-openapi`, certificate-transparency-go and OpenTelemetry.

Not measured: the real core, which does not exist yet. The 0.7 MB the `ed25519` program
adds is mostly `encoding/json` (inferred from the package lists; the core links a JSON
decoder for the wire protocol anyway).

## From a research pass, not checked by me

A subagent read the pages below on December 6, 2026 through a fetch tool that summarises.
I did not open them myself, so treat each line as reported.

- A verifier must establish the signing time, validate the certificate chain to the Fulcio
  root, check the certificate transparency proof, compare the certificate's identity with
  policy, check the transparency log entry, verify the signature over the payload, and find
  the artifact's digest among the statement's subjects
  ([Sigstore client spec](https://raw.githubusercontent.com/sigstore/architecture-docs/main/client-spec.md)).
  `sigstore-go` does these when asked through options
  ([sigstore-go](https://raw.githubusercontent.com/sigstore/sigstore-go/main/docs/verification.md)).
- `sigstore-go` does not compare GitHub's own certificate claims, such as the source
  repository. `gh` adds that comparison in its own code
  ([GitHub CLI source](https://raw.githubusercontent.com/cli/cli/trunk/pkg/cmd/attestation/verification/extensions.go)).
- A trusted root kept in a file has no built-in expiry, but GitHub says its signing
  instance rotates keys "a few times per year", so an old root stops verifying newer
  signatures ([GitHub](https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations/verifying-attestations-offline)).
- Public repositories use the Sigstore public-good instance and its transparency log.
  Private repositories use GitHub's own instance, with signed timestamps and no log
  ([GitHub](https://docs.github.com/en/actions/concepts/security/artifact-attestations)).
- How other tools verify what they install: Terraform providers ship `SHA256SUMS` with a
  GPG signature ([HashiCorp](https://developer.hashicorp.com/terraform/registry/providers/publishing));
  `gh` extensions are installed with no checksum or signature check
  ([GitHub CLI source](https://raw.githubusercontent.com/cli/cli/trunk/pkg/cmd/extension/manager.go));
  krew checks a SHA-256 from its index and no signature
  ([krew](https://krew.sigs.k8s.io/docs/developer-guide/plugin-manifest/)).

## What the decision leaves open

These were my proposals when this section was written. The user answered each on
December 6, 2026; see the last section of this file. The answer on `doctor` differs from
the proposal: it does not run `gh`.

Not solved by a signed manifest per release: an attacker who controls the download path
can hide a newer release, because nothing signed says which release is the latest. A
stolen signing key signs anything until a core release retires it, and no public log
shows the misuse. The attestation on each archive is the public record that a signed
manifest lacks.

## Adversarial review of the trust design, December 6, 2026

The user asked whether an industry standard exists for trust between a core and its
plugins, whether this design aligns, and whether it is over-built, given two requirements:
sign the core, and identify third-party plugins so that the core can warn or deny. A
subagent was briefed to attack the design. It read some sources directly (Terraform's
`package_authentication.go`, krew's security notice, Docker CLI's plugin metadata,
Tailscale's `distsign`, Go's Mach-O linker code) and the rest through a fetch tool that
summarises. I did not open the pages myself. The review decided nothing; what the user
decided from it is in the last section.

**No standard exists.** Reported practice falls in four groups:

| Practice | Who |
| --- | --- |
| No verification | `gh` extensions ([source](https://raw.githubusercontent.com/cli/cli/trunk/pkg/cmd/extension/manager.go)); kubectl plugins on `PATH` ([Kubernetes](https://kubernetes.io/docs/tasks/extend-kubectl/kubectl-plugins/)); Docker CLI plugins, which declare their own vendor ([source](https://raw.githubusercontent.com/docker/cli/master/cli-plugins/metadata/metadata.go)) |
| A pinned checksum | Packer ([HashiCorp](https://developer.hashicorp.com/packer/docs/plugins/install)); Homebrew formulae ([Homebrew](https://docs.brew.sh/Homebrew-Security-and-Supply-Chain)); krew |
| A signature checked against a key the host holds, with tiers | Terraform: "signed by HashiCorp", "signed by a HashiCorp partner", "self-signed" ([source](https://raw.githubusercontent.com/hashicorp/terraform/main/internal/getproviders/package_authentication.go)); Helm 4 plugins ([Helm](https://helm.sh/docs/topics/plugins/)); Tailscale's updater, with Ed25519 roots compiled in ([source](https://raw.githubusercontent.com/tailscale/tailscale/main/clientupdate/distsign/distsign.go)) |
| Sigstore checked by the client | aqua and Homebrew, both by running `gh` ([aqua](https://aquaproj.github.io/docs/reference/security/github-artifact-attestations/), [Homebrew](https://docs.brew.sh/Manpage)); mise, natively in Rust |

This design is in the third group, which is above the median for CLI plugin hosts.

**Faults it found in the design:**

- The manifest carries the SHA-256 of each archive, not of the executable inside. Nothing
  signed can therefore be checked when a plugin is started, so the core cannot tell a
  first-party plugin from a replaced one after install.
- If the "next" key's private half sits in the same CI environment as the current one, a
  theft takes both, and the rotation protects nothing.
- A key held by the release workflow adds nothing against a compromise of that workflow,
  which is also what defeats the attestation. What the key adds over an HTTPS download
  from the project's own release is a check on offline files, and a first-party test that
  does not depend on where the file came from.
- Reported incidents in which a CI-held signing key was exposed: a vendor's GPG key through
  the Codecov uploader ([HashiCorp](https://discuss.hashicorp.com/t/hcsec-2021-12-codecov-security-event-and-hashicorp-gpg-key-exposure/23512)),
  and secrets through the tj-actions compromise ([CISA](https://www.cisa.gov/news-events/alerts/2025/03/18/supply-chain-compromise-third-party-tj-actionschanged-files-cve-2025-30066-and-reviewdogaction)).
  Holding the key as an Actions secret is still what HashiCorp tells provider authors to do
  ([HashiCorp](https://developer.hashicorp.com/terraform/registry/providers/publishing)).
- No lighter Sigstore verifier in Go was found. That is an absence, not a proof.

**Checking at start has precedent.** Terraform compares a cached provider with its lock
file's hashes, and HashiCorp's go-plugin checks a checksum in `Start()`
([source](https://raw.githubusercontent.com/hashicorp/go-plugin/main/client.go)). `gh`,
krew and kubectl never check.

**Signing the core, as reported.** On Apple silicon every binary needs a signature, and the
Go linker embeds an ad-hoc one. A download by `curl` or a Homebrew formula is not
quarantined, so Gatekeeper does not block it; a browser download is blocked unless the
binary is notarized under an Apple Developer ID. Homebrew enforces a formula's SHA-256
with no action by the user; its attestation check is opt-in. The macOS quarantine claim
came from a search summary, the weakest kind of source here.

**Limit of any check at start.** Someone who can write to the plugin folder as the user
can also replace the core or its settings. The check identifies a plugin; it is not a
defence against a local attacker.

## Decided on December 6, 2026, after the review

The user answered seven questions. The architecture doc holds the result in its second
decisions table, in System shape, in Security and in Operations.

| Topic | Decision |
| --- | --- |
| A plugin the core cannot verify | Refused unless the user opts in. The non-goal "Run third-party plugins" is removed |
| How to opt in | One setting for all plugins, `deny` or `warn`, default `deny`. A flag or an environment variable can override it for one run |
| First-party | One rule: the core itself verified the plugin's signed manifest against a public key the core embeds. A plugin never declares itself first-party. No partner grade, no keys of other publishers |
| What is signed | The per-release manifest also lists the SHA-256 of each platform's executable |
| When it is checked | At install, and at every plugin start. The core keeps the manifest and its signature beside the installed plugin |
| Signing the core | Each core release publishes a checksum file, and the attestation on each archive stays. The user first chose to sign the file with the Ed25519 key, then parked the signature (see the next section). macOS notarization was offered and not chosen |
| Next key | Its private half is kept offline, outside GitHub, until rotation |

The user asked whether the plugin binary itself could be signed. It can, in three forms: a
signed manifest that lists the executable's SHA-256, a detached signature file per
executable, or a signature embedded in the executable. The user chose the first. A
signature always covers a hash of the file, so the first form signs the binary.

**A cost the user accepted.** With one setting for all plugins, `warn` also lets a
first-party plugin whose executable was replaced run, with only the warning. The option
that avoided this, a list of plugin names allowed to run unverified, was offered and not
chosen.

**My proposals at the time,** each answered later on December 6, 2026 (see the last
section): the setting's names, which the user replaced with a yes-or-no setting; one
warning line naming the plugin at each start; a refusal message that names the plugin,
the reason and the setting; the file name `SHA256SUMS`.

**Not measured:** the time to hash a plugin executable at each start. The doc's build
order makes it a check in step 4.

## Trimmed later on December 6, 2026

The user asked for a self-update command and then for a certificate revocation list,
and then asked whether the whole design was over-built. My answer was that those two
additions were, and that the rest was proportionate. The user decided:

| Topic | Decision |
| --- | --- |
| Self-update command | Parked. 0.x has none; Homebrew, the install script and `go install` upgrade the core. The design stays in the doc, under Security, as a proposal |
| Signature on the core's checksum file | Parked with it, because that command is the only thing that would read it. The file is still published, unsigned |
| Revocation list | Dropped. A stolen key is withdrawn by a core release that leaves it out; a bad release is deleted and superseded |
| Key rotation and installed plugins | Accepted: a plugin installed under a retired key fails the check at start on a newer core and is refused until upgraded. The message names the upgrade command |
| Everything else | Kept as decided, including the offline next key |

The rotation fault was mine to find earlier: I recommended the check at every start
without noticing that a rotation makes it fail for plugins already installed.

Stated from memory in the question and not checked: that `gh`, `kubectl` and `terraform`
have no self-update command.

## Algorithm and key custody changed, December 6, 2026

Everything above that says Ed25519, a workflow secret or an offline next key describes
the design before this section. The size figures were measured with an Ed25519 check and
are not re-measured.

The user decided:

| Topic | Decision |
| --- | --- |
| Signature | ECDSA with the NIST P-384 curve and SHA-384, in place of Ed25519 |
| Post-quantum | Not now. P-384 with ML-DSA-87, both required, was offered and not chosen. A later core release can require a second signature |
| Current key | An AWS KMS key. The release workflow holds no secret and reaches it through GitHub's identity federation |
| Next key | A second KMS key in the same AWS account, which the release workflow's role may not use |

The user's reasons: compliance rules that name NIST curves, key services that hold such
keys, and guidance published in the week before.

**What I read myself.** The OpenSSH commit
[5b63da2](https://github.com/openssh/openssh-portable/commit/5b63da24d393ec5f08ec4371e09b692fc86587a8)
of December 3, 2026: it changes `DEFAULT_KEY_TYPE_NAME` in `ssh-keygen.c` from `ed25519`
to `ecdsa` and `DEFAULT_BITS_ECDSA` from 256 to 384. Its message gives no reason. And the
Go 1.27.0 toolchain on this machine: `go doc crypto/mldsa` describes an ML-DSA package in
the standard library.

**What I did not read.** The NSA advisory "Immediate Actions to Push Toward Post-Quantum":
its site answered 403 to two attempts. A subagent read four news reports through a fetch
tool that summarises. As they report it:

- The advisory tells owners, operators and vendors of National Security Systems to flag
  "elliptic curves other than P-384 or P-521 for ECDH or ECDSA, EdDSA"
  ([Network World](https://www.networkworld.com/article/4256431/nsa-urges-immediate-post-quantum-shift-after-ai-labs-report-cryptography-breakthroughs-2.html)).
  Another report words the item without EdDSA
  ([Cyble](https://cyble.com/blog/post-quantum-cryptography-after-the-nsa-warning/)).
- NSA named neither the companies that disclosed findings nor the algorithms affected.
  One cryptographer reads the list as meaning 256-bit curves are broken or much weaker on
  ordinary computers; NSA has not confirmed that, and no attack is published (both
  reports).
- A separate set of papers of November 30, 2026 describes a theoretical quantum attack on
  the mathematics behind ML-DSA; independent cryptographers reported no practical break
  ([eWeek](https://www.eweek.com/news/nsa-post-quantum-cryptography-migration/), Cyble).
- A joint government statement says the advances are no immediate and widespread threat
  (Network World).

**My earlier answer was out of date.** I told the user that the strength of the curve did
not matter and that nobody breaks either curve. That came from what I knew up to mid-2026.

**Not post-quantum.** P-384 answers the reported weakness of 256-bit curves. A quantum
computer breaks it as it breaks Ed25519.

**From search summaries, pages not opened.** AWS KMS lists P-384, Ed25519 and ML-DSA
signing key specs
([AWS](https://docs.aws.amazon.com/kms/latest/developerguide/symm-asymm-choose-key-spec.html)).
A hardware-token vendor has ML-DSA only in a beta programme
([Yubico](https://www.yubico.com/pqc-beta-program)).

**The cost of one AWS account.** Whoever takes over the account can use both keys. The
separation that remains is between the release workflow and the next key.

**Not designed or checked:** the AWS account, the role and its trust in GitHub's identity
federation, the key policies, the signing step, the cost per key, and that KMS returns a
signature in the ASN.1 DER form that Go verifies (from memory). `poc/sigstore-size/` still
builds an Ed25519 variant and has no ECDSA one.

## The remaining details, answered on December 6, 2026

The user asked to be asked every open question. These answers concern plugin trust and
releases. The architecture doc holds them in its second decisions table.

| Topic | Decision |
| --- | --- |
| AWS account for the keys | A new account, used only for release signing |
| Who may use the next key | The user alone, named in the key's policy, with multi-factor authentication. The policy denies the release role |
| When a key is rotated | Only when needed: after suspected misuse, or to change the algorithm. No schedule |
| Rotation steps | Create a new next key; release a core that embeds the old next key as current and the new one as next; point the release role at the new current key; release each plugin again; disable the retired key. A core two rotations behind refuses newer plugin releases and says to upgrade the core |
| Repositories | One per plugin, such as `icearp/disco-aws`. I recommended one repository with tag prefixes; the user chose otherwise |
| Opting in to unverified plugins | A yes-or-no setting, off by default: `plugins.allow-unverified` in `config.toml`, `--allow-unverified-plugins`, `DISCO_ALLOW_UNVERIFIED_PLUGINS`. It replaces `deny` and `warn`. One warning line names the plugin at each start; a refusal names the plugin, the reason and the setting |
| Manifest | `manifest.json` and `manifest.json.sig`, as release assets and beside the installed plugin. Fields: `Name`, `Version`, `ContractVersion`, and `Archives` with `OS`, `Arch`, `FileName`, `SHA256` and `ExecutableSHA256` per platform. The signature covers the exact bytes of `manifest.json` |
| Downgrade | Refused, unless `--allow-downgrade` is given with a named version |
| `doctor` | Does not run `gh`. It lists each installed plugin with its version and verification state, and prints the `gh attestation verify` line |
| Contract version | Two numbers, MAJOR.MINOR, in `ContractVersion`. The contract package is a Go module of its own in the core's repository, `github.com/icearp/disco/plugin` |
| File name | `SHA256SUMS` for the core's checksum file |

What one repository per plugin changes here. Inferred, not designed: the release role's
trust in GitHub's identity federation has to name each plugin's repository, and the
core's repository needs no access to the keys, because a core release is not signed with
them. Each repository's own latest-release link finds the newest plugin release with no
API call.

Answered later on December 6, 2026, in a further round of questions:

| Topic | Decision |
| --- | --- |
| Finding a first-party plugin | `service-provider install <key>` takes it from `icearp/disco-<key>`, through that repository's latest-release link |
| A plugin of another publisher | `service-provider install OWNER/REPO` takes it from any GitHub repository. I recommended a manual download with `--from FILE`; the user chose otherwise |
| Two plugins with one key | One plugin per key. An install is refused when an installed plugin already has the key, and names that plugin |
| The core's module | At the root of the core's repository |
| Generator, hints, deny-lists, recordings | In each plugin's repository. Nothing is shared between providers until a second provider shows what is common |
| Wording of the threat table's supply-chain row, and of the checks of build steps 3 and 4 | Accepted |

Answered on December 7, 2026, when asked directly: the install is refused before
anything is downloaded unless unverified plugins are allowed, and another publisher's
release must have the first-party form without a signature the core can check: the core
reads the key, the version and the contract version from `manifest.json`, checks the
archive's SHA-256 against it, unpacks only the one executable and records the repository
beside the plugin. A release with no manifest is refused. The hash check catches a
broken download only, because the publisher writes the manifest. Not in the done-when
check of build step 4 yet.

Before that answer the refusal had only been mentioned inside another question, and
what the core requires of a repository it does not control was not designed. Still not
designed: a size limit on an archive, and what happens to an archive entry that points
outside the plugin folder.

Still not checked: the cost per key, that KMS offers P-384 signing keys (from a search
summary), and that KMS returns a signature as ASN.1 DER (from memory). Still not
measured: binary size with an ECDSA P-384 check, and the time to hash a plugin
executable at each start.
