# Multi-file (directory) manifests

A manifest describes either one file or a whole directory tree. The
tree form keeps everything else — wire protocol, rarest-first
scheduling, tracker discovery, resume store — exactly as it is for a
single file, because peers still exchange numbered, hash-verified
pieces. Only the manifest gains a file table, and only the ends
(import on the seeder, assembly on the leecher) know about files.

## Format

```json
{
  "name": "album",
  "size": 23,
  "piece_size": 16,
  "files": [
    {"path": "a.txt",     "size": 10, "offset": 0},
    {"path": "empty.txt", "size": 0,  "offset": 10},
    {"path": "sub/b.txt", "size": 10, "offset": 10},
    {"path": "sub/c.bin", "size": 3,  "offset": 20}
  ],
  "pieces": [ "..." ],
  "root_hash": "..."
}
```

- `files` is present only for a tree; single-file manifests are
  byte-for-byte what they were before, and old manifests still load.
- Files are listed in lexical path order. `offset` is where the file
  starts in the **concatenated stream** of all files, and pieces are
  cut from that stream — a piece may span the boundary between two
  files (the BitTorrent approach). This keeps piece count minimal
  and means small files do not each waste a partial piece.
- Empty files are listed (size 0) and recreated on download; empty
  directories are not recorded, since they carry no bytes.
- Symlinks and non-regular files inside a tree are rejected at
  manifest time rather than followed: the manifest must hash exactly
  the bytes that will be served.

## Root hash

For a tree, the root hash is SHA-256 over a domain separator
(`p2p-share/multi-file/v1`), the file table (path length, path, size
and offset per file, length-prefixed), and then the binary piece
hashes as before. Renaming, resizing or reordering a file therefore
changes the swarm identity even when the concatenated bytes are
identical — two different trees never share a tracker swarm or a
resume store by accident.

## Trust and path safety

A manifest is untrusted input. Every `files[].path` must be a safe
slash-separated relative path: no absolute paths, no `..` or `.`
segments, no empty segments, no backslashes or NUL. Validation runs
when the manifest is loaded and again before assembly joins a path
onto the output directory, so a crafted manifest cannot write
outside the download directory. Duplicate paths and offsets that do
not tile the stream exactly are likewise rejected.

## CLI

```sh
p2p-share manifest -o album.manifest.json ./album     # tree manifest
p2p-share show album.manifest.json                    # lists files
p2p-share verify album.manifest.json ./album          # in-place check
p2p-share seed album.manifest.json ./album            # import + serve
p2p-share get -peer host:port -o ./album-copy album.manifest.json
```

`seed` verifies every piece of the tree against the manifest before
listening, so seeding a changed tree fails loudly. `get` assembles
the tree under `-o` (default: the manifest name in the current
directory) once every piece is held; an interrupted download resumes
from the same piece store as a single file.
