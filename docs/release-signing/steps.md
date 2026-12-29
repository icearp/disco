# Set up the signing of plugin releases

The project owner does this once, by hand. It makes the AWS account that signs the manifest of
each plugin release, and connects the release workflow of `icearp/disco-aws` to it.
`docs/architecture.md` has the reasons, under "Signing key". The cost is $2 a month, $1 for each
key ([AWS](https://aws.amazon.com/kms/pricing/)).

## 1. The account

1. Create a new AWS account that is used for nothing else.
2. Sign in as its root user and turn on multi-factor authentication, best with a passkey or a
   security key. Keep a second one in another place.
3. Create no IAM user and no access key. The root user is the owner of both keys, and the
   template gives nobody else a right to them but the release role.

## 2. The keys and the role

1. In the AWS console, still as the root user, choose a Region and open CloudFormation. Create a
   stack from the file `signing-account.yaml` of this folder. Leave the parameter `Subject` as it
   is, and turn on termination protection.
2. Note the four outputs of the stack.
3. Open CloudShell in the same Region, and print the public half of each key, with the outputs
   `SigningKey` and `NextKey` in place of `KEY`:

   ```sh
   aws kms get-public-key --key-id KEY --query PublicKey --output text
   ```

   Public keys are no secret. disco embeds both.

## 3. GitHub

In the settings of `icearp/disco-aws`, which must be public:

1. Turn on immutable releases.
2. Add a ruleset for tags `v*` that forbids to move and to delete them.
3. Create the environment `release`. Under "Required reviewers" name yourself, and leave "Prevent
   self-review" off as long as you are the only one. Turn off "Allow administrators to bypass
   configured protection rules". Under "Deployment branches" choose "Selected branches and tags",
   and add the tag pattern `v*`.
4. Give the environment the secret `SIGNING_ROLE` and the variables `SIGNING_REGION` and
   `SIGNING_KEY`, from the outputs of the stack. Set none of them for the whole repository: the
   workflow relies on their absence where the environment is missing.

## What is not tested

- The template was checked by AWS's validation and never made a stack. Whether KMS accepts the
  policies from the root user through CloudFormation shows when the stack is made. If it refuses,
  no key is left.
- Whether AWS sees the multi-factor sign-in of a root user who signs with the next key from
  CloudShell. The key refuses a signature where it does not.
- That a job on a Ubicloud runner gets the token that the role asks for, and that GitHub writes
  the subject in the form of the parameter `Subject`. GitHub documents the form with IDs for a
  branch, and not for an environment.
