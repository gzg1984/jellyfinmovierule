# Jellyfin Movie Directory Rules

This package implements the `jellyfin-movie-directory` target constraints. It owns the local directory inspection rules, movie-layout checks, proposed file actions, and Jellyfin-specific poster selection. It does not persist data or perform file moves.

The package implements [`github.com/gzg1984/destination-rule-protocol`](https://github.com/gzg1984/destination-rule-protocol). Its baseline JSON preserves the public `Destination.baseline` shape consumed by the current UI.

## Current rules

- Recognize the supported video extensions and inspect directories up to 10,000 entries.
- A movie folder is a candidate when each video filename begins with the folder name and a supported delimiter (or exactly matches it).
- A mismatch in a folder containing one video may propose a rename; multiple videos in a mismatched folder require manual review.
- Root-level videos may be proposed for a new folder named after the video.
- Episode-like names are marked unsupported by this movie-only pack and are never given automatic move actions.
- Missing NFO files are reported as issues, but do not alone prevent a movie folder from being a candidate.
- Poster preference is `poster`, `folder`, `cover`, `movie`, folder-name match, then video-name match.

`BuildPlan` only returns proposals. The caller validates every proposed path, blocks conflicts, assigns persistent IDs, and requires explicit user confirmation before execution.
