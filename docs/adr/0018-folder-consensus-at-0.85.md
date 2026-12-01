# 0018. A release-folder consensus identifies at a fixed confidence of 0.85

Date: 2026-12-01. Status: Accepted. Implemented in `internal/identify` (`FolderConsensus`, `ConfFolderConsensus`). Adds one rule to [0007](0007-identification-claims-and-tiers.md) and changes nothing else of it. Records a value that was chosen on 2026-12-01 without a record.

## Context

ADR 0007 gives an automatic claim 0.95 when two or more independent positional evidence kinds agree and 0.70 when one source stands alone, and sends any positional disagreement to review. The lowest confidence applied without review is the setting `identify.auto_threshold`, 0.70 by default.

One case went to review that a person settles the same way every time: a file whose only library link names another episode than the file's own name, in a release folder whose other files show that the names are right and the link is the mistake. The folder consensus reads that: at least `identify.folder_consensus_min_files` files (8) of the folder identified under one reading of their own numbers, and at least `identify.folder_consensus_min_agreement` (0.95) of the linked ones agreeing with their links.

The claim it makes needed a confidence. It rests on the file's name plus its neighbours, against a link that contradicts it.

## Decision

- A folder-consensus claim has status `auto`, tier `inferred`, reason `folder_consensus` and confidence **0.85**.
- The value is a constant, not a setting. It sits below every claim a library link confirms (0.90 and 0.95) and above a claim from one name alone (0.70), so an ordering by confidence puts it where its evidence puts it.
- The rule is switched with its two thresholds, not with its confidence: `identify.folder_consensus_min_files` set to 0 turns it off. It is also off whenever `identify.auto_threshold` is above 0.85, because the claim would then not be applied.
- The contradicted link is recorded as a `wrong_link` finding. The claim never hides it.

## Consequences

- A file identified this way is applied without a person. If the folder was read wrongly, every such file of it is wrong the same way; the reason `folder_consensus` and the open finding are how they are found again.
- An operator who wants these files in review raises `identify.auto_threshold` above 0.85 or turns the rule off; one who wants only stronger claims applied gets that for free.
- The number is a rank, not a measured probability. On the reference library the rule applied 4 files and left 1 in review, where 5 were in review before (`docs/development-status.md`, "Test results known so far"); that is one library.
- A neighbour that a person decided is not an input of the consensus.
