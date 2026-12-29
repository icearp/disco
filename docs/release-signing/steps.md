# Set up the signing of plugin releases

The project owner does this once, by hand. It makes the AWS account that signs the manifest of
each plugin release, and connects the release workflow of `icearp/disco-aws` to it.
`docs/architecture.md` has the reasons, under "Signing key". The cost is $2 a month, $1 for each
key ([AWS](https://aws.amazon.com/kms/pricing/)).

## 1. GitHub's protections

These come first. The role at AWS trusts whatever runs in the environment `release`, and GitHub
makes an environment that is missing without any protection.

In the settings of `icearp/disco-aws`, which must be public:

1. Turn on immutable releases.
2. Add a ruleset for tags `v*` that forbids to update and to delete them.
3. Create the environment `release`. Under "Required reviewers" name yourself, and leave "Prevent
   self-review" off as long as you are the only one. Turn off "Allow administrators to bypass
   configured protection rules". Under "Deployment branches" choose "Selected branches and tags",
   and add the tag pattern `v*`.

## 2. The account

1. In your AWS Organization create a new account that is used for nothing else, with an email
   address of its own that you can read.
2. The new account has no root password. Set one with "Forgot password" on the sign-in page, for
   that email address. Where your Organization manages root access centrally, first let the
   management account allow password recovery for the new account.
3. Sign in as the root user and turn on multi-factor authentication, best with a passkey or a
   security key. Keep a second one in another place.
4. In IAM, delete the role `OrganizationAccountAccessRole`. It gives the management account the
   rights of an administrator here, who could point the release role at another repository.
5. Create no IAM user and no access key. The root user is the owner of both keys.

Whoever controls the Organization's management account can still get into this one, so protect it
as well. Some of the ways:

- change the root user's email address, and then reset the password;
- manage root access centrally, which can delete the root password and allow a new one;
- put a new role into the account with CloudFormation StackSets or IAM Identity Center. Leave the
  account out of both;
- close the account, which ends in the loss of the keys.

The Organization's service control policies also apply to the root user here.

## 3. The keys and the role

1. In the AWS console, still as the root user, choose a Region and open CloudFormation. Create a
   stack from the file `signing-account.yaml` of this folder. Leave the parameter `Subject` as it
   is. If KMS says that a principal in a policy is invalid, delete the stack and create it again: a
   new role is not known everywhere at once. When the stack is complete, turn on termination
   protection.
2. Give the GitHub environment `release` the secret `SIGNING_ROLE` and the variables
   `SIGNING_REGION` and `SIGNING_KEY`, from the outputs of the stack. Set none of them for the
   whole repository: the workflow relies on their absence where the environment is missing.
3. Open CloudShell in the same Region, and print the public half of each key, with the outputs
   `SigningKey` and `NextKey` in place of `KEY`:

   ```sh
   aws kms get-public-key --key-id KEY --query PublicKey --output text
   ```

   Public keys are no secret. A pull request puts both into `TrustedKeys` in
   `internal/app/installed.go`. A disco that is built before it trusts no plugin release.

## What is not tested

- AWS's validation takes the template, and it never made a stack. Whether KMS accepts the
  policies from the root user through CloudFormation shows when the stack is made.
- Whether AWS sees the multi-factor sign-in of a root user who signs with the next key from
  CloudShell. The key refuses a signature where it does not.
- That GitHub writes the subject in the form of the parameter `Subject`. GitHub documents the
  form with IDs for a branch, and not for an environment.
