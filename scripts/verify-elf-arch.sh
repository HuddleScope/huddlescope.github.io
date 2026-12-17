#!/usr/bin/env bash
#
# verify-elf-arch.sh — assert that a binary really targets the expected CPU.
#
# Used by the image workflows to prove every manifest-list variant contains a
# matching-architecture binary. A manifest list on its own proves nothing: had
# TARGETARCH been ignored, both variants would hold an amd64 binary and
# `docker pull` on a Raspberry Pi would still "succeed".
#
# This reads the ELF header's e_machine field rather than `readelf -h`'s
# human-readable "Machine:" line. e_machine is an ABI constant that cannot
# change, whereas binutils renames its descriptions between releases — the
# runner prints x86-64 as "AdvancedMicroDevicesX86-64" where older versions
# printed "Advanced Micro Devices X86-64", which broke the gate that was meant
# to protect the release.
#
# Usage: verify-elf-arch.sh <binary> <amd64|arm64|arm|386|s390x>
set -euo pipefail

prog="$(basename "$0")"

usage() {
  echo "usage: ${prog} <binary> <amd64|arm64|arm|386|s390x>" >&2
  exit 2
}

[ "$#" -eq 2 ] || usage

bin="$1"
want="$2"

if [ ! -f "$bin" ]; then
  echo "ERROR: no such file: ${bin}" >&2
  exit 1
fi

# Byte at a given offset, as a decimal value. Reading single bytes sidesteps
# any dependence on the host's or od's notion of endianness.
byte_at() {
  od -An -v -j"$1" -N1 -t u1 -- "$bin" | tr -d ' \n'
}

# e_ident[0..3] is the ELF magic: 0x7f 'E' 'L' 'F' == 127 69 76 70.
magic="$(byte_at 0)$(byte_at 1)$(byte_at 2)$(byte_at 3)"
if [ "${magic}" != "127697670" ]; then
  echo "ERROR: ${bin} is not an ELF file (magic ${magic})" >&2
  exit 1
fi

# e_ident[5] is EI_DATA: 1 = little-endian, 2 = big-endian.
endianness="$(byte_at 5)"
case "${endianness}" in
  1) order="little" ;;
  2) order="big" ;;
  *)
    echo "ERROR: ${bin} has unknown EI_DATA (${endianness})" >&2
    exit 1
    ;;
esac

# e_machine sits at offset 18, two bytes, in both ELF32 and ELF64 headers
# (e_ident is 16 bytes, then e_type at 16, then e_machine at 18).
low="$(byte_at 18)"
high="$(byte_at 19)"
if [ "${endianness}" = "1" ]; then
  machine=$(( low + high * 256 ))
else
  machine=$(( high + low * 256 ))
fi

case "${want}" in
  amd64) expected=62 ;;  # EM_X86_64
  arm64) expected=183 ;; # EM_AARCH64
  arm)   expected=40 ;;  # EM_ARM
  386)   expected=3 ;;   # EM_386
  # s390x is the one big-endian target; it keeps the EI_DATA branch above
  # under test rather than leaving it dead code.
  s390x) expected=22 ;;  # EM_S390
  *) usage ;;
esac

if [ "${machine}" != "${expected}" ]; then
  echo "FAIL: ${bin} is not a ${want} binary (ELF e_machine=${machine}, ${want} requires ${expected})" >&2
  exit 1
fi

echo "OK: $(basename "$bin") is ${want} (ELF e_machine=${machine}, ${order}-endian)"