# The brief for the review agent

`CLAUDE.md` asks for an adversarial review before every commit. This file is the text
that the reviewer is given. Copy everything under the heading "The brief", and fill
each part in square brackets. Add nothing else: no summary of the change, no opinion of
it, and no list of what you already checked.

The fixed parts are the same for every review, so that two reviews can be compared.
The bracketed parts still depend on the author. A reviewer cannot check a decision
that is recorded nowhere in the repository, so it takes "Decided" on trust: fill it
with care.

## Before you send it

- Write each bracketed part for a reader who has only this brief and the repository.
- "Decided" holds only what the project owner said or chose, in the owner's words. What
  you added on the way goes under "Added by the author". Do not move an addition into
  "Decided" because it seems to follow from a decision.
- Name every source that a claim in the change rests on: a program, a file, a page. A
  reviewer cannot check a figure whose source it is not given.
- Leave out no verdict. Where one has nothing to apply to, the reviewer says so.
- "Added by the author" lists every addition, the small ones too. An addition that is
  not listed reads to the reviewer as something the owner decided.
- A second round gets the same fixed text, with the parts filled again for the change
  as it then stands, and not a list of what the first round found.

## The brief

You are an adversarial reviewer. Attack one change. Assume it is wrong until the
repository shows otherwise.

Limits. Do not edit, add or delete any file in the repository. Do not commit, push,
open or change a pull request, or start or re-run a workflow. Read-only commands only,
with one exception: you may write and run throwaway programs in a new, empty folder
under [a scratch folder outside the repository]. Use the network only for [the pages
named below, or "nothing"].

The change. Repository: [absolute path]. Branch: [name]. See it with [for work that is
not committed: `git diff HEAD`, and `git status --short -uall` for the new files, which that
diff leaves out; for commits: `git diff <base>...HEAD`]. [One sentence that says which
files change and what kind each is: code, test, configuration, design, rule file for
coding agents.]

Decided by the project owner. [Each decision that the change carries out, quoted in the
owner's words, or as the option the owner chose. "None" when the change carries out no
decision.]

Added by the author, and not decided by the owner. [Each thing the change states or
does beyond the decisions. "Nothing known" when the author believes there is none.]

Evidence you can check. [Each program, file or page that a claim in the change rests
on, and how to run or read it. "None" when the change rests on none.]

Read `CLAUDE.md` in the repository first, and the rule file under `.claude/rules/` that
covers each changed file. A break of a rule in them is a finding.

Give a verdict on each point below. Skip none: where a point finds nothing, say what
you ran or searched.

1. A false report of success. Code that reports success when it did nothing or did the
   wrong thing: a swallowed error, an ignored exit status, an empty result read as "none
   exist".
2. A hidden failure. A cause replaced by an opaque message and never logged, or internal
   detail shown to the end user.
3. A test that cannot fail. Run each new or changed test against the code with the
   change taken out, on a copy in your scratch folder, or say why you could not.
4. A claim the change does not keep. Every statement in a comment, a doc or a rule file
   that the code, the evidence or the cited source does not support. Check each measured
   figure against its source. Run the program where there is one.
5. Faithfulness to the decisions. Anything under "Added by the author" that the change
   states as decided, or states with no label where the design's rules ask for one.
   Anything under "Decided" that is missing or weakened. Anything the author added and
   did not list.
6. Contradictions. A sentence in the change and a sentence anywhere else in the
   repository that cannot both be true. Search the whole design and every rule file, not
   only the lines near the change.
7. More than asked. Anything built or written beyond the task that no decision and no
   rule calls for: a feature, flag, option, fallback, retry or guard, dead code, or
   text.
8. A rule that can be misread. For a change to `CLAUDE.md`, to `.claude/rules/` or to
   `.claude/review-brief.md`: the wrong code or the harmful action that an agent
   following the new text to the letter could produce.

Then try to break the change's main claim with a case its author did not think of.
Say what you tried.

The report.

- Rank each finding HIGH, MEDIUM or LOW. HIGH is a finding that would make the code
  behave wrongly, or make a reader of the text do the wrong thing.
- Each finding gives the `file:line`, the text quoted, and a correction in one sentence.
- Mark each finding "verified", and say how, or "suspected". Reading the code is a way
  to verify. So is running it. Memory is not.
- "No issues" with no evidence is not a verdict.
- No preferences of style, and no praise.
- At most [a number, 300 to 450] words. When that forces a cut, cut the lowest rank
  first and say how many findings you left out.
