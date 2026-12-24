# Jellyfin Movie Directory Rules

This package implements the `jellyfin-movie-directory` target constraints. It owns the local directory inspection rules, movie-layout checks, proposed file actions, and Jellyfin-specific poster selection. It does not persist data or perform file moves.

The package implements [`github.com/gzg1984/destination-rule-protocol`](https://github.com/gzg1984/destination-rule-protocol) v0.3.0. Its baseline JSON preserves the public `Destination.baseline` shape consumed by the current UI.

## Current rules

- Recognize the supported video extensions and inspect directories up to 10,000 entries.
- A movie folder is a candidate when each video filename begins with the folder name and a supported delimiter (or exactly matches it), unless it contains a valid movie NFO with a non-empty title.
- Without a valid movie NFO, a mismatch in a folder containing one video may propose a rename; multiple videos in a mismatched folder require manual review.
- Recognizable non-movie NFOs are excluded from movie filename matching; this pack does not propose whole-folder migrations for them.
- Root-level videos may be proposed for a new folder named after the video.
- Episode-like names are marked unsupported by this movie-only pack and are never given automatic move actions.
- Missing NFO files are reported as issues, but do not alone prevent a movie folder from being a candidate.
- The legacy `FindPosterFile` preference remains `poster`, `folder`, `cover`, `movie`, folder-name match, then video-name match; cover-ratio inspection uses a separate Jellyfin Primary winner and does not change that fallback.
- Cover inspection separately follows Jellyfin's Primary image candidate order, records the winning image's dimensions and ratio, and targets 2:3 with a 2% relative tolerance.
- Automatic `Cover.Sleeve` cropping requires near-full-height panel separators and a unique barcode-like back-panel signal; uncertain layouts remain manual review items. JPEG and PNG are the only formats that generate image actions.

`BuildPlan` only returns proposals. The caller validates every proposed path, blocks conflicts, assigns persistent IDs, and requires explicit user confirmation before execution.

The video-named Sleeve branch may propose `delete_duplicate` only when the archived image's SHA-256 matches the source. The caller must validate both paths and recheck equality immediately before deletion. Actions within one plan item must retain their order and execute sequentially; this does not establish dependencies or transactions, and no ordering is defined across plan items.

## Internal rule organization

The package keeps its rules in the private `ruleRegistry`, built by `newRuleRegistry`. The movie filename rule is implemented in `movie_filename_rule.go` and registered alongside the other staged rules. This is an internal organization mechanism; callers still use the same `destination-rule-protocol` module interface and do not register modules or rules.

Supported video and poster-image extensions are registered in `newRuleRegistry` too. Rules run in explicit slice-registration order through separate stages:

1. Folder inspection sets the folder status and appends issues. Filename mismatches run before episode detection, which can override the status to `unsupported`; the missing-NFO issue is appended last.
2. Plan generation processes root videos first, then applies the folder plan rules to each folder. Unsupported episode handling precedes filename repair and the cover-ratio rule, both of which skip unsupported folders.
3. Poster selection uses its registered priority order: `poster`, `folder`, `cover`, `movie`, folder-name match, then video-name match. Unrecognized images are ignored, and ties retain the first filename in sorted order.

To add or change an internal rule, register its extension or named handler in `newRuleRegistry` in the intended stage and position. Each rule stage is iterated in registration order; there is no map-based ordering. Keep the stage boundary and execution order in mind when adding a rule, and add tests for both its result and any ordering or protocol behavior it affects.
