# Selective download

A multi-file manifest describes a whole directory tree, but a
leecher often wants only part of it — one disc of an album, one
dataset out of an archive. `get -only` downloads just the named
files:

```sh
p2p-share show album.manifest.json        # file list with piece ranges
p2p-share get -peer host:port -only disc2 -only notes.txt \
    -o ./partial album.manifest.json
```

## Selection rules

- Each `-only` value is either an exact file path as listed by
  `show` (`disc2/b.bin`) or a directory prefix (`disc2` or
  `disc2/`) selecting every file under it. The flag is repeatable.
- Duplicates and overlaps (a directory plus a file inside it) are
  de-duplicated. The selection is resolved before any network
  traffic: an unknown path fails immediately, naming the path,
  rather than silently downloading less than was asked for.
- `-only` on a single-file manifest is an error — there is nothing
  to select from.
- Paths use `/` separators on every platform, matching the
  manifest, not the local filesystem.

## Which pieces are fetched

Pieces are cut from the concatenated stream of all files, so a
piece can span the boundary between a selected file and an
unselected neighbour. The wanted set is every piece that covers at
least one byte of a selected file, boundary pieces included whole —
pieces are the unit of transfer and of SHA-256 verification, so a
boundary piece cannot be fetched partially. At most two extra
pieces' worth of unselected bytes can arrive this way (one at each
end of each selected run), and those bytes are never assembled:
the output tree contains exactly the selected files, with no empty
placeholders for the rest.

Everything else about the download is unchanged, scoped to the
wanted set: rarest-first picking, per-piece request timeouts,
endgame duplicate requests, interest signalling and progress
counts all consider only wanted pieces. Unwanted pieces are never
requested, and the download completes as soon as the wanted set is
held — the store does not need to be complete.

## Resume and later completion

Pieces land in the same `.p2p-share/<root>/` store as a full
download. A later `get` without `-only` (or with a wider selection)
reuses every piece already held and fetches only the remainder, so
a selective download is also a partial pre-fetch of the whole tree.
Pieces held outside the current selection are kept and still
served to peers while downloading — a selective leecher is still a
swarm member for what it holds.

Selecting only empty files needs no pieces and therefore no peers:
`get -only empty.txt` creates the file locally without connecting
to anyone.
