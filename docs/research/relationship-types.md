# Relationship types: what was measured, and what the predecessor showed

Written on December 11, 2026. Nothing here is a design. It is kept for the later work
that the user decided on that day:

> Everything is "references" for now. We will later add new types of relationships that
> are more descriptive or imply direction. We've done a lot of work on this in the
> existing disco-cli project and it may be helpful for you to review that part of the
> work. It should not be considered the correct way to type relationships but it may
> provide inspiration.

Confirmed by the user on December 12, 2026: that decision also covers the two decisions
of December 6, 2026 that named `Contains` (a parent that a provider's own ID encodes, as
an Azure ID does, and the organization hierarchy above the Sub Account). Both are
`References` for now. Neither arises in the six AWS services.

## 1. What the architecture doc needs from typed edges

Read on December 10, 2026 in revision 618 of the doc by a fork of the main session.
Line numbers are those of the snapshot of that revision.

- The doc defined neither `Contains` nor `AttachedTo`. `AttachedTo` appeared three
  times, each time only as a name in a list.
- Diagram nesting: "Containment is drawn as nesting, never as lines" (line 1272). With
  only `References`, nothing nests below the Region.
- `GroupStyle.ResourceType` is "a resource drawn as a container, such as a virtual
  network" (line 1320). Nothing says which resources go inside it.
- Edges are "styled by relationship type" (line 1373). With one type there is one style.
- The view `CurrentRelationship` exposes `RelationshipType`. It would be constant.
- No command filters by type. `relationship list` has `--direction` and `--depth` only.

## 2. Can a rule without hints tell the types apart? (measured, December 10, 2026)

No single rule does. Script: `poc/generator-spike/measure_edge_types.py` (it has no
test). Output: `findings/raw/spike/edge-type-measure.json`. Hand labels:
`findings/raw/spike/edge-type-labels.json`.

- The spike's plans hold no reference paths. So the measurement used 219 references:
  147 found statically (a top-level member named like another type's ID field, in the
  same API service) and 105 seen in the saved records of `run33` (a whole value equal to
  another record's identifier); 33 were found both ways.
- 71 of them were labelled by hand: 24 "lives inside", 24 "attached to", 20 "plain
  reference", 3 name coincidences. The labels are one labeller's judgement.

| Rule | References it sorts (of 219) | Right, of the labelled ones it sorts |
| --- | --- | --- |
| The parent of a child plan contains it | 18 | 4 of 7 |
| A create-only CloudFormation property means "inside" | 92 | 19 of 37 |
| Create-only and required | 75 | 15 of 29 |
| The source type is named `...Attachment` or `...Association` | 44 | 14 of 17 |
| A property of a contained attachment part | 11 | 9 of 10 |
| The source holds exactly two references | 40 | 5 of 15 |
| The path passes a member named Attach or Associat | 11 | 6 of 6 |
| Settable and not create-only means "attached" | 20 | 1 of 6 |
| The best combination of the above | 219 | 57 of 71 |

- Of the 219, 34 name a read-only CloudFormation attribute and 72 name no CloudFormation
  property at all, so a rule built on the schema says nothing for them.
- Inferred: an edge "parent contains child" would have to sit on the child's record,
  because the parent's unit ends before its children are listed, and an edge on the
  parent would make a new parent version for each child added. On the child it repeats
  `ParentResourceId`.
- A guess, not a count: about 35 hints for the six services, if the best combination
  were used and its misses were hinted.

An idea of mine, not measured: the diagram design already lets a provider name
container types (a VPC, a subnet). A diagram could nest whatever refers to a resource of
such a type, with no typed edges at all.

## 3. What the predecessor showed

`disco-cli`, the predecessor of this tool, typed its relationships by hand. Its code was
reviewed on December 11, 2026 by a subagent, and I checked four of the review's citations
myself. The review itself, with its file references and counts, is not in this
repository: it describes a private repository and stays in the handoff folder.

**Ideas a new design could take, each with the cost the predecessor showed.**

1. A small closed set of types. Cost seen: most edges fell into two of the types, so the
   type said little.
2. One fixed direction per type, with a query that proves it. Cost seen: only one type
   had such a rule, and only after several edges had been stored the wrong way round.
3. A declared table of source, target and type, to measure coverage. Cost seen: it is a
   second copy kept by hand, and it drifted.
4. A type per security question. Cost seen: many places to edit for one new type, and
   one was missed.
5. A separate store of the hierarchy. Cost seen: two writers of the same type.
6. A drawing style per type, guarded by a test. Cost seen: one type's ends are swapped
   at drawing time, because the stored direction disagreed with the layout.

My reading, for the later design: the two heaviest costs in the predecessor came from
choosing a type by hand per resource type and from leaving direction to each author. The
new design's rule that an exception is a declarative hint, never code, already rules out
the first.
