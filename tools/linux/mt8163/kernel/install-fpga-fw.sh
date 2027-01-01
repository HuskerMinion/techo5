#!/bin/sh
# SPDX-License-Identifier: MIT
#
# On-device step of the 6.18 switch-over: store the mic FPGA program in /data/techo5-linux/fw/.
#
#   sh install-fpga-fw.sh /path/to/i2s_to_spi_4ch_v208.bin                       (cronos)
#   sh install-fpga-fw.sh --board checkers /path/to/i2s_to_spi_4ch_v193.bin     (Echo Show 5 1st gen)
#   sh install-fpga-fw.sh --board crown /path/to/i2s_to_spi_6ch_v183.bin         (Echo Show 8 1st gen)
#   sh install-fpga-fw.sh --board rook /path/to/i2s_to_spi_6ch_v183.bin          (Echo Spot)
#
# --board cronos (the default), checkers, crown or rook picks the pinned program: the Show 5 2nd gen's 4-channel
# v208, the Show 5 1st gen's 4-channel v193, or the 6-channel v183 of the Show 8 1st gen and the Spot. Run on the unit while it still boots 4.9, BEFORE any write to the boot slot
# (on the Spot: before the 6.18 trial in the recovery slot). The file comes from
# extract_fpga.py on the host (cut from this unit's own boot image backup); nothing Amazon's is in
# any TECHO5 image or repository. The script refuses unless the file has the pinned length and
# SHA-256, writes it next to a .sha256 file through a temporary name, syncs, and reads it back.
# Exit status 0 means "in place and verified"; anything else means the switch-over must not go on.
# The 6.18 init re-hashes the file at every boot and copies it to /run/fw (sysinit-lib.sh).
#
# T5_FW_DIR overrides the target directory; T5_FPGA_TEST=1 lets T5_FPGA_NAME/_LEN/_SHA replace the
# pin (unit tests with a synthetic file only).
die() { echo "install-fpga-fw: REFUSED: $*" >&2; exit 1; }

BOARD=cronos
if [ "${1:-}" = --board ]; then
	[ $# -ge 2 ] || die "usage: install-fpga-fw.sh [--board cronos|checkers|crown|rook] FILE"
	BOARD=$2
	shift 2
fi
case "$BOARD" in
cronos)
	NAME=i2s_to_spi_4ch_v208.bin
	LEN=30962
	SHA=0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b
	;;
checkers)
	NAME=i2s_to_spi_4ch_v193.bin
	LEN=30961
	SHA=d0afcb0543f09040e75c4176b36adaf3367e060c71d21b3b9de792d5823ee145
	;;
crown|rook)
	NAME=i2s_to_spi_6ch_v183.bin
	LEN=30964
	SHA=58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8
	;;
*) die "unknown board '$BOARD' (expected cronos, checkers, crown or rook)" ;;
esac
if [ "${T5_FPGA_TEST:-}" = 1 ]; then
	NAME=${T5_FPGA_NAME:-$NAME}; LEN=${T5_FPGA_LEN:-$LEN}; SHA=${T5_FPGA_SHA:-$SHA}
fi
DIR=${T5_FW_DIR:-/data/techo5-linux/fw}

src=${1:-}
[ -n "$src" ] && [ -f "$src" ] || die "usage: install-fpga-fw.sh [--board cronos|checkers|crown|rook] FILE"
[ "$(wc -c < "$src" | tr -d ' ')" = "$LEN" ] || die "$src is not $LEN bytes"
[ "$(sha256sum < "$src" | cut -d' ' -f1)" = "$SHA" ] || die "$src does not match the pinned SHA-256"
mkdir -p "$DIR" || die "cannot create $DIR"
chmod 755 "$DIR" 2>/dev/null
# the new file under a temporary name, then renamed: the old one stays until the new one is whole
cp "$src" "$DIR/$NAME.part" || die "copy failed"
printf '%s  %s\n' "$SHA" "$NAME" > "$DIR/$NAME.sha256.part" || die "writing the hash file failed"
chmod 644 "$DIR/$NAME.part" "$DIR/$NAME.sha256.part"
sync
mv -f "$DIR/$NAME.part" "$DIR/$NAME" && mv -f "$DIR/$NAME.sha256.part" "$DIR/$NAME.sha256" || die "rename failed"
sync
echo 3 > /proc/sys/vm/drop_caches 2>/dev/null
[ "$(wc -c < "$DIR/$NAME" | tr -d ' ')" = "$LEN" ] && [ "$(sha256sum < "$DIR/$NAME" | cut -d' ' -f1)" = "$SHA" ] ||
	die "read-back of $DIR/$NAME does not verify"
echo "install-fpga-fw: OK $DIR/$NAME ($LEN bytes, sha256 $SHA)"
