# Pod disk clone

Each pod gets a new directory. `disk.img` and `aux.img` are cloned into it one file at a time. The directory itself is never the clone source: a directory `clonefile(2)` copies stale metadata and ACLs, and it is not atomic on a busy volume.

## Layout

`image.CloneOverlay` creates the destination with `mkdir` (not `MkdirAll` of the leaf) and then `chmod 0700`. The parent is created at `0700` when it is missing. An existing destination is refused and left as it is, so a retry cannot replace a directory that may already belong to a live VM.

On success the directory contains only the cloned images. `config.json` stays with the golden image.

## Darwin

On darwin each file is `clonefile(2)` with `CLONE_NOFOLLOW`. A symlink source is refused. If `clonefile` returns `ENOTSUP` (the volume is not APFS), the call fails with an error that says a full copy was refused. There is no silent byte-for-byte fallback on darwin.

Any error after the directory was created removes that directory, including a failure halfway through the second image. The next attempt can `mkdir` again.

## Other platforms

`internal/clonefile.File` documents a regular copy where `clonefile` does not exist. The pod-disk path uses that copy on non-darwin so Linux tests can still build an overlay. A directory source is still refused.

## Failure

A partial pod directory does not survive the call that created it. A destination that already existed is not deleted.
