# Pull request descriptions

A description says why the code changes and what the reviewer should check. It does not
tell the story of the work session.

## One purpose

- A pull request does one thing. A change to the design that the code needs is part of
  that one thing.
- A description that will not fit the limit below usually means the change is too large.
  Split the change before you shorten the text.

## The title

The title follows the rule for commit subjects in `CLAUDE.md`. It must make sense alone,
in a list of titles.

## The body

At most four parts, in this order. Leave out a part that has nothing to say.

1. Why: the problem, in one to three sentences, with no label. A reader must understand
   it without opening a link.
2. What changes: a few sentences or up to five bullets, with no label. Include a decision
   that the code does not show, with its reason, and an alternative that was rejected,
   with why.
3. `Not done:` each known limit, each thing left out and each claim that is not proven,
   one line each. Never cut this part to save words: a reviewer who is not told will
   assume it was done.
4. `Look at:` what the reviewer should read first, or the question you want answered.

A bug fix has `Fixes #n` on a line of its own.

The body is 200 words or fewer, not counting attribution lines at the end. If the change
cannot be split and the body cannot be shorter, say why in its first line.

## Leave out

- What the diff shows: a list of files, or the code said again in words.
- The work session: how many review rounds ran, how many findings there were, the order
  in which things were done.
- What CI shows. Name a check only when it is new, when it failed, when it did not run,
  or when it was done by hand. A new check gets one line that names the deliberate
  mistake it was seen to fail on. A failing check gets the line of output that shows the
  failure.
- Tables, headings and bold text.
- Praise for the change, and any sentence that says the title again.

## Where the rest goes

- A reason that a later reader of the code needs goes in a comment or in the commit
  message as well. A later reader does not look in the pull request.
- What changed since the last review goes in a comment on the pull request, not in the
  description.
- A remark about one line of the diff goes in a review comment on that line.
- A defect found on the way is handled as `CLAUDE.md` says under Bugs.

## Keep it true

When a push changes what the pull request does, change the description in the same step.
The rules under Reporting in `CLAUDE.md` hold for a description too.

## Where these rules come from

Read on December 12, 2026. This project's own, and from no source: the four parts and
their order, the limits on sentences, bullets and words, and the ban on tables, headings
and bold text. No source gives a length, and the sources disagree on markup.

- [Google: Writing good CL descriptions](https://google.github.io/eng-practices/review/developer/cl-descriptions.html):
  a first line that stands alone; the problem and why this approach; shortcomings; the
  decisions "that aren't reflected in the source code"; keep the description current.
- [GitHub: Helping others review your changes](https://docs.github.com/en/pull-requests/concepts/helping-others-review-your-changes):
  say "where reviewers should pay special attention"; one purpose per pull request.
- [Linux kernel: Submitting patches](https://www.kernel.org/doc/html/latest/process/submitting-patches.html):
  "If your description starts to get long, that's a sign that you probably need to split
  up your patch"; understandable "without external resources"; notes on what changed
  between versions stay out of the permanent text.
- [Git: SubmittingPatches](https://git-scm.com/docs/SubmittingPatches): give "alternate
  solutions considered but discarded", and say what the change leaves out and why.
- [Chromium: Contributing](https://chromium.googlesource.com/chromium/src/+/main/docs/contributing.md):
  testing notes are for manual testing, "Not necessary if all testing is covered by
  trybots".
