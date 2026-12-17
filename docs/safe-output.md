# Safe output: no silent overwrite, atomic assembly

`get` writes its result to a path the user names (or the manifest's
file name in the current directory). That path may already hold
something the user cares about — an older copy, an unrelated file
that happens to share the name, a half-finished tree from another
download. A downloader must never destroy that silently, and a
failed assembly must never leave a truncated file where a good one
stood. Two rules enforce this:

## 1. Refuse to overwrite what does not match (`-force` overrides)

Before any peer is contacted for the download, `get` checks the
output path:

- **Nothing there** — proceed.
- **Already exactly the expected content** — proceed. For a
  single-file manifest this is proven by size plus every piece
  hash; for a tree (or a `-only` selection) each file that would
  be written is compared byte-for-byte against the held pieces.
  Re-running a finished `get` is therefore always safe.
- **Anything else** — a different file, a wrong size, a directory
  where a file belongs (or the reverse), a symlink, or a tree
  file whose bytes cannot be proven identical because its pieces
  are not held yet — `get` stops before downloading and names the
  conflicting path. `-o <path>` picks a different destination;
  `-force` says "yes, replace it" explicitly.

Files in an existing output tree that this download would not
write are never touched: `get -only a` followed by `get -only b`
into the same tree keeps merging, and unrelated files sitting in
the tree survive. Only the files being written are checked.

A symlink at the output path counts as a conflict even if it
points at identical content: replacing it would swap the link
itself, and writing through it would modify a file the user did
not name. `-force` replaces the link, never its target.

## 2. Assembly is atomic per file

Pieces are verified as they are written, so assembly can fail
halfway — a piece corrupt on disk is the usual cause (see
[store-check.md](store-check.md)). The output is therefore never
written in place:

- A single-file download is assembled into a temporary file in
  the destination directory and renamed over the output only
  after every piece verified and the file is complete. A failure
  removes the temporary file and leaves any previous output
  byte-for-byte intact.
- A tree is assembled file by file, each file the same way:
  temporary sibling, rename on success. A failure mid-tree leaves
  earlier files complete, the failing file's previous contents
  intact, and no truncated file anywhere.

Renaming within one directory is atomic on the same filesystem,
so a crash or power loss mid-assembly also cannot produce a
half-written output under its real name — at worst a stray
temporary file remains, which is safe to delete.

## What this does not do

- It does not make `-force` safe; it makes it explicit. With
  `-force`, a successful assembly replaces the old output, as
  asked. A *failed* assembly still preserves it.
- It does not verify the whole output tree, only the files this
  run writes. `check` audits the piece store; comparing a tree
  against a manifest is `seed`'s import path, which hash-verifies
  every piece before serving.
- The manifest file itself (`manifest -o`) and publisher keys
  (`keygen`, which already refuses to overwrite) are separate
  outputs with their own rules.
