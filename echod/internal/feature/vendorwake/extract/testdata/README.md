Synthetic images for the extractor's tests. Nothing in them comes from Amazon: every file is made up
(patterned bytes that name their own path and offset, so a read from the wrong block shows). Built on
2026-12-15 with mke2fs 1.47 (`-d`), mksquashfs and GNU tar from one tree; MANIFEST.sha256 and SYMLINKS.txt
describe that tree (paths under ./system). The ext4-sar image holds the tree under /system (system-as-root);
the others hold it at the root. ext2-1k-indirect uses 1 KiB blocks and indirect block maps, not extents.
